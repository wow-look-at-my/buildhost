// RefChecker answers what a GitHub repository holds.

package retention

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/wow-look-at-my/buildhost/internal/auth"
)

// RefChecker opens a GitHub repository. An error means GitHub did not answer
// for it, and the pass keeps every branch of that repository.
type RefChecker interface {
	Open(ctx context.Context, repo string) (RepoRefs, error)
}

// RepoRefs answers what one repository holds. Every answer must come from the
// credential that opened the repository.
type RepoRefs interface {
	RepoID() string
	DefaultBranch() string
	RefPresent(ctx context.Context, name string) (bool, error)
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
	BranchDeleted = "deleted"
	BranchPresent = "present"
	BranchDefault = "default"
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

// PlanDeletedBranches computes what RunDeletedBranches would delete, and
// changes nothing.
func (r *Retention) PlanDeletedBranches(ctx context.Context, rc RefChecker) (Report, error) {
	return r.deletedBranches(ctx, rc, false)
}

// RunDeletedBranches deletes every release older than the deleted-branch window
// on a non-default branch that GitHub confirms is gone from the project's repo.
func (r *Retention) RunDeletedBranches(ctx context.Context, rc RefChecker) (Report, error) {
	return r.deletedBranches(ctx, rc, r.cfg.Enforce)
}

func (r *Retention) deletedBranches(ctx context.Context, rc RefChecker, enforce bool) (Report, error) {
	rep := Report{Enforced: enforce}
	if r.cfg.DeletedBranchWindow <= 0 {
		return rep, nil
	}
	// A build must be past the window and past the recency guard.
	age := max(r.cfg.DeletedBranchWindow, r.cfg.RecencyGuard)
	rows, err := r.db.ListNonDefaultBranchReleases(ctx, r.clock().Add(-age))
	if err != nil {
		return rep, fmt.Errorf("list non-default branch releases: %w", err)
	}

	type repoAnswer struct {
		refs RepoRefs
		err  error
	}
	repos := map[string]repoAnswer{}
	pinned := map[int64]string{} // project id -> the GitHub repository id the project records
	checks := map[string]int{}   // project + branch -> index in rep.BranchChecks
	var ids []int64

	for _, row := range rows {
		key := row.ProjectName + "\x00" + row.GitBranch
		i, seen := checks[key]
		if !seen {
			ans, ok := repos[row.GithubRepo]
			if !ok {
				refs, err := rc.Open(ctx, row.GithubRepo)
				ans = repoAnswer{refs: refs, err: err}
				repos[row.GithubRepo] = ans
			}
			pin, ok := pinned[row.ProjectID]
			if !ok {
				p, err := r.db.GetProject(ctx, row.ProjectName)
				if err != nil {
					return rep, fmt.Errorf("read project %s: %w", row.ProjectName, err)
				}
				pin = p.GithubRepoID
				pinned[row.ProjectID] = pin
			}
			c := BranchCheck{ProjectName: row.ProjectName, GithubRepo: row.GithubRepo, Branch: row.GitBranch}
			switch {
			case ans.err != nil:
				c.State, c.Error = BranchUnknown, ans.err.Error()
			case pin != "" && ans.refs.RepoID() != pin:
				// Another repository holds the name now, and it has none of this project's branches.
				c.State = BranchUnknown
				c.Error = fmt.Sprintf("GitHub's %s has repository id %q, and the project records %q", row.GithubRepo, ans.refs.RepoID(), pin)
			case row.GitBranch == ans.refs.DefaultBranch():
				c.State = BranchDefault
			default:
				present, err := ans.refs.RefPresent(ctx, row.GitBranch)
				switch {
				case err != nil:
					c.State, c.Error = BranchUnknown, err.Error()
				case present:
					c.State = BranchPresent
				default:
					c.State = BranchDeleted
				}
			}
			if c.State == BranchUnknown {
				slog.ErrorContext(ctx, "retention: kept builds of a branch GitHub did not confirm as deleted",
					"project", c.ProjectName, "repo", c.GithubRepo, "branch", c.Branch, "err", c.Error)
			}
			i = len(rep.BranchChecks)
			checks[key] = i
			rep.BranchChecks = append(rep.BranchChecks, c)
		}
		rep.BranchChecks[i].Releases++
		if rep.BranchChecks[i].State == BranchDeleted {
			rep.DeletedBranchReleases = append(rep.DeletedBranchReleases,
				ReleaseRef{ID: row.ID, ProjectID: row.ProjectID, ProjectName: row.ProjectName, Branch: row.GitBranch, Version: row.Version})
			ids = append(ids, row.ID)
		}
	}

	return rep, r.evict(ctx, &rep, rep.DeletedBranchReleases, ids, enforce)
}
