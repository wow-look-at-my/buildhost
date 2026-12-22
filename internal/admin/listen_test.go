package admin

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// socketDir is a short directory, because a unix socket path has a small limit and a test's own directory is deep.
func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "adm")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestListenOnAUnixSocketGivesItToItsOwnerAlone(t *testing.T) {
	path := filepath.Join(socketDir(t), "admin.sock")
	listener, err := Listen("unix:" + path)
	require.NoError(t, err)
	defer listener.Close()

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&os.ModeSocket, "the path is a socket")
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "only the owner opens the admin socket")

	entries, err := os.ReadDir(filepath.Dir(path))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "the directory the socket was bound in is gone")
}

func TestListenOnAUnixSocketServesTheAdminAPI(t *testing.T) {
	path := filepath.Join(socketDir(t), "admin.sock")
	listener, err := Listen("unix:" + path)
	require.NoError(t, err)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "admin") })}
	go server.Serve(listener)
	defer server.Close()

	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
	}}
	resp, err := client.Get("http://admin/")
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, "admin", string(body))
}

func TestListenTakesTheSocketAnEarlierServerLeft(t *testing.T) {
	path := filepath.Join(socketDir(t), "admin.sock")
	first, err := Listen("unix:" + path)
	require.NoError(t, err)
	first.Close()
	_, err = os.Lstat(path)
	require.NoError(t, err, "a closed listener leaves its socket file")

	second, err := Listen("unix:" + path)
	require.NoError(t, err)
	second.Close()
}

func TestListenRefusesAPathThatIsNoSocket(t *testing.T) {
	path := filepath.Join(socketDir(t), "notes.txt")
	require.NoError(t, os.WriteFile(path, []byte("keep"), 0o600))

	_, err := Listen("unix:" + path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a socket")
	kept, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "keep", string(kept), "a file that is no socket stays")
}

func TestListenRefusesAUnixAddressWithNoPath(t *testing.T) {
	_, err := Listen("unix:")
	require.Error(t, err)
}

func TestListenOnAnyOtherAddressIsTCP(t *testing.T) {
	listener, err := Listen("127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	assert.Equal(t, "tcp", listener.Addr().Network())
}
