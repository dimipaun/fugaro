package cli

//fugaro:labels update

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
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
	labels := map[string]any{"fugaro": "managed", "fugaro_role": "credentials"}
	if attempt != "" {
		labels["fugaro_attempt"] = attempt
	}
	b, err := json.Marshal(map[string]any{"format_version": "1.0", "values": map[string]any{"root_module": map[string]any{
		"child_modules": []any{map[string]any{"address": "module.installation", "resources": []any{map[string]any{"address": credentialsServiceAddr,
			"values": map[string]any{"template": []any{map[string]any{"labels": labels,
				"containers": []any{map[string]any{"image": r.credentialsRef()}}}}}}}}}}}})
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
