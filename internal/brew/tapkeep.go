// tapkeep.go reads a file back out of a lineage's tip commit.

package brew

import (
	"bytes"
	"encoding/hex"
	"os"
	"strings"
)

// tipFile returns the bytes of path in the tip commit of the lineage at dir.
// A refresh keeps a project's last formula with it when the project cannot
// render now.
func tipFile(dir, path string) ([]byte, bool) {
	tip := readTapTip(dir)
	if tip == "" {
		return nil, false
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, false
	}
	defer root.Close()
	kind, body, err := readLooseObject(root, tip)
	if err != nil || kind != "commit" {
		return nil, false
	}
	sha, _, err := parseCommitHeaders(body)
	if err != nil {
		return nil, false
	}
	parts := strings.Split(path, "/")
	for i, name := range parts {
		kind, body, err := readLooseObject(root, sha)
		if err != nil || kind != "tree" {
			return nil, false
		}
		next, isTree, ok := treeEntry(body, name)
		if !ok || isTree == (i == len(parts)-1) {
			return nil, false
		}
		sha = next
	}
	kind, body, err = readLooseObject(root, sha)
	if err != nil || kind != "blob" {
		return nil, false
	}
	return body, true
}

// treeEntry finds name in a tree object body.
func treeEntry(body []byte, name string) (sha string, isTree, ok bool) {
	rest := body
	for len(rest) > 0 {
		nul := bytes.IndexByte(rest, 0)
		if nul < 0 || len(rest) < nul+1+20 {
			return "", false, false
		}
		mode, entry, found := strings.Cut(string(rest[:nul]), " ")
		if !found {
			return "", false, false
		}
		if entry == name {
			return hex.EncodeToString(rest[nul+1 : nul+1+20]), mode == "40000", true
		}
		rest = rest[nul+1+20:]
	}
	return "", false, false
}
