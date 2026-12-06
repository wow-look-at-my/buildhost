package retention

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/go-containers/set"
)

// fakeRefs is a RefChecker over a fixed branch list per repo.
type fakeRefs struct {
	defaults map[string]string
	branches map[string][]string // repo -> the branches beside the default
	// noList names each repo that opens and then fails to list its branches.
	noList set.Set[string]
}

func (f fakeRefs) Open(_ context.Context, repo string) (RepoRefs, error) {
	if _, ok := f.defaults[repo]; !ok {
		return nil, errors.New("GitHub answered 404 for repository " + repo)
	}
	return fakeRepo{f: f, repo: repo}, nil
}

type fakeRepo struct {
	f    fakeRefs
	repo string
}

func (r fakeRepo) DefaultBranch() string { return r.f.defaults[r.repo] }

func (r fakeRepo) Branches(context.Context) (set.Set[string], error) {
	if r.f.noList.Contains(r.repo) {
		return set.Set[string]{}, errors.New("GitHub answered 502 for the branches of " + r.repo)
	}
	names := set.Of(r.f.defaults[r.repo])
	names.AddRange(r.f.branches[r.repo]...)
	return names, nil
}

func linkedProject(t *testing.T, d *db.DB, name, repo, defaultBranch string) *db.Project {
	t.Helper()
	ctx := context.Background()
	p := &db.Project{Name: name, Versioning: db.VersioningAuto, GithubRepo: repo}
	require.NoError(t, d.CreateProject(ctx, p))
	require.NoError(t, d.SetProjectDefaultBranch(ctx, p.ID, defaultBranch))
	return p
}

func TestDeletedBranches_EvictsEveryNameTheBranchListLacks(t *testing.T) {
	t.Serial()
	d, store, _ := setup(t)
	ctx := context.Background()
	app := linkedProject(t, d, "app", "o/app", "main")
	gone := linkedProject(t, d, "gone", "o/gone", "main")
	flaky := linkedProject(t, d, "flaky", "o/flaky", "main")

	keep := map[string]string{
		"main":    putRelease(t, d, store, app.ID, "1", 1, "main", "main-1"),
		"live":    putRelease(t, d, store, app.ID, "2", 2, "live", "live-2"),
		"renamed": putRelease(t, d, store, app.ID, "3", 3, "trunk", "trunk-3"),
		"no repo": putRelease(t, d, store, gone.ID, "1", 1, "feature", "gone-1"),
		"no list": putRelease(t, d, store, flaky.ID, "1", 1, "feature", "flaky-1"),
	}
	doomed := []string{
		putRelease(t, d, store, app.ID, "4", 4, "feature/x", "x-4"),
		putRelease(t, d, store, app.ID, "5", 5, "feature/x", "x-5"),
		putRelease(t, d, store, app.ID, "6", 6, "8/merge", "pr-6"),
		putRelease(t, d, store, app.ID, "7", 7, "v1.0.0", "tag-7"),
		putRelease(t, d, store, app.ID, "8", 8, "nightly", "nightly-8"),
	}

	rc := fakeRefs{
		// GitHub reports trunk as the default although buildhost still stores main.
		defaults: map[string]string{"o/app": "trunk", "o/flaky": "main"},
		branches: map[string][]string{"o/app": {"live"}},
		noList:   set.Of("o/flaky"),
	}

	ret := New(d, store, Config{RecencyGuard: time.Hour, DeletedBranches: true, Enforce: true})
	ret.clock = clockAt(0)

	plan, err := ret.PlanDeletedBranches(ctx, rc)
	require.NoError(t, err)
	assert.False(t, plan.Enforced)
	assert.Len(t, plan.DeletedBranchReleases, len(doomed))
	for _, key := range doomed {
		ok, _ := store.Exists(ctx, key)
		assert.True(t, ok, "a plan deletes nothing")
	}

	rep, err := ret.RunDeletedBranches(ctx, rc)
	require.NoError(t, err)
	assert.True(t, rep.Enforced)
	assert.Len(t, rep.DeletedBranchReleases, len(doomed))

	states := map[string]string{}
	errs := map[string]string{}
	for _, c := range rep.BranchChecks {
		states[c.ProjectName+"@"+c.Branch] = c.State
		errs[c.ProjectName+"@"+c.Branch] = c.Error
	}
	assert.Equal(t, map[string]string{
		"app@live":      BranchPresent,
		"app@trunk":     BranchDefault,
		"app@feature/x": BranchDeleted,
		"app@8/merge":   BranchDeleted,
		"app@v1.0.0":    BranchDeleted,
		"app@nightly":   BranchDeleted,
		"gone@feature":  BranchUnknown,
		"flaky@feature": BranchUnknown,
	}, states, "main is the stored default, so the query never lists it")
	assert.Contains(t, errs["gone@feature"], "404")
	assert.Contains(t, errs["flaky@feature"], "502", "a branch list that did not load deletes nothing")

	for _, key := range doomed {
		ok, _ := store.Exists(ctx, key)
		assert.False(t, ok, "blob %s on a name the branch list lacks must go", key)
	}
	for name, key := range keep {
		ok, _ := store.Exists(ctx, key)
		assert.True(t, ok, "%s must stay", name)
	}
}

