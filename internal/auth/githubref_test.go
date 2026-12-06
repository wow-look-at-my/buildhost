package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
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

func TestGitHubRepoDefaultBranch(t *testing.T) {
	t.Serial()
	refStub(t, map[string]string{"/repos/o/r": `{"default_branch":"trunk"}`})
	got, err := GitHubRepoDefaultBranch(context.Background(), "o/r")
	require.NoError(t, err)
	assert.Equal(t, "trunk", got)

	_, err = GitHubRepoDefaultBranch(context.Background(), "o/missing")
	assert.Error(t, err, "a repository GitHub does not answer for confirms nothing")
}

// branchPages serves o/r with the branch list split into the pages given. A
// page past the end fails with failStatus.
func branchPages(t *testing.T, failStatus int, pages ...[]string) map[string]string {
	t.Helper()
	seen := map[string]string{}
	withStubGitHub(t, "first", func(w http.ResponseWriter, r *http.Request) {
		seen[r.URL.Path+"?"+r.URL.RawQuery] = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/repos/o/r":
			// The mirror's repository body carries no id.
			fmt.Fprint(w, `{"default_branch":"main"}`)
		case "/repos/o/r/branches":
			page, err := strconv.Atoi(r.URL.Query().Get("page"))
			if err != nil || page < 1 || page > len(pages) {
				http.Error(w, "no such page", failStatus)
				return
			}
			items := []map[string]string{}
			for _, name := range pages[page-1] {
				items = append(items, map[string]string{"name": name})
			}
			require.NoError(t, json.NewEncoder(w).Encode(items))
		default:
			http.NotFound(w, r)
		}
	})
	return seen
}

func numberedBranches(n int) []string {
	names := make([]string, n)
	for i := range names {
		names[i] = fmt.Sprintf("b%d", i)
	}
	return names
}

func TestRepoView_Branches_ReadsEveryPage(t *testing.T) {
	t.Serial()
	seen := branchPages(t, http.StatusNotFound, numberedBranches(branchPageSize), []string{"feature/x", "main"})
	ctx := context.Background()
	v, err := OpenRepoView(ctx, "o/r")
	require.NoError(t, err)

	// The credential that read the repository reads its branches too.
	SetGitHubToken("second")
	names, err := v.Branches(ctx)
	require.NoError(t, err)
	assert.Equal(t, branchPageSize+2, names.Len())
	assert.True(t, names.Contains("b0"))
	assert.True(t, names.Contains("feature/x"), "a name on the second page is in the list")
	assert.False(t, names.Contains("gone"))
	assert.Equal(t, "Bearer first", seen["/repos/o/r/branches?per_page=100&page=2"])
}

// A full last page makes the pass ask for one more, and that page is empty.
func TestRepoView_Branches_FullLastPage(t *testing.T) {
	t.Serial()
	branchPages(t, http.StatusNotFound, numberedBranches(branchPageSize), nil)
	ctx := context.Background()
	v, err := OpenRepoView(ctx, "o/r")
	require.NoError(t, err)
	names, err := v.Branches(ctx)
	require.NoError(t, err)
	assert.Equal(t, branchPageSize, names.Len())
}

// A page that fails leaves the list incomplete, so there is no list.
func TestRepoView_Branches_FailedPageIsAnError(t *testing.T) {
	t.Serial()
	branchPages(t, http.StatusBadGateway, numberedBranches(branchPageSize))
	ctx := context.Background()
	v, err := OpenRepoView(ctx, "o/r")
	require.NoError(t, err)
	names, err := v.Branches(ctx)
	assert.Error(t, err, "a missing name must never read as a deleted branch")
	assert.True(t, names.IsEmpty())
}
