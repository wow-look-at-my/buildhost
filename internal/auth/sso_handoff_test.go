// sso_handoff_test.go holds the end-to-end handoff test.

package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wow-look-at-my/buildhost/internal/db"
)

// Full flow through the real router (host dispatch included), ending with the
// handed-over cookie authorizing a private-project read on the site domain.
func TestSSOHandoff_EndToEnd_AuthorizesSiteDomainRead(t *testing.T) {
	t.Serial()
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/PazerOP/tesla-wheel-data":
			w.WriteHeader(http.StatusOK)
		case "/user":
			w.Write([]byte(`{"login":"alice"}`)) // the instant path's liveness probe
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer gh.Close()
	orig := githubAPIBase
	githubAPIBase = gh.URL
	defer func() { githubAPIBase = orig }()

	d := openTestDB(t)
	initTestMiddleware(t, d)
	mw.GitHub = NewGitHubAuth("cid", "secret")
	setTestSiteDomain(t, "pazer.site", "pazer.build")
	registerSSOHandoffRoutes(sharedSiteDomain) // Init-time registration, done by hand here

	routerHandler := mw.Authenticate(http.HandlerFunc(ServeHTTP))

	session := mintSession("alice", "gho_tok", time.Now().Add(time.Hour))
	next := "https://tesla-wheel-data.pazer.site/index.html"
	req := httptest.NewRequest("GET", signinStartPath+"?next="+url.QueryEscape(next), nil)
	req.Host = "pazer.build"
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: session})
	rec := httptest.NewRecorder()
	routerHandler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	u, err := url.Parse(rec.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, ssoPath, u.Path)

	req = httptest.NewRequest("GET", u.RequestURI(), nil)
	req.Host = "tesla-wheel-data.pazer.site"
	rec = httptest.NewRecorder()
	routerHandler.ServeHTTP(rec, req)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, next, rec.Header().Get("Location"))
	var siteCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookieName {
			siteCookie = c
		}
	}
	require.NotNil(t, siteCookie)
	require.Equal(t, "pazer.site", siteCookie.Domain)

	proj := &db.Project{Name: "tesla-wheel-data", IsPrivate: true, Versioning: "auto", GithubRepo: "PazerOP/tesla-wheel-data"}
	require.NoError(t, d.CreateProject(context.Background(), proj))
	parse := func(r *http.Request) RouteInfo {
		return testRouteInfo{project: "tesla-wheel-data", access: ReadAccess}
	}
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	gated := mw.Authenticate(requireProjectFunc(parse, inner))
	req = httptest.NewRequest("GET", "/index.html", nil)
	req.Host = "tesla-wheel-data.pazer.site"
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: siteCookie.Value})
	rec = httptest.NewRecorder()
	gated.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
}
