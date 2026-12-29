package cli

//fugaro:labels update

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox"
)

func TestDecideMobileChoice(t *testing.T) {
	yes, no := new(bool), new(bool)
	*yes = true
	for name, tc := range map[string]struct {
		local, agreed, shared, want *bool
		publish                     bool
	}{
		"nobody chose":                              {},
		"a release behind recorded on":              {local: yes, want: yes, publish: true},
		"a release behind recorded off":             {local: no, want: no, publish: true},
		"a machine that records nothing":            {shared: no, want: no},
		"a copy of what another machine turned off": {local: yes, agreed: yes, shared: no, want: no},
		"a copy of what another machine turned on":  {local: no, agreed: no, shared: yes, want: yes},
		"turned off here":                           {local: no, agreed: yes, shared: yes, want: no, publish: true},
		"turned on here":                            {local: yes, agreed: no, shared: no, want: yes, publish: true},
		"turned off here and there":                 {local: no, agreed: yes, shared: no, want: no},
		"never agreed, and the project says off":    {local: yes, shared: no, want: no},
		"on because the state held it":              {local: yes, agreed: yes, want: yes},
	} {
		got, publish := decideMobileChoice(tc.local, tc.agreed, tc.shared)
		if !reflect.DeepEqual(got, tc.want) || publish != tc.publish {
			t.Errorf("%s: got %v, publish %v", name, got, publish)
		}
	}
}

// mobileRunning is a state holding the whole service, running image.
func mobileRunning(t *testing.T, r *imagesRig, image string, parts ...string) {
	t.Helper()
	container := map[string]any{"image": image, "env": []any{
		map[string]any{"name": "FUGARO_FIREBASE_PROJECT", "value": fpID}, map[string]any{"name": "FUGARO_RTDB_URL", "value": r.db.URL},
		map[string]any{"name": "FUGARO_CREDENTIALS_SERVICE_URL", "value": credentialsServiceURL}, map[string]any{"name": "FUGARO_JOB_ACCOUNTS", "value": "[]"}}}
	var res []any
	for _, a := range parts {
		row := map[string]any{"address": "module.installation." + a + "[0]"}
		if a == "google_cloud_run_v2_service.mobile" {
			row["values"] = map[string]any{"template": []any{map[string]any{"containers": []any{container}}}}
		}
		res = append(res, row)
	}
	b, err := json.Marshal(map[string]any{"format_version": "1.0", "values": map[string]any{"root_module": map[string]any{
		"child_modules": []any{map[string]any{"address": "module.installation", "resources": res}}}}})
	if err != nil {
		t.Fatal(err)
	}
	r.script["show -json@installation"] = map[string]any{"stdout": string(b)}
	r.save(t)
}

// An off on one machine holds on another that still records on, and an on turned
// back later holds there too. The database is the project's; each update here is
// the second machine's.
func TestUpdateMobileOffHoldsOnEveryMachine(t *testing.T) {
	r := mobileRig(t)
	mobileUpdate(t)
	mobileRunning(t, r, r.credentialsRef(), mobileWhole...)
	r.db.Set(mobileWantedPath, false)
	applies := r.captureApplies(t)

	out := mobileUpdate(t)

	if got := r.tfvars(t)[infra.MobileServiceKey]; got != false {
		t.Errorf("this machine still records %v:\n%s", got, out)
	}
	ran := capturedApplies(t, applies, "installation")
	if len(ran) == 0 {
		t.Fatalf("no apply removes the service:\n%s", out)
	}
	for _, doc := range ran {
		held, _ := doc["mobile_service_held"].([]any)
		if doc[infra.MobileServiceKey] != false || slices.Contains(held, any("service")) || slices.Contains(held, any("public")) || slices.Contains(held, any("database")) || !slices.Contains(held, any("account")) {
			t.Errorf("an apply ran with switch %v and held %v", doc[infra.MobileServiceKey], held)
		}
	}
	if got := r.db.Value(mobileWantedPath); got != false {
		t.Errorf("this machine's older copy moved the project's record to %v", got)
	}

	r.db.Set(mobileWantedPath, true)
	mobileRunning(t, r, r.credentialsRef(), "google_service_account.mobile")
	if out := mobileUpdate(t); r.tfvars(t)[infra.MobileServiceKey] != true || !strings.Contains(out, "deployed the mobile service") {
		t.Errorf("the project turned it back on and this machine did not follow:\n%s", out)
	}
}

