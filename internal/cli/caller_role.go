package cli

import (
	"context"
	"os"
	"time"

	"google.golang.org/api/option"
	storage "google.golang.org/api/storage/v1"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// callerRoleAnswer is who the caller is, for shaping output only: nothing is
// granted or refused on it.
type callerRoleAnswer struct {
	Member string
	// Role is userLsMeRoleWord's word, "" when unknown.
	Role string
	// Converges is false only for a caller known to be unable to.
	Converges bool
	// Why is why an update acts on the session and not on gcloud's login.
	Why string
}

// runsAQueue is whether the caller's role is known to be one that queues work,
// which only their own daemon starts.
func (a callerRoleAnswer) runsAQueue() bool {
	return accesslib.Role(a.Role).AtLeast(accesslib.RoleOperator)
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
	// No quota project: a launcher may use services only on the Firebase
	// project, and naming the installation's would turn the probe into a 403.
	opts, err := gcp.RetryReads(ctx, lc.Endpoints.NoAuth, doctorAPIOptsQuota(lc, "", false)...)
	if err != nil {
		return unknown
	}
	svc, err := storage.NewService(ctx, append(opts, option.WithEndpoint(lc.Endpoints.Storage))...)
	if err != nil {
		return unknown
	}
	r, err := svc.Buckets.TestIamPermissions(infra.StateBucketName("", lc), []string{"storage.objects.create"}).Context(ctx).Do()
	if err != nil {
		return unknown
	}
	a.Converges = len(r.Permissions) > 0
	return a
}
