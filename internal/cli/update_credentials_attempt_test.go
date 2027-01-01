package cli

//fugaro:labels update

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// credentialsAttemptRig is an installation the previous release's update left: the
// tfvars and the state name this release's image, and nothing records an attempt.
func credentialsAttemptRig(t *testing.T) *imagesRig {
	t.Helper()
	r := orchestratorRig(t)
	liveServices(t, r, false)
	r.installationState(t)
	r.run.SetServiceImages(infra.CredentialsServiceName, r.credentialsRef())
	credentialsAttemptUpdate(t)
	credentialsRunningAt(t, r, "")
	return r
}

// credentialsRunningAt is a state whose credentials service has this release's image,
// at attempt, "" for none.
func credentialsRunningAt(t *testing.T, r *imagesRig, attempt string) {
	t.Helper()
	credentialsStateAt(t, r, r.credentialsRef(), attempt)
}

func credentialsStateAt(t *testing.T, r *imagesRig, image, attempt string) {
	t.Helper()
	labels := map[string]any{"fugaro": "managed", "fugaro_role": "credentials"}
	if attempt != "" {
		labels["fugaro_attempt"] = attempt
	}
	b, err := json.Marshal(map[string]any{"format_version": "1.0", "values": map[string]any{"root_module": map[string]any{
		"child_modules": []any{map[string]any{"address": "module.installation", "resources": []any{map[string]any{"address": credentialsServiceAddr,
			"values": map[string]any{"template": []any{map[string]any{"labels": labels,
				"containers": []any{map[string]any{"image": image}}}}}}}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	r.script["show -json@installation"] = map[string]any{"stdout": string(b)}
	r.save(t)
}

func credentialsAttemptUpdate(t *testing.T) string {
	t.Helper()
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("update: %v\n%s", err, out+errOut)
	}
	return out + errOut
}

// A credentials service whose new revision never started is tried once more by each
// update, until it serves; from then on no update moves it, whatever this machine's
// tfvars say.
func TestUpdateTriesTheCredentialsRevisionAgain(t *testing.T) {
	r := credentialsAttemptRig(t)
	attempt := func() any { return credentialsServiceEntry(t, r)["attempt"] }
	const behind = "the credentials service still runs its earlier image, the new one did not start"

	r.run.SetServiceImages(infra.CredentialsServiceName, r.credentialsRef())
	if out := credentialsAttemptUpdate(t); attempt() != nil || strings.Contains(out, behind) {
		t.Fatalf("a service that serves was moved to attempt %v:\n%s", attempt(), out)
	}

	r.run.SetServiceImages(infra.CredentialsServiceName, oldCredentialsRef(convergePrev))
	for label, want := range []float64{1, 2} {
		applies := r.captureApplies(t)
		out := credentialsAttemptUpdate(t)
		tried := false
		for _, doc := range capturedApplies(t, applies, "installation") {
			svc, _ := doc["credentials_service"].(map[string]any)
			tried = tried || svc["attempt"] == want
		}
		if !tried || !strings.Contains(out, behind) {
			t.Fatalf("try %d: an apply at attempt %v: %v\n%s", label+1, want, tried, out)
		}
		credentialsRunningAt(t, r, map[float64]string{1: "1", 2: "2"}[want])
	}

	r.run.SetServiceImages(infra.CredentialsServiceName, r.credentialsRef())
	setCredentialsMember(t, r, "attempt", nil) // another machine's tfvars
	for range 2 {
		if out := credentialsAttemptUpdate(t); attempt() != float64(2) || strings.Contains(out, behind) {
			t.Errorf("a service that serves was moved to attempt %v:\n%s", attempt(), out)
		}
	}
}

const credentialsNotReady = "Error waiting to update Service: Error code 9, message: Revision 'x' is not ready"

// A revision that can never start costs each update one try and one warning: the
// stages after it run, and the installation stage before it applies nothing.
func TestUpdateGoesOnPastACredentialsRevisionThatNeverStarts(t *testing.T) {
	for name, recorded := range map[string]bool{"the state records the failed try": true, "the state does not": false} {
		t.Run(name, func(t *testing.T) {
			r := credentialsAttemptRig(t)
			r.run.SetServiceImages(infra.CredentialsServiceName, oldCredentialsRef(convergePrev))
			r.script["apply@installation"] = map[string]any{"exit": 1, "stderr": "Error: " + credentialsNotReady}
			r.save(t)
			seen := 0
			for i, attempt := range []float64{1, 2, 3} {
				want := attempt
				if !recorded {
					want = 1
				}
				before := len(rootSubs(t, r.initRig, "installation", "apply"))
				applies := r.captureApplies(t)
				out := credentialsAttemptUpdate(t)
				if got := len(rootSubs(t, r.initRig, "installation", "apply")) - before; got != 1 {
					t.Errorf("update %d applied the installation root %d times, want the one try", i+1, got)
				}
				docs := capturedApplies(t, applies, "installation")
				if len(docs) <= seen {
					t.Fatalf("update %d tried nothing:\n%s", i+1, out)
				}
				seen = len(docs)
				tried := false
				for _, doc := range docs {
					svc, _ := doc["credentials_service"].(map[string]any)
					tried = tried || svc["attempt"] == want
				}
				if !tried {
					t.Errorf("update %d made no try at attempt %v", i+1, want)
				}
				if !strings.Contains(out, "the credentials service still runs its earlier image: "+credentialsNotReady) {
					t.Errorf("update %d does not say why:\n%s", i+1, out)
				}
				if strings.Contains(out, "credentials service updated") || !strings.Contains(out, "\n= credentials-copy") {
					t.Errorf("update %d says the service was updated, or ran no later stage:\n%s", i+1, out)
				}
				if recorded {
					credentialsRunningAt(t, r, strconv.Itoa(i+1))
				}
			}
		})
	}
}

// credentialsUpgradeRig is the same installation one release behind: its tfvars, its
// state and Cloud Run all have the earlier image.
func credentialsUpgradeRig(t *testing.T) *imagesRig {
	t.Helper()
	r := credentialsAttemptRig(t)
	old := oldCredentialsRef(convergePrev)
	r.run.SetServiceImages(infra.CredentialsServiceName, old)
	credentialsStateAt(t, r, old, "")
	setCredentialsMember(t, r, "image", old)
	return r
}

// The update that moves the image stops on its failure, as any failed apply does.
func TestUpdateStopsWhereTheCredentialsImageItMovesDoesNotStart(t *testing.T) {
	r := credentialsUpgradeRig(t)
	r.script["apply@installation"] = []any{map[string]any{"exit": 0}, map[string]any{"exit": 1, "stderr": "Error: " + credentialsNotReady}}
	r.save(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err == nil || !strings.Contains(ErrorText(err), credentialsNotReady) {
		t.Fatalf("err %v, want the failed move:\n%s%s", err, out, errOut)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != r.credentialsRef() {
		t.Errorf("the apply that failed was not the move: the tfvars name %v", got)
	}
}

// A move left for a later update never tried the new image, so nothing says it failed.
func TestSetupSaysNoFailedStartOfACredentialsMoveItDeferred(t *testing.T) {
	const job = "fugaro-p-acme-standard-github-0123456789ab"
	r := credentialsUpgradeRig(t)
	r.setPlanAt(t, "installation", planChange{"address": `module.project["` + testutil.ProjectJobNamed("standard", "github", "") + `"].google_cloud_run_v2_job.this`,
		"type": "google_cloud_run_v2_job",
		"change": map[string]any{"actions": []string{"delete"},
			"before": map[string]any{"name": job}, "after": map[string]any{}}})
	r.save(t)
	r.run.Project, r.run.Region = initProject, "us-east5"
	r.run.SetJob(job, nil, "")
	r.run.Start(job)
	fakeTerminal(t)
	before := len(rootSubs(t, r.initRig, "installation", "apply"))
	out, errOut, err := executeStdin(t, askYes, "setup") // a managed update's gate refuses this plan instead
	if out += errOut; err != nil {
		t.Fatalf("setup: %v\n%s", err, out)
	}
	if got := len(rootSubs(t, r.initRig, "installation", "apply")) - before; got != 0 {
		t.Fatalf("applied %d times, want the root deferred:\n%s", got, out)
	}
	if !strings.Contains(out, "nothing was applied: a run is executing on") || strings.Contains(out, "still runs its earlier image") {
		t.Errorf("the update does not say only that it deferred:\n%s", out)
	}
}

// What Cloud Run does not say for certain moves no revision and fails no update.
func TestUpdateTriesNoCredentialsRevisionOnADoubt(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(*imagesRig)
		says string
	}{
		"split traffic": {func(r *imagesRig) {
			r.run.SetServiceImages(infra.CredentialsServiceName, oldCredentialsRef(convergePrev), r.credentialsRef())
		}, "its traffic is split between images"},
		"a failed read": {func(r *imagesRig) {
			r.run.FailServiceOf = map[string]int{infra.CredentialsServiceName: http.StatusForbidden}
		}, "the read of the service"},
	} {
		t.Run(name, func(t *testing.T) {
			r := credentialsAttemptRig(t)
			tc.set(r)
			out := credentialsAttemptUpdate(t)
			if got := credentialsServiceEntry(t, r)["attempt"]; got != nil {
				t.Errorf("attempt %v, want none", got)
			}
			if !strings.Contains(out, "the credentials service's running image was not checked: "+tc.says) {
				t.Errorf("the update does not say why:\n%s", out)
			}
		})
	}
}
