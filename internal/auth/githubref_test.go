package auth

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func refStub(t *testing.T, found map[string]string) {
	t.Helper()
	withStubGitHub(t, "", func(w http.ResponseWriter, r *http.Request) {
		body, ok := found[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(w, body)
	})
}

func TestGitHubRefPresent_Branch(t *testing.T) {
	t.Serial()
	refStub(t, map[string]string{"/repos/o/r/branches/feature/x": `{}`})
	present, err := GitHubRefPresent(context.Background(), "o/r", "feature/x")
	require.NoError(t, err)
	assert.True(t, present)
}

func TestGitHubRefPresent_Tag(t *testing.T) {
	t.Serial()
	refStub(t, map[string]string{"/repos/o/r/git/ref/tags/v1.2.3": `{}`})
	present, err := GitHubRefPresent(context.Background(), "o/r", "v1.2.3")
	require.NoError(t, err)
	assert.True(t, present, "a tag build must not read as a deleted branch")
}

func TestGitHubRefPresent_Gone(t *testing.T) {
	t.Serial()
	refStub(t, nil)
	present, err := GitHubRefPresent(context.Background(), "o/r", "feature/x")
	require.NoError(t, err)
	assert.False(t, present)
}

func TestGitHubRefPresent_PullRequest(t *testing.T) {
	t.Serial()
	refStub(t, map[string]string{
		"/repos/o/r/pulls/7": `{"state":"open"}`,
		"/repos/o/r/pulls/8": `{"state":"closed"}`,
	})
	open, err := GitHubRefPresent(context.Background(), "o/r", "7/merge")
	require.NoError(t, err)
	assert.True(t, open, "an open pull request keeps its builds")

	closed, err := GitHubRefPresent(context.Background(), "o/r", "8/merge")
	require.NoError(t, err)
	assert.False(t, closed)

	missing, err := GitHubRefPresent(context.Background(), "o/r", "9/merge")
	require.NoError(t, err)
	assert.False(t, missing)
}

func TestGitHubRefPresent_ErrorIsUnknown(t *testing.T) {
	t.Serial()
	withStubGitHub(t, "", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rate limited", http.StatusForbidden)
	})
	_, err := GitHubRefPresent(context.Background(), "o/r", "feature/x")
	assert.Error(t, err, "a 403 must never read as a deleted branch")
}

func TestGitHubRepoDefaultBranch(t *testing.T) {
	t.Serial()
	refStub(t, map[string]string{"/repos/o/r": `{"default_branch":"trunk"}`})
	got, err := GitHubRepoDefaultBranch(context.Background(), "o/r")
	require.NoError(t, err)
	assert.Equal(t, "trunk", got)

	_, err = GitHubRepoDefaultBranch(context.Background(), "o/missing")
	assert.Error(t, err, "a repository GitHub does not answer for confirms nothing")
}

// A live branch can be named like a pull request ref.
func TestGitHubRefPresent_BranchNamedLikeAPullRequest(t *testing.T) {
	t.Serial()
	refStub(t, map[string]string{
		"/repos/o/r/pulls/7":          `{"state":"closed"}`,
		"/repos/o/r/branches/7/merge": `{}`,
		"/repos/o/r/branches/9/head":  `{}`,
	})
	closed, err := GitHubRefPresent(context.Background(), "o/r", "7/merge")
	require.NoError(t, err)
	assert.True(t, closed, "the branch exists although pull request 7 is closed")

	missing, err := GitHubRefPresent(context.Background(), "o/r", "9/head")
	require.NoError(t, err)
	assert.True(t, missing, "the branch exists although there is no pull request 9")
}

// historyStub answers the activity log of o/r from a map keyed by the ref the
// request names.
func historyStub(t *testing.T, activity map[string]string) *[]string {
	t.Helper()
	asked := &[]string{}
	withStubGitHub(t, "", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r":
			fmt.Fprint(w, `{"id":1,"default_branch":"main"}`)
		case "/repos/o/r/activity":
			*asked = append(*asked, r.URL.RawQuery)
			body, ok := activity[r.URL.Query().Get("ref")]
			if !ok {
				body = `[]`
			}
			fmt.Fprint(w, body)
		default:
			http.NotFound(w, r)
		}
	})
	return asked
}