// An owner's edit after the machine agreed with the project is the project's new
// choice.
func TestUpdateMobileEditIsShared(t *testing.T) {
	r := mobileRig(t)
	mobileUpdate(t)
	if got := r.db.Value(mobileWantedPath); got != true {
		t.Fatalf("the project's record is %v, want true", got)
	}
	mobileRunning(t, r, r.credentialsRef(), mobileWhole...)
	recordMobileService(t, r, false)
	out := mobileUpdate(t)
	if got := r.db.Value(mobileWantedPath); got != false {
		t.Errorf("the project's record is %v after the owner turned the service off:\n%s", got, out)
	}
	if strings.Contains(out, "deployed the mobile service") {
		t.Errorf("the update deployed a service that is off:\n%s", out)
	}
}

// A machine that never agreed with the project, the previous release's, gives way
// to the record and says so; its owner's next edit is then heard.
func TestUpdateMobileOlderChoiceGivesWay(t *testing.T) {
	r := mobileRig(t)
	r.db.Set(mobileWantedPath, false)
	out := mobileUpdate(t)
	if r.tfvars(t)[infra.MobileServiceKey] != false || !strings.Contains(out, "this machine's enable_mobile_service: true was replaced") {
		t.Errorf("the older choice was not replaced aloud:\n%s", out)
	}
	recordMobileService(t, r, true)
	mobileUpdate(t)
	if got := r.db.Value(mobileWantedPath); got != true {
		t.Errorf("the project's record is %v after the owner's edit, want true", got)
	}
}

// A true an update wrote because the state held the service is nobody's word:
// the machine whose owner turns it off is not outvoted by it.
func TestUpdateMobileInferredOnIsNotShared(t *testing.T) {
	r := mobileRig(t)
	mobileRunning(t, r, r.credentialsRef(), mobileWhole...)
	if err := os.Remove(filepath.Join(r.root(), infra.VarsFile)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if out := mobileUpdate(t); r.tfvars(t)[infra.MobileServiceKey] != true {
			t.Fatalf("the update did not keep the live service:\n%s", out)
		}
	}
	if got := r.db.Value(mobileWantedPath); got != nil {
		t.Errorf("the project's record is %v, and nobody chose", got)
	}
}

// A record nobody can read flips nothing, whichever way this machine leans.
func TestUpdateMobileUnreadableRecordFlipsNothing(t *testing.T) {
	for _, local := range []bool{true, false} {
		for name, parts := range map[string][]string{"deployed": mobileWhole, "not deployed": nil} {
			t.Run(name, func(t *testing.T) {
				r := mobileRig(t)
				recordMobileService(t, r, local)
				mobileRunning(t, r, r.credentialsRef(), parts...)
				r.db.Set(mobileWantedPath, "maybe")
				applies := r.captureApplies(t)
				out := mobileUpdate(t)
				if !strings.Contains(out, "the project's record of it could not be read") {
					t.Errorf("the run does not say why:\n%s", out)
				}
				for _, doc := range capturedApplies(t, applies, "installation") {
					held, given := doc["mobile_service_held"].([]any)
					whole := doc[infra.MobileServiceKey] == true && !given
					if on := whole || slices.Contains(held, any("service")); on != (parts != nil) {
						t.Errorf("recorded %v: an apply ran with held %v", local, held)
					}
				}
				if got := r.tfvars(t)[infra.MobileServiceKey]; got != local {
					t.Errorf("the switch moved from %v to %v", local, got)
				}
			})
		}
	}
}

// This machine's document is a release behind the service another machine moved:
// no apply takes it back, though the service's own step then fails.
func TestUpdateMobileNeverRollsTheServiceBack(t *testing.T) {
	r := mobileRig(t)
	mobileUpdate(t)
	mobileRunning(t, r, r.credentialsRef(), mobileWhole...)
	editTfvars(t, r, func(doc map[string]any) {
		doc["mobile_service_config"].(map[string]any)["image"] = oldCredentialsRef(convergePrev)
	})
	setCredentialsMember(t, r, "image", oldCredentialsRef(convergePrev))
	r.db.Deny(mobileDeploymentPath)
	r.db.Set(mobileDeploymentPath, map[string]any{"endpoint": "https://old.example.com"})
	applies := r.captureApplies(t)
	out := mobileUpdate(t)
	if !strings.Contains(out, "its deployment node was not published") {
		t.Fatalf("the mobile step did not fail:\n%s", out)
	}
	ran := capturedApplies(t, applies, "installation")
	if len(ran) == 0 {
		t.Fatalf("no shared apply:\n%s", out)
	}
	for _, doc := range ran {
		if got := doc["mobile_service_config"].(map[string]any)["image"]; got != r.credentialsRef() {
			t.Errorf("an apply ran the service at %v, want the image it already runs", got)
		}
	}
}

