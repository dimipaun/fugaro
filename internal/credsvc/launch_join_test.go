package credsvc

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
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

// A workflow the policy pins to its own entry (workflow_images, IM7) is
// launched on exactly that entry's job, the one the CLI's resolveProfileJob
// picks; the request's entry is only held against it.
func TestLaunchWorkflowPinnedEntry(t *testing.T) {
	doc := rs1PolicyNode(rs1Mapping+`, "workflow_images": {"`+testRepo+`/web": "`+testProfileOther+`"}`, true)
	r := newLaunchRig(t, func(s *svc, _ *Config) { s.policy.shared = decodeTestPolicy(t, doc) })
	r.served(t)
	for _, tc := range []struct {
		name, workflow, entry string
		refused               bool
	}{
		{"the pinned entry", "web", testProfileOther, false},
		{"the repository's entry for a pinned workflow", "web", testProfileEntry, true},
		{"the default entry for a pinned workflow", "web", testProfileDefault, true},
		{"the pinned entry for an unpinned workflow", "api", testProfileOther, true},
		{"the repository's entry for an unpinned workflow", "api", testProfileEntry, false},
		{"the pinned entry for no workflow", "", testProfileOther, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r.run = "20300101-000000-" + fmt.Sprintf("%04x", len(tc.name))
			r.putTask(`{"run_id":"` + r.run + `","repo":"` + testRepoPath + `","title":"A task","workflow":"` + tc.workflow + `"}`)
			ask := r.ask()
			ask.Run, ask.Profile, ask.Entry = r.run, "standard", tc.entry
			before := len(r.be.launches())
			if tc.refused {
				r.answered(t, r.launcherToken(), ask, StatusRequestRefused, identitywire.LaunchBadAsk)
				if len(r.be.launches()) != before {
					t.Error("a refused launch started a job")
				}
				return
			}
			r.launched(t, r.launcherToken(), ask)
			got := r.be.launches()
			if want := gcp.ProfileJobName("standard", tc.entry); len(got) != before+1 || got[before].Job != want {
				t.Errorf("the launch started %v, want one more execution on %s", got, want)
			}
		})
	}
}

// The service reads the workflow's pin the way JobEntryFor does: an empty pin
// falls through to the repository's entry, and a name no key can spell admits nothing.
func TestRepoEntriesForWorkflow(t *testing.T) {
	p := decodeTestPolicy(t, rs1PolicyNode(rs1Mapping, true))
	for _, tc := range []struct {
		name, workflow string
		pins           map[string]string
		want           []string
	}{
		{"no pin", "web", nil, []string{testProfileEntry}},
		{"pinned", "web", map[string]string{testRepo + "/web": testProfileOther}, []string{testProfileOther}},
		{"another workflow pinned", "api", map[string]string{testRepo + "/web": testProfileOther}, []string{testProfileEntry}},
		{"another repository pinned", "web", map[string]string{testOtherRepo + "/web": testProfileOther}, []string{testProfileEntry}},
		{"an empty pin", "web", map[string]string{testRepo + "/web": ""}, []string{testProfileEntry}},
		{"a workflow with a slash", "web/x", map[string]string{testRepo + "/web": testProfileOther}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := *p
			q.WorkflowImages = tc.pins
			if got := repoEntriesFor(&q, testRepo, tc.workflow); !slices.Equal(got, tc.want) {
				t.Errorf("repoEntriesFor = %v, want %v", got, tc.want)
			}
		})
	}
}
