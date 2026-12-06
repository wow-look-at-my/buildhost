// RefChecker answers what a GitHub repository holds.

package retention

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/wow-look-at-my/buildhost/internal/auth"
	"github.com/wow-look-at-my/buildhost/internal/db"
	"github.com/wow-look-at-my/go-containers/set"
)

// RefChecker opens a GitHub repository. An error means GitHub did not answer
// for it, and the pass keeps every branch of that repository.
type RefChecker interface {
	Open(ctx context.Context, repo string) (RepoRefs, error)
}

// RepoRefs answers what one repository holds. Every answer must come from the
// credential that opened the repository.
type RepoRefs interface {
	DefaultBranch() string
	// Branches lists every branch. An error means the list is not complete.
	Branches(ctx context.Context) (set.Set[string], error)
}

// GitHubRefChecker asks GitHub through the mirror.
type GitHubRefChecker struct{}

func (GitHubRefChecker) Open(ctx context.Context, repo string) (RepoRefs, error) {
	v, err := auth.OpenRepoView(ctx, repo)
	if err != nil {
		return nil, err
	}
	return v, nil
}

// The states of a BranchCheck. Only BranchDeleted releases are evicted.
const (
	// BranchDeleted is a name the repository's full branch list does not hold.
	BranchDeleted = "deleted"
	BranchPresent = "present"
	BranchDefault = "default"
	// BranchUnknown is a branch of a repository GitHub did not answer for. Its builds stay.
	BranchUnknown = "unknown"
)

// BranchCheck is the answer for one non-default branch of one project.
type BranchCheck struct {
	ProjectName string
	GithubRepo  string
	Branch      string
	State       string
	Error       string
	Releases    int
}

// Progress receives the deleted-branch pass as it runs. The pass calls it from
// its own goroutine, one call at a time.
type Progress interface {
	// Total gives the number of branches the pass checks. It comes before any other call.
	Total(branches int)
	// Asking names the GitHub request the pass sends next.
	Asking(what string)
	// Checked gives the final answer for one branch.
	Checked(c BranchCheck)
}

type noProgress struct{}

func (noProgress) Total(int)           {}
func (noProgress) Asking(string)       {}
func (noProgress) Checked(BranchCheck) {}

// PlanDeletedBranches computes what RunDeletedBranches would delete.
func (r *Retention) PlanDeletedBranches(ctx context.Context, rc RefChecker) (Report, error) {
	return r.deletedBranches(ctx, rc, false, noProgress{})
}

// RunDeletedBranches deletes every release past the recency guard on a
// non-default branch.
func (r *Retention) RunDeletedBranches(ctx context.Context, rc RefChecker) (Report, error) {
	return r.deletedBranches(ctx, rc, r.cfg.Enforce, noProgress{})
}

// WatchPlanDeletedBranches is PlanDeletedBranches, and it reports each step to p.
// It never deletes.
func (r *Retention) WatchPlanDeletedBranches(ctx context.Context, rc RefChecker, p Progress) (Report, error) {
	return r.deletedBranches(ctx, rc, false, p)
}

// DeleteBranchReleases deletes the releases an earlier plan listed, and asks
// GitHub nothing. A release that is gone, or whose ID now names another
// release, is skipped.
func (r *Retention) DeleteBranchReleases(ctx context.Context, refs []ReleaseRef) (Report, error) {
	rep := Report{Enforced: true}
	var ids []int64
	for _, ref := range refs {
		rel, err := r.db.GetRelease(ctx, ref.ProjectID, ref.Version)
		if errors.Is(err, db.ErrNotFound) {
			continue
		}
		if err != nil {
			return rep, fmt.Errorf("read release %s %s: %w", ref.ProjectName, ref.Version, err)
		}
		if rel.ID != ref.ID || rel.GitBranch != ref.Branch {
			continue
		}
		rep.DeletedBranchReleases = append(rep.DeletedBranchReleases, ref)
		ids = append(ids, ref.ID)
	}
	return rep, r.evict(ctx, &rep, rep.DeletedBranchReleases, ids, true)
}

func (r *Retention) deletedBranches(ctx context.Context, rc RefChecker, enforce bool, p Progress) (Report, error) {
	rep := Report{Enforced: enforce}
	if !r.cfg.DeletedBranches {
		p.Total(0)
		return rep, nil
	}
	rows, err := r.db.ListNonDefaultBranchReleases(ctx, r.clock().Add(-r.cfg.RecencyGuard))
	if err != nil {
		return rep, fmt.Errorf("list non-default branch releases: %w", err)
	}
	counts := map[string]int{} // project + branch -> number of releases
	for _, row := range rows {
		counts[row.ProjectName+"\x00"+row.GitBranch]++
	}
	p.Total(len(counts))

	// A repoAnswer with an error keeps every branch of the repository.
	type repoAnswer struct {
		defaultBranch string
		branches      set.Set[string]
		err           error
	}
	repos := map[string]repoAnswer{}
	checks := map[string]int{} // project + branch -> index in rep.BranchChecks
	var ids []int64

	for _, row := range rows {
		key := row.ProjectName + "\x00" + row.GitBranch
		i, seen := checks[key]
		if !seen {
			ans, ok := repos[row.GithubRepo]
			if !ok {
				p.Asking(row.GithubRepo)
				refs, err := rc.Open(ctx, row.GithubRepo)
				if err == nil {
					ans.defaultBranch = refs.DefaultBranch()
					ans.branches, err = refs.Branches(ctx)
				}
				ans.err = err
				repos[row.GithubRepo] = ans
			}
			c := BranchCheck{ProjectName: row.ProjectName, GithubRepo: row.GithubRepo, Branch: row.GitBranch, Releases: counts[key]}
			switch {
			case ans.err != nil:
				c.State, c.Error = BranchUnknown, ans.err.Error()
			case row.GitBranch == ans.defaultBranch:
				c.State = BranchDefault
			case ans.branches.Contains(row.GitBranch):
				c.State = BranchPresent
			default:
				c.State = BranchDeleted
			}
			if c.State == BranchUnknown {
				slog.ErrorContext(ctx, "retention: kept builds of a branch GitHub did not confirm as deleted",
					"project", c.ProjectName, "repo", c.GithubRepo, "branch", c.Branch, "err", c.Error)
			}
			i = len(rep.BranchChecks)
			checks[key] = i
			rep.BranchChecks = append(rep.BranchChecks, c)
			p.Checked(c)
		}
		if rep.BranchChecks[i].State == BranchDeleted {
			rep.DeletedBranchReleases = append(rep.DeletedBranchReleases,
				ReleaseRef{ID: row.ID, ProjectID: row.ProjectID, ProjectName: row.ProjectName, Branch: row.GitBranch, Version: row.Version})
			ids = append(ids, row.ID)
		}
	}

	return rep, r.evict(ctx, &rep, rep.DeletedBranchReleases, ids, enforce)
}
