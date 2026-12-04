package apt

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/wow-look-at-my/buildhost/internal/db"
)

// The deb unit bakes in the service args, so a change of args must refill the cached digest.
func TestDebDigestFingerprint_ServiceArgs(t *testing.T) {
	t.Serial()
	a := &db.Artifact{Kind: db.KindBinary}
	base := &db.Project{Name: "svc", CreateService: true}
	withArgs := &db.Project{Name: "svc", CreateService: true, ServiceArgs: db.ServiceArgs{"serve"}}
	otherArgs := &db.Project{Name: "svc", CreateService: true, ServiceArgs: db.ServiceArgs{"serve", "--x"}}

	assert.NotEqual(t, debDigestFingerprint(base, a), debDigestFingerprint(withArgs, a))
	assert.NotEqual(t, debDigestFingerprint(withArgs, a), debDigestFingerprint(otherArgs, a))
	assert.Equal(t, debDigestFingerprint(base, a), debDigestFingerprint(&db.Project{Name: "svc", CreateService: true, ServiceArgs: db.ServiceArgs{}}, a),
		"no args keeps the digest of a project from before the field")

	noService := &db.Project{Name: "svc", ServiceArgs: db.ServiceArgs{"serve"}}
	assert.Equal(t, debDigestFingerprint(&db.Project{Name: "svc"}, a), debDigestFingerprint(noService, a), "args without a unit change nothing in the deb")
}