// A fugaro a release behind the service leaves it there in its own step too.
func TestUpdateMobileLeavesALaterReleasesService(t *testing.T) {
	const later = "99.0.0"
	r := mobileRig(t)
	mobileRunning(t, r, oldCredentialsRef(later), mobileWhole...)
	applies := r.captureApplies(t)
	out := mobileUpdate(t)
	if !strings.Contains(out, "the mobile service runs a later release than this fugaro") {
		t.Errorf("the run does not say so:\n%s", out)
	}
	for _, doc := range capturedApplies(t, applies, "installation") {
		if got := doc["mobile_service_config"].(map[string]any)["image"]; got != oldCredentialsRef(later) {
			t.Errorf("an apply ran the service at %v", got)
		}
	}
}

// Off takes the account's signJwt back, once.
func TestUpdateMobileOffRevokesTheSigner(t *testing.T) {
	for name, tc := range map[string]struct {
		managed []string
		want    bool
	}{
		"granted": {append(runIndexAddresses(), mobileSignerAddress, mobileGrantAddress), true},
		"revoked": {append(runIndexAddresses(), mobileSignerAddress), false},
	} {
		t.Run(name, func(t *testing.T) {
			r := mobileRig(t)
			recordMobileService(t, r, false)
			mobileRunning(t, r, r.credentialsRef(), "google_service_account.mobile")
			r.firebaseState(t)
			mayCreate(t, r.fbRig)
			r.fbPlan(t, nil, nil, tc.managed)
			r.script["plan@firebase"] = map[string]any{"exit": 2, "stdout": planJSON(t, planChange{
				"address": mobileGrantAddress, "type": "google_service_account_iam_member",
				"change": map[string]any{"actions": []string{"delete"}, "before": map[string]any{}, "after": nil}})}
			r.save(t)
			out, errOut, err := executeStdin(t, "", "update")
			if err != nil {
				t.Fatalf("%v\n%s%s", err, out, errOut)
			}
			if got := slices.Contains(r.applies(t), "firebase"); got != tc.want {
				t.Fatalf("the Firebase root was applied = %v, want %v\n%s%s", got, tc.want, out, errOut)
			}
			if !tc.want {
				return
			}
			vars := r.fbVars(t)
			if vars["mobile_account"] != nil || vars["mobile_signer_held"] != true {
				t.Errorf("mobile_account = %v, mobile_signer_held = %v: want the grant gone and the signer kept", vars["mobile_account"], vars["mobile_signer_held"])
			}
		})
	}
}

// A retired orchestrator left the key ring and the key in the cloud and out of
// the state, so the service's apply adopts them.
func TestUpdateMobileAdoptsAKeyTheStateForgot(t *testing.T) {
	r := mobileRig(t)
	ring := mailbox.ConsumerKeyRingPath(initProject, "us-east5")
	key := mailbox.ConsumerCryptoKeyPath(initProject, "us-east5")
	old := mailboxKeyInCloud
	mailboxKeyInCloud = func(context.Context, *localcfg.Config) (string, string, error) { return ring, key, nil }
	t.Cleanup(func() { mailboxKeyInCloud = old })
	imports := filepath.Join(r.root(), infra.ImportsFile)
	copied := filepath.Join(t.TempDir(), "imports")
	tfBin := filepath.Join(r.dir, "bin", "terraform")
	b, err := os.ReadFile(tfBin)
	if err != nil {
		t.Fatal(err)
	}
	first, rest, _ := strings.Cut(string(b), "\n")
	if err := os.WriteFile(tfBin, []byte(first+"\nif [ \"$1\" = apply ]; then cat "+imports+" >> "+copied+"; fi\n"+rest), 0o755); err != nil {
		t.Fatal(err)
	}
	out := mobileUpdate(t)
	got, err := os.ReadFile(copied)
	if err != nil {
		t.Fatalf("no apply: %v\n%s", err, out)
	}
	for _, id := range []string{ring, key} {
		if n := strings.Count(string(got), `"`+id+`"`); n != 1 {
			t.Errorf("%s was imported by %d applies, want the service's own alone:\n%s", id, n, got)
		}
	}
}

func editTfvars(t *testing.T, r *imagesRig, edit func(map[string]any)) {
	t.Helper()
	doc := r.tfvars(t)
	edit(doc)
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.root(), infra.VarsFile), b, 0o600); err != nil {
		t.Fatal(err)
	}
}
