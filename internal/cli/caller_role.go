package cli

import (
	"cmp"
	"context"
	"os"
	"time"

	storage "google.golang.org/api/storage/v1"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/localcfg"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
)

// callerRoleAnswer is who the caller is, for shaping output only: nothing is
// granted or refused on it.
type callerRoleAnswer struct {
	Member string
	// Role is userLsMeRoleWord's word, "" when unknown.
	Role string
	// Converges is false only for a caller known to be unable to.
	Converges bool
}

var callerRoleTimeout = 10 * time.Second

// callerRole never fails: whatever cannot be read is unknown, and unknown
// converges (D5303). The stored role alone is not enough, since a project owner
// with no grant reads "none" (F5300); so a non-admin is one who also cannot
// write the Terraform state bucket.
func callerRole(ctx context.Context, lc *localcfg.Config) callerRoleAnswer {
	unknown := callerRoleAnswer{Converges: true}
	// A test configuration with no storage endpoint must never probe a real bucket.
	if lc == nil || lc.Budget == nil || lc.Budget.RTDBURL == "" || (lc.Endpoints.NoAuth && lc.Endpoints.Storage == "") {
		return unknown
	}
	if refuseHTTP2Debug(os.Getenv) != nil {
		return unknown
	}
	ctx, cancel := context.WithTimeout(ctx, callerRoleTimeout)
	defer cancel()
	// Not budgetDBFor: its managed fence guards writes, and would leave every
	// caller of an unmanaged installation unknown.
	db, err := newBudgetClient(ctx, lc.Budget.RTDBURL, lc.Endpoints.NoAuth)
	if err != nil {
		return unknown
	}
	judged, err := accessJudge(ctx, lc, db, false, "your own role is not read")
	if err != nil || judged == nil {
		return unknown
	}
	role, _ := accesslib.Self(judged.in, judged.caller)
	a := callerRoleAnswer{Member: judged.caller, Role: userLsMeRoleWord(role), Converges: true}
	if role == accesslib.RoleAdmin {
		return a
	}
	svc, err := storage.NewService(ctx, doctorAPIOpts(lc, lc.Endpoints.Storage)...)
	if err != nil {
		return unknown
	}
	bucket := cmp.Or(lc.Terraform.StateBucket, managedmode.InstallationsStateBucket(lc.GCPProject))
	r, err := svc.Buckets.TestIamPermissions(bucket, []string{"storage.objects.create"}).Context(ctx).Do()
	if err != nil {
		return unknown
	}
	a.Converges = len(r.Permissions) > 0
	return a
}