// GitHub's activity log is the proof for a branch that is already gone, and it
// gives the time the branch went.
func TestRepoView_Ref_HistoryOfADeletedBranch(t *testing.T) {
	t.Serial()
	asked := historyStub(t, map[string]string{
		"refs/heads/feature/x": `[{"activity_type":"branch_deletion","timestamp":"2026-03-04T05:06:07Z"}]`,
		"refs/heads/odd":       `[{"activity_type":"push","timestamp":"2026-03-04T05:06:07Z"}]`,
	})
	ctx := context.Background()
	v, err := OpenRepoView(ctx, "o/r")
	require.NoError(t, err)

	gone, err := v.Ref(ctx, "feature/x")
	require.NoError(t, err)
	assert.False(t, gone.Present)
	assert.True(t, gone.Existed)
	assert.Equal(t, "2026-03-04T05:06:07Z", gone.GoneSince.UTC().Format("2006-01-02T15:04:05Z"))
	assert.Equal(t, []string{"ref=refs/heads/feature/x&per_page=1"}, *asked)

	odd, err := v.Ref(ctx, "odd")
	require.NoError(t, err)
	assert.True(t, odd.Existed, "any entry proves the branch existed")
	assert.True(t, odd.GoneSince.IsZero(), "only a deletion entry gives the time")

	label, err := v.Ref(ctx, "nightly")
	require.NoError(t, err)
	assert.Equal(t, RefStatus{}, label, "a name with no history is not a deleted branch")
}

// A closed pull request proves its ref existed, and gives the close time.
func TestRepoView_Ref_ClosedPullRequest(t *testing.T) {
	t.Serial()
	refStub(t, map[string]string{
		"/repos/o/r":         `{"id":1,"default_branch":"main"}`,
		"/repos/o/r/pulls/8": `{"state":"closed","closed_at":"2026-02-03T04:05:06Z"}`,
	})
	ctx := context.Background()
	v, err := OpenRepoView(ctx, "o/r")
	require.NoError(t, err)

	st, err := v.Ref(ctx, "8/merge")
	require.NoError(t, err)
	assert.False(t, st.Present)
	assert.True(t, st.Existed)
	assert.Equal(t, "2026-02-03T04:05:06Z", st.GoneSince.UTC().Format("2006-01-02T15:04:05Z"))
}

// An activity log that does not answer says nothing about the branch.
func TestRepoView_Ref_HistoryErrorIsUnknown(t *testing.T) {
	t.Serial()
	refStub(t, map[string]string{"/repos/o/r": `{"id":1,"default_branch":"main"}`})
	ctx := context.Background()
	v, err := OpenRepoView(ctx, "o/r")
	require.NoError(t, err)

	_, err = v.Ref(ctx, "feature/x")
	assert.Error(t, err, "the stub answers 404 for the activity log")
}

func TestOpenRepoView_ReportsTheRepositoryID(t *testing.T) {
	t.Serial()
	refStub(t, map[string]string{"/repos/o/r": `{"id":4242,"default_branch":"trunk"}`})
	v, err := OpenRepoView(context.Background(), "o/r")
	require.NoError(t, err)
	assert.Equal(t, "4242", v.RepoID())
	assert.Equal(t, "trunk", v.DefaultBranch())
}

// The credential that read the repository reads its refs too.
func TestRepoView_KeepsTheCredentialThatOpenedIt(t *testing.T) {
	t.Serial()
	seen := map[string]string{}
	withStubGitHub(t, "first", func(w http.ResponseWriter, r *http.Request) {
		seen[r.URL.Path] = r.Header.Get("Authorization")
		if r.URL.Path == "/repos/o/r" {
			fmt.Fprint(w, `{"id":1,"default_branch":"main"}`)
			return
		}
		http.NotFound(w, r)
	})
	v, err := OpenRepoView(context.Background(), "o/r")
	require.NoError(t, err)

	SetGitHubToken("second")
	_, err = v.RefPresent(context.Background(), "feature")
	require.NoError(t, err)
	assert.Equal(t, "Bearer first", seen["/repos/o/r"])
	assert.Equal(t, "Bearer first", seen["/repos/o/r/branches/feature"])
	assert.Equal(t, "Bearer first", seen["/repos/o/r/git/ref/tags/feature"])
}
