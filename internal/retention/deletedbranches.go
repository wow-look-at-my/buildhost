// RefChecker answers what a GitHub repository holds.

package retention

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/wow-look-at-my/buildhost/internal/auth"
	"github.com/wow-look-at-my/buildhost/internal/db"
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
	Ref(ctx context.Context, name string) (auth.RefStatus, error)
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
	// BranchAbsent is a branch GitHub does not hold, for less time than the window.
	BranchAbsent = "absent"
	// BranchUnverified is a label GitHub does not hold and buildhost never saw in the repository. Its builds stay.
	BranchUnverified = "unverified"
	BranchPresent    = "present"
	BranchDefault    = "default"
	BranchUnknown    = "unknown"
)

// BranchCheck is the answer for one non-default branch of one project.
type BranchCheck struct {
	ProjectName string
	GithubRepo  string
	Branch      string
	State       string
	Error       string
	Releases    int
	// AbsentSince is the first pass that found the branch gone. DeleteAfter is AbsentSince plus the window.
	AbsentSince time.Time
	DeleteAfter time.Time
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
	if r.cfg.DeletedBranchWindow <= 0 {
		p.Total(0)
		return rep, nil
	}
	now := r.clock()
	rows, err := r.db.ListNonDefaultBranchReleases(ctx, now.Add(-r.cfg.RecencyGuard))
	if err != nil {
		return rep, fmt.Errorf("list non-default branch releases: %w", err)
	}
	counts := map[string]int{} // project + branch -> number of releases
	for _, row := range rows {
		counts[row.ProjectName+"\x00"+row.GitBranch]++
	}
	p.Total(len(counts))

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
				p.Asking(row.GithubRepo)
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
			c := BranchCheck{ProjectName: row.ProjectName, GithubRepo: row.GithubRepo, Branch: row.GitBranch, Releases: counts[key]}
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
				p.Asking(row.GithubRepo + " " + row.GitBranch)
				st, err := ans.refs.Ref(ctx, row.GitBranch)
				switch {
				case err != nil:
					c.State, c.Error = BranchUnknown, err.Error()
				case st.Present:
					c.State = BranchPresent
				default:
					known := st.Existed
					if known {
						// GitHub's history is proof for a branch that went before buildhost saw it.
						if err := r.db.MarkRefKnown(ctx, row.ProjectID, row.GitBranch); err != nil {
							return rep, fmt.Errorf("record known ref: %w", err)
						}
					} else if known, err = r.db.IsRefKnown(ctx, row.ProjectID, row.GitBranch); err != nil {
						return rep, fmt.Errorf("read known ref: %w", err)
					}
					if !known {
						// The label can be a fork's branch, a channel name or a commit, and GitHub holds none of them.
						c.State = BranchUnverified
						break
					}
					// The branch must stay gone for the whole window. GitHub's own time counts when it gives one.
					since := st.GoneSince
					if since.IsZero() {
						if since, err = r.db.RefAbsentSince(ctx, row.ProjectID, row.GitBranch, now); err != nil {
							return rep, err
						}
					}
					c.AbsentSince, c.DeleteAfter = since, since.Add(r.cfg.DeletedBranchWindow)
					c.State = BranchAbsent
					if !now.Before(c.DeleteAfter) {
						c.State = BranchDeleted
					}
				}
			}
			if c.State == BranchPresent || c.State == BranchDefault {
				// GitHub holds the ref, which is the proof a later deletion needs.
				if err := r.db.MarkRefKnown(ctx, row.ProjectID, row.GitBranch); err != nil {
					return rep, fmt.Errorf("record known ref: %w", err)
				}
				// A branch that exists again starts a new wait if it goes away later.
				if err := r.db.ClearRefAbsent(ctx, row.ProjectID, row.GitBranch); err != nil {
					return rep, fmt.Errorf("clear ref absence: %w", err)
				}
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
