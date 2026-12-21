package credsvc

import (
	"context"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/token"
	"github.com/dimipaun/fugaro/internal/identitywire"
)

// A follow-up whose run id sorts before the run of the branch it continues
// would carry an identity naming a branch created after the run: the route
// refuses it as the CLI's own check did on the ticket path (budgetBranch).
func TestLaunchRefusesAStaleFollowUpBranch(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	later := "fugaro/99991231-235959-ffff"
	r.putTask(`{"run_id":"` + r.run + `","repo":"` + testRepoPath + `","title":"A task","branch":"` + later + `","pr":7,"previous_run":"99991231-235959-ffff"}`)
	r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchBadAsk)
	if len(r.be.launches()) != 0 {
		t.Error("a stale follow-up started a job")
	}
	if _, found := r.mark(t); found {
		t.Error("a stale follow-up left its mark")
	}
	earlier := "fugaro/20000101-000000-0000"
	r.putTask(`{"run_id":"` + r.run + `","repo":"` + testRepoPath + `","title":"A task","branch":"` + earlier + `","pr":7,"previous_run":"20000101-000000-0000"}`)
	r.launched(t, r.launcherToken(), r.ask())
	if got := r.recordOf(t).Claims.Branch; got != earlier {
		t.Errorf("the follow-up's identity names %q, want the branch it continues", got)
	}
}

// The identity a launch is issued lives the request's timeout_seconds plus the
// queue allowance and slack (token.ExpiryFX): the service adds no slack of its
// own, and the CLI's ticket path asked for the job's timeout, which is
// backend.TaskTimeoutSlack longer.
func TestLaunchIdentityWindowIsTheTimeoutSeconds(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	ask := r.ask()
	ask.TimeoutSeconds = int((90 * time.Minute) / time.Second)
	r.launched(t, r.launcherToken(), ask)
	want := token.ExpiryFX(r.now, 90*time.Minute)
	if got := r.recordOf(t).Claims.FX; !got.Equal(want) {
		t.Errorf("the identity expires at %v, want %v (launch + timeout_seconds + queue allowance + slack)", got, want)
	}
	if got := r.be.launches()[0].Timeout; got != 90*time.Minute {
		t.Errorf("the start's timeout is %v, want timeout_seconds: the platform adds the slack", got)
	}
}

// A registered job is a launch the service can never start: the mark this POST
// created is deleted, not left `starting` until the lease runs out.
func TestLaunchRegisteredJobClearsItsMark(t *testing.T) {
	r := newLaunchRig(t)
	r.served(t)
	rec := ticketRecord(testLauncherAccount)
	rec.Claims.Slug, rec.Claims.Run = budget.Key(r.slug), budget.Key(r.run)
	rec.JobID = "an-id"
	if err := r.store.Put(context.Background(), r.slug, r.run, rec); err != nil {
		t.Fatal(err)
	}
	r.answered(t, r.launcherToken(), r.ask(), StatusRequestRefused, identitywire.LaunchLaunched)
	if len(r.be.launches()) != 0 {
		t.Error("a registered job started an execution")
	}
	if m, found := r.mark(t); found {
		t.Errorf("the refused launch left its mark %+v", m)
	}
}
