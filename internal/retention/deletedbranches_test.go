package retention

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/buildhost/internal/auth"
	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/go-containers/set"
)

// fakeRefs is a RefChecker over a fixed set of refs per repo.
type fakeRefs struct {
	defaults map[string]string
	ids      map[string]string // repo -> the repository id GitHub reports
	present  set.Set[string]   // repo + ":" + name
	broken   set.Set[string]   // repo + ":" + name answers an error
	// deletedAt is GitHub's history: repo + ":" + name was a branch, deleted at that time.
	deletedAt map[string]time.Time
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

func (r fakeRepo) RepoID() string        { return r.f.ids[r.repo] }
func (r fakeRepo) DefaultBranch() string { return r.f.defaults[r.repo] }

func (r fakeRepo) Ref(_ context.Context, name string) (auth.RefStatus, error) {
	key := r.repo + ":" + name
	if r.f.broken.Contains(key) {
		return auth.RefStatus{}, errors.New("GitHub answered 403")
	}
	if r.f.present.Contains(key) {
		return auth.RefStatus{Present: true}, nil
	}
	if at, ok := r.f.deletedAt[key]; ok {
		return auth.RefStatus{Existed: true, GoneSince: at}, nil
	}
	return auth.RefStatus{}, nil
}

func linkedProject(t *testing.T, d *db.DB, name, repo, defaultBranch string) *db.Project {
	t.Helper()
	ctx := context.Background()
	p := &db.Project{Name: name, Versioning: db.VersioningAuto, GithubRepo: repo}
	require.NoError(t, d.CreateProject(ctx, p))
	require.NoError(t, d.SetProjectDefaultBranch(ctx, p.ID, defaultBranch))
	return p
}

// knownRefs records the proof a deletion needs: the ref existed in the repository.
func knownRefs(t *testing.T, d *db.DB, projectID int64, branches ...string) {
	t.Helper()
	for _, b := range branches {
		require.NoError(t, d.MarkRefKnown(context.Background(), projectID, b))
	}
}

func TestDeletedBranches_EvictsOnlyConfirmedGone(t *testing.T) {
	t.Serial()
	d, store, _ := setup(t)
	ctx := context.Background()
	app := linkedProject(t, d, "app", "o/app", "main")
	gone := linkedProject(t, d, "gone", "o/gone", "main")
	knownRefs(t, d, app.ID, "feature/x", "8/merge")

	keep := map[string]string{
		"main":      putRelease(t, d, store, app.ID, "1", 1, "main", "main-1"),
		"live":      putRelease(t, d, store, app.ID, "2", 2, "live", "live-2"),
		"tag":       putRelease(t, d, store, app.ID, "3", 3, "v1.0.0", "tag-3"),
		"flaky":     putRelease(t, d, store, app.ID, "4", 4, "flaky", "flaky-4"),
		"renamed":   putRelease(t, d, store, app.ID, "5", 5, "trunk", "trunk-5"),
		"unchecked": putRelease(t, d, store, gone.ID, "1", 1, "feature", "gone-1"),
		"label":     putRelease(t, d, store, app.ID, "9", 9, "nightly", "nightly-9"),
	}
	doomed := []string{
		putRelease(t, d, store, app.ID, "6", 6, "feature/x", "x-6"),
		putRelease(t, d, store, app.ID, "7", 7, "feature/x", "x-7"),
		putRelease(t, d, store, app.ID, "8", 8, "8/merge", "pr-8"),
	}

	rc := fakeRefs{
		// GitHub reports trunk as the default although buildhost still stores main.
		defaults: map[string]string{"o/app": "trunk"},
		present:  set.Of("o/app:live", "o/app:v1.0.0"),
		broken:   set.Of("o/app:flaky"),
	}

	ret := New(d, store, Config{RecencyGuard: time.Hour, DeletedBranchWindow: 24 * time.Hour, Enforce: true})
	ret.clock = clockAt(0)

	first, err := ret.RunDeletedBranches(ctx, rc)
	require.NoError(t, err)
	assert.Empty(t, first.DeletedBranchReleases, "the first pass that finds a branch gone deletes nothing")
	for _, c := range first.BranchChecks {
		if c.Branch == "feature/x" || c.Branch == "8/merge" {
			assert.Equal(t, BranchAbsent, c.State, c.Branch)
			assert.Equal(t, c.AbsentSince.Add(24*time.Hour), c.DeleteAfter, c.Branch)
		}
	}

	ret.clock = clockAt(25 * time.Hour)
	plan, err := ret.PlanDeletedBranches(ctx, rc)
	require.NoError(t, err)
	assert.False(t, plan.Enforced)
	assert.Len(t, plan.DeletedBranchReleases, 3)
	assert.Equal(t, 3, plan.BlobsDeleted)
	for _, key := range doomed {
		ok, _ := store.Exists(ctx, key)
		assert.True(t, ok, "a plan deletes nothing")
	}

	rep, err := ret.RunDeletedBranches(ctx, rc)
	require.NoError(t, err)
	assert.True(t, rep.Enforced)
	assert.Len(t, rep.DeletedBranchReleases, 3)
	assert.Equal(t, 3, rep.Releases())

	states := map[string]string{}
	for _, c := range rep.BranchChecks {
		states[c.ProjectName+"@"+c.Branch] = c.State
	}
	assert.Equal(t, map[string]string{
		"app@live":      BranchPresent,
		"app@v1.0.0":    BranchPresent,
		"app@flaky":     BranchUnknown,
		"app@trunk":     BranchDefault,
		"app@feature/x": BranchDeleted,
		"app@8/merge":   BranchDeleted,
		"app@nightly":   BranchUnverified,
		"gone@feature":  BranchUnknown,
	}, states, "main is the stored default, so the query never lists it")

	for _, key := range doomed {
		ok, _ := store.Exists(ctx, key)
		assert.False(t, ok, "blob %s on a deleted branch must go", key)
	}
	for name, key := range keep {
		ok, _ := store.Exists(ctx, key)
		assert.True(t, ok, "%s must stay", name)
	}
}

func TestDeletedBranches_RecencyGuardKeepsNewBuilds(t *testing.T) {
	t.Serial()
	d, store, _ := setup(t)
	ctx := context.Background()
	app := linkedProject(t, d, "app", "o/app", "main")
	key := putRelease(t, d, store, app.ID, "1", 1, "feature", "new")

	ret := New(d, store, Config{RecencyGuard: time.Hour, DeletedBranchWindow: 24 * time.Hour, Enforce: true})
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

const day = 24 * time.Hour

// The window counts from the first pass that finds the branch gone. The age of
// the build does not shorten it.
func TestDeletedBranches_WindowCountsFromTheFirstAbsence(t *testing.T) {
	t.Serial()
	d, store, _ := setup(t)
	ctx := context.Background()
	app := linkedProject(t, d, "app", "o/app", "main")
	key := putRelease(t, d, store, app.ID, "1", 1, "feature", "old")
	knownRefs(t, d, app.ID, "feature")
	rc := fakeRefs{defaults: map[string]string{"o/app": "main"}}

	ret := New(d, store, Config{RecencyGuard: time.Hour, DeletedBranchWindow: 30 * day, Enforce: true})
	for _, after := range []time.Duration{0, 29 * day} {
		ret.clock = clockAt(after)
		rep, err := ret.RunDeletedBranches(ctx, rc)
		require.NoError(t, err)
		assert.Empty(t, rep.DeletedBranchReleases)
		require.Len(t, rep.BranchChecks, 1)
		assert.Equal(t, BranchAbsent, rep.BranchChecks[0].State)
		ok, _ := store.Exists(ctx, key)
		assert.True(t, ok, "a build stays while its branch is gone for less than the window")
	}

	ret.clock = clockAt(31 * day)
	rep, err := ret.RunDeletedBranches(ctx, rc)
	require.NoError(t, err)
	assert.Len(t, rep.DeletedBranchReleases, 1)
	ok, _ := store.Exists(ctx, key)
	assert.False(t, ok, "a build goes after its branch stayed gone for the window")
}

// A branch that someone deleted and pushed again keeps its builds. A later
// deletion starts a new wait.
func TestDeletedBranches_BranchThatComesBackKeepsItsBuilds(t *testing.T) {
	t.Serial()
	d, store, _ := setup(t)
	ctx := context.Background()
	app := linkedProject(t, d, "app", "o/app", "main")
	key := putRelease(t, d, store, app.ID, "1", 1, "feature", "kept")
	knownRefs(t, d, app.ID, "feature")
	gone := fakeRefs{defaults: map[string]string{"o/app": "main"}}
	back := fakeRefs{defaults: map[string]string{"o/app": "main"}, present: set.Of("o/app:feature")}

	ret := New(d, store, Config{RecencyGuard: time.Hour, DeletedBranchWindow: 30 * day, Enforce: true})
	steps := []struct {
		after time.Duration
		refs  fakeRefs
		state string
	}{
		{0, gone, BranchAbsent},
		{10 * day, back, BranchPresent},
		{20 * day, gone, BranchAbsent},
		{45 * day, gone, BranchAbsent},
	}
	for _, s := range steps {
		ret.clock = clockAt(s.after)
		rep, err := ret.RunDeletedBranches(ctx, s.refs)
		require.NoError(t, err)
		require.Len(t, rep.BranchChecks, 1)
		assert.Equal(t, s.state, rep.BranchChecks[0].State, "after %s", s.after)
		assert.Empty(t, rep.DeletedBranchReleases, "after %s", s.after)
	}
	ok, _ := store.Exists(ctx, key)
	assert.True(t, ok, "the second wait started on day 20, so day 45 is inside it")

	ret.clock = clockAt(51 * day)
	rep, err := ret.RunDeletedBranches(ctx, gone)
	require.NoError(t, err)
	assert.Len(t, rep.DeletedBranchReleases, 1)
}

// A release's branch is a free label. A fork's branch, a channel name and a
// commit all get no answer from GitHub, and none of them is a deleted branch.
func TestDeletedBranches_LabelWithNoProofIsNeverDeleted(t *testing.T) {
	t.Serial()
	d, store, _ := setup(t)
	ctx := context.Background()
	app := linkedProject(t, d, "app", "o/app", "main")
	keys := []string{
		putRelease(t, d, store, app.ID, "1", 1, "nightly", "channel"),
		putRelease(t, d, store, app.ID, "2", 2, "contributor-fix", "fork"),
		putRelease(t, d, store, app.ID, "3", 3, "0123abc", "commit"),
	}
	rc := fakeRefs{defaults: map[string]string{"o/app": "main"}}

	ret := New(d, store, Config{RecencyGuard: time.Hour, DeletedBranchWindow: 30 * day, Enforce: true})
	for _, after := range []time.Duration{0, 31 * day, 400 * day} {
		ret.clock = clockAt(after)
		rep, err := ret.RunDeletedBranches(ctx, rc)
		require.NoError(t, err)
		assert.Empty(t, rep.DeletedBranchReleases, "after %s", after)
		require.Len(t, rep.BranchChecks, 3)
		for _, c := range rep.BranchChecks {
			assert.Equal(t, BranchUnverified, c.State, "%s after %s", c.Branch, after)
			assert.True(t, c.AbsentSince.IsZero(), "no wait starts for %s", c.Branch)
		}
	}
	for _, key := range keys {
		ok, _ := store.Exists(ctx, key)
		assert.True(t, ok)
	}
}

// A branch can go before buildhost has any record of it. GitHub's history
// proves it was a branch and gives the time. The first pass can delete the
// builds of a branch that went longer ago than the window.
func TestDeletedBranches_GitHubHistoryProvesABranchDeletedEarlier(t *testing.T) {
	t.Serial()
	d, store, _ := setup(t)
	ctx := context.Background()
	app := linkedProject(t, d, "app", "o/app", "main")
	old := putRelease(t, d, store, app.ID, "1", 1, "long-gone", "old")
	recent := putRelease(t, d, store, app.ID, "2", 2, "just-gone", "recent")
	untimed := putRelease(t, d, store, app.ID, "3", 3, "no-time", "untimed")
	label := putRelease(t, d, store, app.ID, "4", 4, "nightly", "label")

	now := clockAt(0)
	rc := fakeRefs{
		defaults: map[string]string{"o/app": "main"},
		deletedAt: map[string]time.Time{
			"o/app:long-gone": now().Add(-40 * day),
			"o/app:just-gone": now().Add(-5 * day),
			"o/app:no-time":   {},
		},
	}
	ret := New(d, store, Config{RecencyGuard: time.Hour, DeletedBranchWindow: 30 * day, Enforce: true})
	ret.clock = now

	plan, err := ret.PlanDeletedBranches(ctx, rc)
	require.NoError(t, err)
	require.Len(t, plan.DeletedBranchReleases, 1, "the preview lists the build before anything deletes it")
	assert.Equal(t, "long-gone", plan.DeletedBranchReleases[0].Branch)

	rep, err := ret.RunDeletedBranches(ctx, rc)
	require.NoError(t, err)
	require.Len(t, rep.DeletedBranchReleases, 1)

	checks := map[string]BranchCheck{}
	for _, c := range rep.BranchChecks {
		checks[c.Branch] = c
	}
	assert.Equal(t, BranchDeleted, checks["long-gone"].State)
	assert.Equal(t, BranchAbsent, checks["just-gone"].State)
	assert.True(t, checks["just-gone"].DeleteAfter.Equal(now().Add(25*day)), "the wait counts from GitHub's deletion time")
	assert.Equal(t, BranchAbsent, checks["no-time"].State, "with no time from GitHub the wait starts at this pass")
	assert.True(t, checks["no-time"].AbsentSince.Equal(now()))
	assert.Equal(t, BranchUnverified, checks["nightly"].State, "GitHub has no history for a label")

	ok, _ := store.Exists(ctx, old)
	assert.False(t, ok, "the branch went 40 days ago")
	for _, key := range []string{recent, untimed, label} {
		ok, _ := store.Exists(ctx, key)
		assert.True(t, ok)
	}
}

// A pass that finds the branch on GitHub is proof that it existed. Its builds
// can go after it is deleted later.
func TestDeletedBranches_BranchSeenOnGitHubIsProof(t *testing.T) {
	t.Serial()
	d, store, _ := setup(t)
	ctx := context.Background()
	app := linkedProject(t, d, "app", "o/app", "main")
	key := putRelease(t, d, store, app.ID, "1", 1, "feature", "seen")
	live := fakeRefs{defaults: map[string]string{"o/app": "main"}, present: set.Of("o/app:feature")}
	gone := fakeRefs{defaults: map[string]string{"o/app": "main"}}

	ret := New(d, store, Config{RecencyGuard: time.Hour, DeletedBranchWindow: 30 * day, Enforce: true})
	ret.clock = clockAt(0)
	_, err := ret.PlanDeletedBranches(ctx, live)
	require.NoError(t, err)

	ret.clock = clockAt(1 * day)
	rep, err := ret.RunDeletedBranches(ctx, gone)
	require.NoError(t, err)
	require.Len(t, rep.BranchChecks, 1)
	assert.Equal(t, BranchAbsent, rep.BranchChecks[0].State)

	ret.clock = clockAt(32 * day)
	rep, err = ret.RunDeletedBranches(ctx, gone)
	require.NoError(t, err)
	assert.Len(t, rep.DeletedBranchReleases, 1)
	ok, _ := store.Exists(ctx, key)
	assert.False(t, ok)
}

// A preview records the absence too, so the wait can start from a check.
func TestDeletedBranches_PlanStartsTheWait(t *testing.T) {
	t.Serial()
	d, store, _ := setup(t)
	ctx := context.Background()
	app := linkedProject(t, d, "app", "o/app", "main")
	putRelease(t, d, store, app.ID, "1", 1, "feature", "old")
	knownRefs(t, d, app.ID, "feature")
	rc := fakeRefs{defaults: map[string]string{"o/app": "main"}}

	ret := New(d, store, Config{RecencyGuard: time.Hour, DeletedBranchWindow: 30 * day, Enforce: true})
	ret.clock = clockAt(0)
	_, err := ret.PlanDeletedBranches(ctx, rc)
	require.NoError(t, err)

	ret.clock = clockAt(31 * day)
	rep, err := ret.RunDeletedBranches(ctx, rc)
	require.NoError(t, err)
	assert.Len(t, rep.DeletedBranchReleases, 1)
}

// A repository name can pass to another repository. That one has none of the
// project's branches, so its 404s say nothing about them.
func TestDeletedBranches_AnotherRepositoryUnderTheNameKeepsBuilds(t *testing.T) {
	t.Serial()
	d, store, _ := setup(t)
	ctx := context.Background()
	p := &db.Project{Name: "app", Versioning: db.VersioningAuto, GithubRepo: "o/app", GithubRepoID: "111"}
	require.NoError(t, d.CreateProject(ctx, p))
	require.NoError(t, d.SetProjectDefaultBranch(ctx, p.ID, "main"))
	key := putRelease(t, d, store, p.ID, "1", 1, "feature", "mine")
	knownRefs(t, d, p.ID, "feature")

	ret := New(d, store, Config{RecencyGuard: time.Hour, DeletedBranchWindow: 24 * time.Hour, Enforce: true})
	ret.clock = clockAt(0)

	other := fakeRefs{defaults: map[string]string{"o/app": "main"}, ids: map[string]string{"o/app": "999"}}
	rep, err := ret.RunDeletedBranches(ctx, other)
	require.NoError(t, err)
	assert.Empty(t, rep.DeletedBranchReleases)
	require.Len(t, rep.BranchChecks, 1)
	assert.Equal(t, BranchUnknown, rep.BranchChecks[0].State)
	assert.Contains(t, rep.BranchChecks[0].Error, "999")
	ok, _ := store.Exists(ctx, key)
	assert.True(t, ok, "a build stays when the repository id differs")

	same := fakeRefs{defaults: map[string]string{"o/app": "main"}, ids: map[string]string{"o/app": "111"}}
	rep, err = ret.RunDeletedBranches(ctx, same)
	require.NoError(t, err)
	require.Len(t, rep.BranchChecks, 1)
	assert.Equal(t, BranchAbsent, rep.BranchChecks[0].State, "the other repository's 404 started no wait")

	ret.clock = clockAt(25 * time.Hour)
	rep, err = ret.RunDeletedBranches(ctx, same)
	require.NoError(t, err)
	assert.Len(t, rep.DeletedBranchReleases, 1, "the recorded repository confirms the branch is gone")
}

// A zero window turns the pass off. It asks GitHub nothing and deletes nothing.
func TestDeletedBranches_ZeroWindowTurnsThePassOff(t *testing.T) {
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

// A delete acts on the plan's list alone. It skips a release that changed
// after the plan, and it asks GitHub nothing.
func TestDeleteBranchReleases_DeletesWhatThePlanListed(t *testing.T) {
	t.Serial()
	d, store, _ := setup(t)
	ctx := context.Background()
	app := linkedProject(t, d, "app", "o/app", "main")
	knownRefs(t, d, app.ID, "gone")
	doomed := putRelease(t, d, store, app.ID, "1", 1, "gone", "gone-1")
	moved := putRelease(t, d, store, app.ID, "2", 2, "gone", "gone-2")

	rc := fakeRefs{defaults: map[string]string{"o/app": "main"}, deletedAt: map[string]time.Time{"o/app:gone": time.Unix(0, 0)}}
	ret := New(d, store, Config{RecencyGuard: time.Hour, DeletedBranchWindow: 24 * time.Hour})
	ret.clock = clockAt(48 * time.Hour)

	var p countProgress
	plan, err := ret.WatchPlanDeletedBranches(ctx, rc, &p)
	require.NoError(t, err)
	require.Len(t, plan.DeletedBranchReleases, 2)
	assert.False(t, plan.Enforced)
	assert.Equal(t, 1, p.total)
	assert.Equal(t, 2, p.asked, "the repository and the branch")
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

func (c *countProgress) Total(n int)             { c.total = n }
func (c *countProgress) Asking(string)           { c.asked++ }
func (c *countProgress) Checked(bc BranchCheck)  { c.checked = append(c.checked, bc) }