// The pass asks GitHub nothing and deletes nothing when it is off.
func TestDeletedBranches_OffAsksNothing(t *testing.T) {
	t.Serial()
	d, store, _ := setup(t)
	ctx := context.Background()
	app := linkedProject(t, d, "app", "o/app", "main")
	key := putRelease(t, d, store, app.ID, "1", 1, "feature", "old")

	ret := New(d, store, Config{RecencyGuard: time.Hour, Enforce: true})
	ret.clock = futureClock()
	rep, err := ret.RunDeletedBranches(ctx, fakeRefs{defaults: map[string]string{"o/app": "main"}})
	require.NoError(t, err)
	assert.Empty(t, rep.DeletedBranchReleases)
	assert.Empty(t, rep.BranchChecks)
	ok, _ := store.Exists(ctx, key)
	assert.True(t, ok)
}

func TestDeletedBranches_RecencyGuardKeepsNewBuilds(t *testing.T) {
	t.Serial()
	d, store, _ := setup(t)
	ctx := context.Background()
	app := linkedProject(t, d, "app", "o/app", "main")
	key := putRelease(t, d, store, app.ID, "1", 1, "feature", "new")

	ret := New(d, store, Config{RecencyGuard: time.Hour, DeletedBranches: true, Enforce: true})
	rep, err := ret.RunDeletedBranches(ctx, fakeRefs{defaults: map[string]string{"o/app": "main"}})
	require.NoError(t, err)
	assert.Empty(t, rep.DeletedBranchReleases)
	ok, _ := store.Exists(ctx, key)
	assert.True(t, ok)
}

// clockAt is a clock a fixed time after a base that makes every release old.
func clockAt(after time.Duration) func() time.Time {
	base := time.Now().Add(365 * 24 * time.Hour).Truncate(time.Second)
	return func() time.Time { return base.Add(after) }
}

// A delete acts on the plan's list alone. It skips a release that changed
// after the plan, and it asks GitHub nothing.
func TestDeleteBranchReleases_DeletesWhatThePlanListed(t *testing.T) {
	t.Serial()
	d, store, _ := setup(t)
	ctx := context.Background()
	app := linkedProject(t, d, "app", "o/app", "main")
	doomed := putRelease(t, d, store, app.ID, "1", 1, "gone", "gone-1")
	moved := putRelease(t, d, store, app.ID, "2", 2, "gone", "gone-2")

	rc := fakeRefs{defaults: map[string]string{"o/app": "main"}}
	ret := New(d, store, Config{RecencyGuard: time.Hour, DeletedBranches: true})
	ret.clock = clockAt(0)

	var p countProgress
	plan, err := ret.WatchPlanDeletedBranches(ctx, rc, &p)
	require.NoError(t, err)
	require.Len(t, plan.DeletedBranchReleases, 2)
	assert.False(t, plan.Enforced)
	assert.Equal(t, 1, p.total)
	assert.Equal(t, 1, p.asked, "one repository answers for all of its branches")
	require.Len(t, p.checked, 1)
	assert.Equal(t, 2, p.checked[0].Releases)

	_, err = d.DB.ExecContext(ctx, "UPDATE releases SET git_branch = 'other' WHERE version = '2'")
	require.NoError(t, err)

	rep, err := ret.DeleteBranchReleases(ctx, plan.DeletedBranchReleases)
	require.NoError(t, err)
	assert.True(t, rep.Enforced)
	require.Len(t, rep.DeletedBranchReleases, 1)
	assert.Equal(t, "1", rep.DeletedBranchReleases[0].Version)
	_, err = d.GetRelease(ctx, app.ID, "1")
	assert.ErrorIs(t, err, db.ErrNotFound)
	_, err = d.GetRelease(ctx, app.ID, "2")
	assert.NoError(t, err, "a release whose branch changed after the plan stays")
	ok, _ := store.Exists(ctx, doomed)
	assert.False(t, ok)
	ok, _ = store.Exists(ctx, moved)
	assert.True(t, ok)

	rep, err = ret.DeleteBranchReleases(ctx, plan.DeletedBranchReleases)
	require.NoError(t, err)
	assert.Empty(t, rep.DeletedBranchReleases, "a release that is gone is skipped")
}

type countProgress struct {
	total   int
	asked   int
	checked []BranchCheck
}

func (c *countProgress) Total(n int)            { c.total = n }
func (c *countProgress) Asking(string)          { c.asked++ }
func (c *countProgress) Checked(bc BranchCheck) { c.checked = append(c.checked, bc) }
