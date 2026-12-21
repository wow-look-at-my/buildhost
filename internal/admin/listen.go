// listen.go opens the address the admin API serves on.

package admin

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// unixPrefix marks an admin address that is the path of a unix socket.
const unixPrefix = "unix:"

// Listen opens the admin address. "unix:PATH" is a unix socket only its owner
// can open: the admin API takes no token, so the file mode is its access
// control. Any other address is a TCP address.
func Listen(addr string) (net.Listener, error) {
	path, ok := strings.CutPrefix(addr, unixPrefix)
	if !ok {
		return net.Listen("tcp", addr)
	}
	if path == "" {
		return nil, errors.New("admin listen address names no socket path after unix:")
	}
	// A socket an earlier server left would refuse the bind. Any other file at the path is not this server's to remove.
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&fs.ModeSocket == 0 {
			return nil, fmt.Errorf("admin listen address %s is a file that is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove the old admin socket: %w", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	// The socket is bound in a directory only the owner enters, and moves to its path with its mode set.
	private, err := os.MkdirTemp(filepath.Dir(path), ".admin-")
	if err != nil {
		return nil, fmt.Errorf("make a directory for the admin socket: %w", err)
	}
	defer os.RemoveAll(private)
	bound := filepath.Join(private, "s")
	listener, err := net.Listen("unix", bound)
	if err != nil {
		return nil, err
	}
	// The listener removes the file it bound when it closes. The file is at another path by then.
	if unix, ok := listener.(*net.UnixListener); ok {
		unix.SetUnlinkOnClose(false)
	}
	if err := os.Chmod(bound, 0o600); err != nil {
		listener.Close()
		return nil, fmt.Errorf("restrict the admin socket: %w", err)
	}
	if err := os.Rename(bound, path); err != nil {
		listener.Close()
		return nil, fmt.Errorf("put the admin socket in place: %w", err)
	}
	return listener, nil
}
