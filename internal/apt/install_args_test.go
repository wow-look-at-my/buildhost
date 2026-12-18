package apt

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/wow-look-at-my/buildhost/internal/db"
)

// The deb's maintainer scripts bake in install_args and remove_args, so a change of either must refill the cached digest.
func TestDebDigestFingerprint_InstallRemoveArgs(t *testing.T) {
	t.Serial()
	bin := &db.Artifact{Kind: db.KindBinary}
	base := &db.Project{Name: "app"}
	install := &db.Project{Name: "app", InstallArgs: db.ArgList{"server", "shield", "--system"}}
	otherInstall := &db.Project{Name: "app", InstallArgs: db.ArgList{"server", "shield"}}
	remove := &db.Project{Name: "app", RemoveArgs: db.ArgList{"server", "shield", "--system"}}

	assert.NotEqual(t, debDigestFingerprint(base, bin), debDigestFingerprint(install, bin))
	assert.NotEqual(t, debDigestFingerprint(install, bin), debDigestFingerprint(otherInstall, bin))
	assert.NotEqual(t, debDigestFingerprint(base, bin), debDigestFingerprint(remove, bin))
	assert.NotEqual(t, debDigestFingerprint(install, bin), debDigestFingerprint(remove, bin), "the same list as install and as remove makes different debs")
	assert.Equal(t, debDigestFingerprint(base, bin), debDigestFingerprint(&db.Project{Name: "app", InstallArgs: db.ArgList{}, RemoveArgs: db.ArgList{}}, bin),
		"no args keeps the digest of a project from before the fields")

	archive := &db.Artifact{Kind: db.KindArchive}
	assert.Equal(t, debDigestFingerprint(base, archive), debDigestFingerprint(install, archive), "a non-binary deb runs no hook")
}
