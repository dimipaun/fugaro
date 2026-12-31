package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/kms/apiv1"
	"cloud.google.com/go/kms/apiv1/kmspb"
	"google.golang.org/api/option"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox"
	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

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

// The switch holds on every machine: one whose tfvars still say on removes the
// service, and starts it again when the switch is back on.
func TestUpdateMobileOffHoldsOnEveryMachine(t *testing.T) {
	r := mobileRig(t)
	mobileUpdate(t)
	mobileRunning(t, r, r.credentialsRef(), mobileWhole...)
	r.db.Set(mobilesession.EnabledPath, false)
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
	if got := r.db.Value(mobilesession.EnabledPath); got != false {
		t.Errorf("this machine's older copy moved the project's record to %v", got)
	}

	if node, _ := r.db.Value(mobileDeploymentPath).(map[string]any); node["serving"] != false || node["challenge_key"] == nil {
		t.Errorf("the deployment node is %v, want it kept and not serving", node)
	}
	if !strings.Contains(out, "phone access is off, so this update deletes the public mobile service") {
		t.Errorf("the run does not say what it removes:\n%s", out)
	}

	r.db.Set(mobilesession.EnabledPath, true)
	mobileRunning(t, r, r.credentialsRef(), "google_service_account.mobile")
	if out := mobileUpdate(t); r.tfvars(t)[infra.MobileServiceKey] != true || !strings.Contains(out, "deployed the mobile service") {
		t.Errorf("the project turned it back on and this machine did not follow:\n%s", out)
	}
}

// The record moves while this update is in its shared apply: the service's own
// step goes by what it says then, and creates nothing on an off or on a record it
// cannot read.
func TestUpdateMobileRecordMovesDuringTheRun(t *testing.T) {
	for name, tc := range map[string]struct {
		record any
		says   string
		local  bool
	}{
		"off":        {false, "phone access was turned off, so the mobile service was not deployed", false},
		"unreadable": {"maybe", "its switch could not be read", true},
	} {
		t.Run(name, func(t *testing.T) {
			r := mobileRig(t)
			r.db.Set(mobilesession.EnabledPath, true)
			applies := r.captureApplies(t)
			duringFirstApply(t, r, func() { r.db.Set(mobilesession.EnabledPath, tc.record) })

			out := mobileUpdate(t)

			if got := r.db.Value(mobilesession.EnabledPath); got != tc.record {
				t.Fatalf("the record is %v, want %v left alone", got, tc.record)
			}
			if !strings.Contains(out, tc.says) {
				t.Errorf("the run does not say %q:\n%s", tc.says, out)
			}
			ran := capturedApplies(t, applies, "installation")
			if len(ran) == 0 {
				t.Fatalf("no shared apply:\n%s", out)
			}
			for _, doc := range ran {
				if _, held := doc["mobile_service_held"]; doc[infra.MobileServiceKey] == true && !held {
					t.Error("an apply created the service")
				}
			}
			if got := r.tfvars(t)[infra.MobileServiceKey]; got != tc.local {
				t.Errorf("this machine records %v, want %v", got, tc.local)
			}
			if r.db.Value(mobileDeploymentPath) != nil || r.db.Value(mailbox.ConsumerKeyNodePath) != nil {
				t.Error("a node was published for a service nobody deployed")
			}
		})
	}
}

// An off that arrives after the shared plan leaves the service up until the next
// update, and the node goes on saying so.
func TestUpdateMobileLateOffStaysPending(t *testing.T) {
	r := mobileRig(t)
	mobileUpdate(t)
	mobileRunning(t, r, r.credentialsRef(), mobileWhole...)
	setCredentialsMember(t, r, "image", oldCredentialsRef(convergePrev))
	duringFirstApply(t, r, func() { r.db.Set(mobilesession.EnabledPath, false) })

	out := mobileUpdate(t)

	if node, _ := r.db.Value(mobileDeploymentPath).(map[string]any); node["serving"] != true {
		t.Errorf("the node says serving %v for a service no apply removed:\n%s", node["serving"], out)
	}
}

// duringFirstApply runs do while the first terraform apply is under way, which
// waits for it.
func duringFirstApply(t *testing.T, r *imagesRig, do func()) {
	t.Helper()
	dir := t.TempDir()
	started, moved := filepath.Join(dir, "started"), filepath.Join(dir, "moved")
	path := filepath.Join(r.dir, "bin", "terraform")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	first, rest, _ := strings.Cut(string(b), "\n")
	wait := `if [ "$1" = apply ]; then touch "` + started + `"; while [ ! -e "` + moved + `" ]; do sleep 0.05; done; fi`
	if err := os.WriteFile(path, []byte(first+"\n"+wait+"\n"+rest), 0o755); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for t.Context().Err() == nil {
			if _, err := os.Stat(started); err == nil {
				do()
				if err := os.WriteFile(moved, nil, 0o600); err != nil {
					t.Error(err)
				}
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	t.Cleanup(func() { <-done })
}

// Neither a plan nor an agent's session on a project that is not managed writes the
// switch.
func TestLandMobileChoiceIsTheOwnersRunAlone(t *testing.T) {
	for name, tc := range map[string]struct {
		planOnly, agent bool
		want            any
	}{
		"the owner's update":            {want: true},
		"a plan":                        {planOnly: true},
		"an agent, project not managed": {agent: true},
	} {
		t.Run(name, func(t *testing.T) {
			r := mobileRig(t)
			if tc.agent {
				t.Setenv("CLAUDECODE", "1")
			}
			e := rigEngine(t, r.initRig, &initOptions{door: updateDoor.name, planOnly: tc.planOnly})
			r.db.Set(mobilesession.EnabledPath, nil)
			if err := e.r.readMobileChoice(t.Context(), e.lc, nil, true); err != nil {
				t.Fatal(err)
			}
			e.r.landMobileChoice(t.Context(), e.lc)
			if got := r.db.Value(mobilesession.EnabledPath); got != tc.want {
				t.Errorf("the project's record is %v, want %v; warnings %q", got, tc.want, e.r.res.Warnings)
			}
		})
	}
}

// An installation of 0.52.0 converges in one update: any off it held becomes the
// switch, a public service already running stays on, and nothing else ever starts
// one. What held the old choice is gone afterwards.
func TestUpdateMobileTakesOverAnOlderChoice(t *testing.T) {
	yes, no := true, false
	for name, tc := range map[string]struct {
		tfvars, wanted, policy *bool
		running                bool
		want                   any
		says                   string
	}{
		"the policy's published true":          {policy: &yes},
		"typed on, never deployed":             {tfvars: &yes, policy: &yes, says: "enable_mobile_service no longer starts the mobile service: fugaro settings set mobile.enabled true"},
		"recorded on, never deployed":          {wanted: &yes, tfvars: &yes},
		"running":                              {tfvars: &yes, policy: &yes, running: true, want: true},
		"running, off in the policy":           {tfvars: &yes, policy: &no, running: true, want: false},
		"running, off in the project's record": {tfvars: &yes, wanted: &no, policy: &yes, running: true, want: false},
		"running, turned off on this machine":  {tfvars: &no, wanted: &yes, policy: &yes, running: true, want: false},
		"not running, off in the policy":       {policy: &no, want: false},
	} {
		t.Run(name, func(t *testing.T) {
			r := mobileRig(t)
			if tc.running {
				mobileUpdate(t)
				mobileRunning(t, r, r.credentialsRef(), mobileWhole...)
			}
			r.db.Set(mobilesession.EnabledPath, nil)
			if tc.tfvars != nil {
				recordMobileService(t, r, *tc.tfvars)
			}
			if tc.wanted != nil {
				r.db.Set(oldMobileWantedPath, *tc.wanted)
			}
			if tc.policy != nil {
				publishOldMobilePolicy(r, *tc.policy)
			}
			applies := r.captureApplies(t)

			out := mobileUpdate(t)

			if got := r.db.Value(mobilesession.EnabledPath); got != tc.want {
				t.Errorf("the switch is %v, want %v:\n%s", got, tc.want, out)
			}
			for _, old := range []string{oldMobileWantedPath, oldMobilePolicyPath} {
				if got := r.db.Value(old); got != nil {
					t.Errorf("%s still holds %v", old, got)
				}
			}
			if !strings.Contains(out, tc.says) {
				t.Errorf("the run does not say %q:\n%s", tc.says, out)
			}
			if on, _ := r.tfvars(t)[infra.MobileServiceKey].(bool); on != (tc.want == true) {
				t.Errorf("this machine's tfvars say %v:\n%s", on, out)
			}
			for _, doc := range capturedApplies(t, applies, "installation") {
				held, given := doc["mobile_service_held"].([]any)
				if public := doc[infra.MobileServiceKey] == true && !given || slices.Contains(held, any("public")); public != (tc.want == true) {
					t.Errorf("an apply ran with the public service %v: %v held %v", public, doc[infra.MobileServiceKey], held)
				}
			}
		})
	}
}

// An installation whose service runs and whose choice an older release left holds no
// switch, and its rules do not ask for one. The switch is written before the rules
// that do, so an update cut off between the two leaves every phone connected.
func TestUpdateKeepsAPhoneConnectedAcrossTheSwitchRule(t *testing.T) {
	previous, err := os.ReadFile("../budget/rules/testdata/rules.generation13.json")
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		fail   func(t *testing.T, r *imagesRig)
		choice any
		says   string
	}{
		"cut off at the rules":      {func(_ *testing.T, r *imagesRig) { r.db.DenyRules(1) }, true, "permission"},
		"the switch cannot be read": {func(t *testing.T, _ *imagesRig) { refuseSwitchReads(t) }, nil, "the phone-access switch could not be read first"},
		"the switch cannot be set":  {func(_ *testing.T, r *imagesRig) { r.db.Deny(mobilesession.EnabledPath) }, nil, "the phone-access switch could not be written first"},
	} {
		for door, args := range map[string][]string{"update": {"update"}, "with the Firebase project": {"update", "--firebase-project", fpID}} {
			t.Run(name+", "+door, func(t *testing.T) {
				r := mobileRig(t)
				mobileUpdate(t)
				mobileRunning(t, r, r.credentialsRef(), mobileWhole...)
				r.db.Set(mobilesession.EnabledPath, nil)
				r.db.SetRules(previous)
				r.db.Set(projectpolicy.PathRulesMarker(), 13)
				tc.fail(t, r)

				out, errOut, err := executeStdin(t, "", args...)

				if err == nil || !strings.Contains(strings.ToLower(err.Error()), tc.says) {
					t.Fatalf("err = %v, want %q\n%s%s", err, tc.says, out, errOut)
				}
				if got := r.db.Value(mobilesession.EnabledPath); got != tc.choice {
					t.Errorf("the switch is %v, want %v", got, tc.choice)
				}
				if !infra.SameJSON(r.db.Rules(), previous) {
					t.Error("the rules moved")
				}

				r.db.Deny("")
				budgetTransport = nil
				if out, errOut, err := executeStdin(t, "", args...); err != nil {
					t.Fatalf("the next update: %v\n%s%s", err, out, errOut)
				}
				if got := r.db.Value(mobilesession.EnabledPath); got != true {
					t.Errorf("after the next update the switch is %v, want true", got)
				}
				if !infra.SameJSON(r.db.Rules(), generatedRules(t)) || fmt.Sprint(r.db.Value(projectpolicy.PathRulesMarker())) != fmt.Sprint(projectpolicy.RulesVersion) {
					t.Errorf("the next update left the marker at %v", r.db.Value(projectpolicy.PathRulesMarker()))
				}
			})
		}
	}
}

// refuseSwitchReads refuses every read of the switch and of nothing else.
func refuseSwitchReads(t *testing.T) {
	t.Helper()
	budgetTransport = switchReadsRefused{}
	t.Cleanup(func() { budgetTransport = nil })
}

type switchReadsRefused struct{}

func (switchReadsRefused) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodGet && strings.Contains(req.URL.Path, mobilesession.EnabledPath) {
		return &http.Response{StatusCode: http.StatusUnauthorized, Header: http.Header{}, Request: req,
			Body: io.NopCloser(strings.NewReader(`{"error":"Permission denied"}`))}, nil
	}
	return http.DefaultTransport.RoundTrip(req)
}

// A run on a job the plan removes leaves the installation's apply for a later
// update, and the switch is written before the rules all the same.
func TestUpdateWritesTheSwitchWhenTheApplyIsLeft(t *testing.T) {
	const job = "fugaro-p-acme-standard-github-0123456789ab"
	r := mobileRig(t)
	mobileUpdate(t)
	mobileRunning(t, r, r.credentialsRef(), mobileWhole...)
	r.db.Set(mobilesession.EnabledPath, nil)
	r.db.SetRules([]byte(`{"rules":{".read":false,".write":false}}`))
	r.db.Set(projectpolicy.PathRulesMarker(), 13)
	r.setPlanAt(t, "installation", planChange{"address": `module.project["` + testutil.ProjectJobNamed("standard", "github", "") + `"].google_cloud_run_v2_job.this`,
		"type":   "google_cloud_run_v2_job",
		"change": map[string]any{"actions": []string{"delete"}, "before": map[string]any{"name": job}, "after": map[string]any{}}})
	r.run.SetJob(job, nil, "")
	r.run.Start(job)

	out, errOut, err := executeStdin(t, "", "update", "--firebase-project", fpID)

	if err != nil || !strings.Contains(out+errOut, "a run is executing on") {
		t.Fatalf("err = %v, want the apply left and the update finished\n%s%s", err, out, errOut)
	}
	if got := r.db.Value(mobilesession.EnabledPath); got != true {
		t.Errorf("the switch is %v, want true", got)
	}
	if !infra.SameJSON(r.db.Rules(), generatedRules(t)) {
		t.Error("the rules were not deployed")
	}
}

// A machine that records no database writes the switch before the rules too.
func TestUpdateWritesTheSwitchFromAMachineWithNoDatabase(t *testing.T) {
	r := mobileRig(t)
	mobileUpdate(t)
	mobileRunning(t, r, r.credentialsRef(), mobileWhole...)
	r.db.Set(mobilesession.EnabledPath, nil)
	r.db.SetRules([]byte(`{"rules":{".read":false,".write":false}}`))
	r.db.Set(projectpolicy.PathRulesMarker(), 13)
	rewriteRigConfig(t, r, func(lc *localcfg.Config) { lc.Budget = nil })
	r.db.DenyRules(1)

	out, errOut, err := executeStdin(t, "", "update", "--firebase-project", fpID)

	if err == nil || r.db.Value(mobilesession.EnabledPath) != true {
		t.Fatalf("err = %v and the switch is %v, want it on before the refused rules\n%s%s", err, r.db.Value(mobilesession.EnabledPath), out, errOut)
	}
}

// A project that never had the service is not held by a switch nobody can read.
func TestUpdateDeploysRulesWithNoServiceAndAnUnreadSwitch(t *testing.T) {
	r := mobileRig(t)
	mobileRunning(t, r, r.credentialsRef())
	r.db.Set(mobilesession.EnabledPath, nil)
	r.db.SetRules([]byte(`{"rules":{".read":false,".write":false}}`))
	r.db.Set(projectpolicy.PathRulesMarker(), 13)
	refuseSwitchReads(t)
	mobileUpdate(t)
	if !infra.SameJSON(r.db.Rules(), generatedRules(t)) {
		t.Error("the rules were not deployed")
	}
}

// A switch the run has not read, by a failure or because this machine recorded no
// database, is read again before the rules, and the first reading stands after.
func TestMobileSwitchIsReadAgainBeforeTheRules(t *testing.T) {
	off := false
	failed := errors.New("no answer")
	for name, tc := range map[string]struct {
		choice mobileChoice
		stored any
		want   any
	}{
		"a failed read":                  {mobileChoice{settled: true, unread: failed, running: true}, nil, true},
		"no database recorded":           {mobileChoice{running: true}, nil, true},
		"this machine said off":          {mobileChoice{settled: true, unread: failed, running: true, local: &off}, nil, nil},
		"already off":                    {mobileChoice{settled: true, unread: failed, running: true}, false, false},
		"not a bool, which doctor names": {mobileChoice{settled: true, unread: failed, running: true}, "maybe", "maybe"},
		"no service":                     {mobileChoice{settled: true, unread: failed}, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			r := mobileRig(t)
			e := rigEngine(t, r.initRig, &initOptions{door: updateDoor.name})
			r.db.Set(mobilesession.EnabledPath, tc.stored)
			e.r.mobileChoice = tc.choice
			if err := e.r.mobileSwitchBeforeRules(t.Context(), e.lc); err != nil {
				t.Fatal(err)
			}
			if got := r.db.Value(mobilesession.EnabledPath); got != tc.want {
				t.Errorf("the switch is %v, want %v", got, tc.want)
			}
			if e.r.mobileChoice != tc.choice {
				t.Errorf("the reading moved to %+v", e.r.mobileChoice)
			}
		})
	}
}

// Only the state says that a service runs. With no switch set, tfvars that claim one
// start nothing, whoever wrote them, and the switch stays unset.
func TestUpdateMobileTfvarsNeverOpenTheService(t *testing.T) {
	whole := []any{"account", "database", "key", "public", "ring", "role", "service"}
	for name, tc := range map[string]struct {
		vars  map[string]any
		agent bool
	}{
		"another machine removed the service":  {vars: map[string]any{infra.MobileServiceKey: true, "mobile_service_config": map[string]any{}}},
		"a stale list of what the state holds": {vars: map[string]any{"mobile_service_held": whole}},
		"an agent writes the switch":           {agent: true, vars: map[string]any{infra.MobileServiceKey: true, "mobile_service_config": map[string]any{}}},
		"an agent writes what the state holds": {agent: true, vars: map[string]any{"mobile_service_held": whole, "mobile_service_config": map[string]any{}}},
		"an agent writes both":                 {agent: true, vars: map[string]any{infra.MobileServiceKey: true, "mobile_service_held": whole}},
	} {
		t.Run(name, func(t *testing.T) {
			r := mobileRig(t)
			r.db.Set(mobilesession.EnabledPath, nil)
			mobileRunning(t, r, r.credentialsRef())
			editTfvars(t, r, func(doc map[string]any) { maps.Copy(doc, tc.vars) })
			if tc.agent {
				t.Setenv("CLAUDECODE", "1")
			}
			applies := r.captureApplies(t)

			out, errOut, err := executeStdin(t, "", "update")
			out += errOut
			// The rest of an agent's update is not this test's.
			if err != nil && !(tc.agent && strings.Contains(err.Error(), "left for you")) {
				t.Fatalf("%v\n%s", err, out)
			}
			docs := capturedApplies(t, applies, "installation")
			if len(docs) == 0 {
				t.Fatalf("no shared apply:\n%s", out)
			}

			if got := r.db.Value(mobilesession.EnabledPath); got != nil {
				t.Errorf("the update wrote the switch %v:\n%s", got, out)
			}
			for _, doc := range append(docs, r.tfvars(t)) {
				if held, _ := doc["mobile_service_held"].([]any); doc[infra.MobileServiceKey] != nil || len(held) > 0 {
					t.Errorf("a document has the service at %v, held %v:\n%s", doc[infra.MobileServiceKey], held, out)
				}
			}
			if r.db.Value(mobileDeploymentPath) != nil {
				t.Error("a deployment node was published")
			}
		})
	}
}

// A state nobody can read leaves nothing to check the tfvars' own list against, so
// no plan is made from it.
func TestUpdateMobileRefusesAListItCannotCheck(t *testing.T) {
	r := mobileRig(t)
	r.script["show -json@installation"] = map[string]any{"exit": 1, "stderr": "Error: no state"}
	r.save(t)
	e := rigEngine(t, r.initRig, &initOptions{door: updateDoor.name})
	if err := e.setup(t.Context()); err != nil {
		t.Fatal(err)
	}
	for vars, refused := range map[string]bool{`{}`: false, `{"mobile_service_held": ["public", "service"]}`: true} {
		if err := e.wd.WriteVars([]byte(vars)); err != nil {
			t.Fatal(err)
		}
		if err := e.r.keepStateHeldBlocks(t.Context(), e.wd, e.t, e.lc, infra.InstallationOutputs{}, false, &infra.Imports{}); (err != nil) != refused {
			t.Errorf("%s: err %v, want a refusal %v", vars, err, refused)
		}
	}
}

// publishOldMobilePolicy is a policy node of 0.52.0 with its phone switch at on.
func publishOldMobilePolicy(r *imagesRig, on bool) {
	r.db.Set(projectpolicy.PathShared(), map[string]any{"version": projectpolicy.Version, "budget": map[string]any{"mode": "observe"},
		"mobile": map[string]any{"enabled": on, "sync": true}})
}

// The policy's own off outlives an update that did not finish: a service of 0.52.0
// still running reads nothing else.
func TestUpdateMobileKeepsAnUnfinishedOff(t *testing.T) {
	r := mobileRig(t)
	r.db.Set(mobilesession.EnabledPath, nil)
	publishOldMobilePolicy(r, false)
	r.db.Deny(mobilesession.EnabledPath)
	out := mobileUpdate(t)
	if r.db.Value(oldMobilePolicyPath) != false {
		t.Errorf("the off was deleted before the switch held it:\n%s", out)
	}
	if !strings.Contains(out, "phone-access switch was not written") {
		t.Errorf("the run does not say so:\n%s", out)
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
				r.db.Set(mobilesession.EnabledPath, "maybe")
				applies := r.captureApplies(t)
				out := mobileUpdate(t)
				if !strings.Contains(out, "its switch could not be read") {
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
			r.db.Set(mobilesession.EnabledPath, false)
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
	mailboxKeyInCloud = func(context.Context, *localcfg.Config) (cloudMailboxKey, error) { return soundMailboxKey(), nil }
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

// soundMailboxKey is the key as Fugaro's own apply creates it, before any grant.
func soundMailboxKey() cloudMailboxKey {
	return cloudMailboxKey{
		ring:    mailbox.ConsumerKeyRingPath(initProject, "us-east5"),
		key:     mailbox.ConsumerCryptoKeyPath(initProject, "us-east5"),
		about:   &kmspb.CryptoKey{Purpose: kmspb.CryptoKey_ASYMMETRIC_SIGN},
		version: &kmspb.CryptoKeyVersion{Algorithm: kmspb.CryptoKeyVersion_EC_SIGN_ED25519, ProtectionLevel: kmspb.ProtectionLevel_SOFTWARE},
	}
}

// An existing key is adopted when nothing read of it is wrong, whatever an honest
// installation is missing: its record, some of its signers, or its key.
func TestAdoptMailboxKeyChecksIt(t *testing.T) {
	const (
		admin   = "user:Admin@example.com"
		gone    = "user:gone@example.com"
		orch    = "serviceAccount:fugaro-orch@" + initProject + ".iam.gserviceaccount.com"
		signer  = "projects/" + initProject + "/roles/" + tf.MailboxSignerRole
		onKey   = "key fugaro-mailbox-consumer"
		onRing  = "key ring fugaro-mailbox"
		off     = ": fugaro settings set mobile.enabled false"
		removal = ": remove it, then update"
	)
	grant := func(on, role, member string) func(*cloudMailboxKey) {
		return func(k *cloudMailboxKey) {
			k.grants = append(k.grants, mailboxGrant{on: on, role: role, member: member})
		}
	}
	state := func(s kmspb.CryptoKeyVersion_CryptoKeyVersionState) func(*cloudMailboxKey) {
		return func(k *cloudMailboxKey) { k.version.State = s }
	}
	record := func(key byte) any {
		return map[string]any{"v": mailbox.ConsumerKeyNodeVersion, "public_key": mailbox.EncodeConsumerPublicKey(bytes.Repeat([]byte{key}, mailbox.ConsumerPublicKeySize))}
	}
	for name, tc := range map[string]struct {
		key     func(*cloudMailboxKey)
		readErr error
		pubErr  error
		record  any
		removed []string
		deny    string
		// wrong is the whole refusal, failed a read that could not be made.
		wrong, failed, warns string
	}{
		"created by an update that was cut off": {},
		"its record names it":                   {record: record(7)},
		"a ring and no key":                     {key: func(k *cloudMailboxKey) { *k = cloudMailboxKey{ring: k.ring} }, record: record(8)},
		"neither, a first update":               {key: func(k *cloudMailboxKey) { *k = cloudMailboxKey{} }},
		"the orchestrator's row":                {key: grant(onKey, signer, orch)},
		"a deleted orchestrator's row":          {key: grant(onKey, signer, "deleted:"+orch+"?uid=123")},
		"an admin's row, in another case":       {key: grant(onKey, signer, "user:admin@example.com")},
		"a group of admins":                     {key: grant(onKey, signer, "group:admins@example.com")},
		"a removed admin's row": {key: grant(onKey, signer, gone), removed: []string{gone},
			warns: gone + " was removed but may still sign answers to phones: remove them from key fugaro-mailbox-consumer in Cloud KMS"},

		"purpose": {key: func(k *cloudMailboxKey) { k.about.Purpose = kmspb.CryptoKey_ENCRYPT_DECRYPT }, wrong: onKey + " has purpose ENCRYPT_DECRYPT" + off},
		"algorithm": {key: func(k *cloudMailboxKey) { k.version.Algorithm = kmspb.CryptoKeyVersion_EC_SIGN_P256_SHA256 },
			wrong: onKey + " has algorithm EC_SIGN_P256_SHA256" + off},
		"protection level": {key: func(k *cloudMailboxKey) { k.version.ProtectionLevel = kmspb.ProtectionLevel_EXTERNAL },
			wrong: onKey + " has protection level EXTERNAL" + off},
		"imported":    {key: func(k *cloudMailboxKey) { k.version.ImportJob = "job" }, wrong: onKey + " was imported" + off},
		"import only": {key: func(k *cloudMailboxKey) { k.about.ImportOnly, k.version = true, nil }, wrong: onKey + " was imported" + off},
		"no version": {key: func(k *cloudMailboxKey) { k.version = nil },
			wrong: onKey + " has no version 1: create it in Cloud KMS as EC_SIGN_ED25519, then update"},
		"a deleted version 1": {key: func(k *cloudMailboxKey) { k.version, k.lostVersion = nil, true },
			wrong: onKey + " lost its version 1" + off},
		"a destroyed version 1": {key: state(kmspb.CryptoKeyVersion_DESTROYED), wrong: onKey + " has a destroyed version 1" + off},
		"a version 1 being destroyed": {key: state(kmspb.CryptoKeyVersion_DESTROY_SCHEDULED),
			wrong: onKey + "'s version 1 is scheduled for destruction: restore and enable it in Cloud KMS, then update"},
		"a disabled version 1": {key: state(kmspb.CryptoKeyVersion_DISABLED),
			wrong: onKey + "'s version 1 is disabled: enable it in Cloud KMS, then update"},
		"an enabled version 1": {key: state(kmspb.CryptoKeyVersion_ENABLED)},
		"an unexpected signer": {key: grant(onKey, signer, gone), wrong: "unexpected " + gone + " (fugaroMailboxSigner) on KMS " + onKey + removal},
		"another project's orchestrator": {key: grant(onKey, signer, "serviceAccount:fugaro-orch@other.iam.gserviceaccount.com"),
			wrong: "unexpected serviceAccount:fugaro-orch@other.iam.gserviceaccount.com (fugaroMailboxSigner) on KMS " + onKey + removal},
		"an admin with another role": {key: grant(onKey, "roles/cloudkms.admin", admin), wrong: "unexpected " + admin + " (cloudkms.admin) on KMS " + onKey + removal},
		"a role on the ring":         {key: grant(onRing, "roles/cloudkms.signer", gone), wrong: "unexpected " + gone + " (cloudkms.signer) on KMS " + onRing + removal},
		"a role on a ring with no key": {key: func(k *cloudMailboxKey) {
			*k = cloudMailboxKey{ring: k.ring}
			grant(onRing, "roles/cloudkms.signer", gone)(k)
		}, wrong: "unexpected " + gone + " (cloudkms.signer) on KMS " + onRing + removal},
		"a conditional grant": {key: func(k *cloudMailboxKey) {
			k.grants = []mailboxGrant{{on: onKey, role: signer, member: admin, conditional: true}}
		}, wrong: "unexpected " + admin + " (fugaroMailboxSigner) on KMS " + onKey + removal},
		"the record names another": {record: record(8),
			wrong: "config/admin/mailbox_key is not Cloud KMS's key: delete that record, update, pair phones again"},

		"an unreadable key or policy":  {readErr: errors.New("permission denied"), failed: "reading the phones' signing key: permission denied"},
		"an unreadable removal record": {key: grant(onKey, signer, gone), deny: PathRemoved, failed: "the removal record is unreadable"},
		"an unreadable record":         {record: record(8), deny: mailbox.ConsumerKeyNodePath, warns: "the phones' signing key was not compared with its record: "},
		"a record of another shape":    {record: map[string]any{"v": 2}, warns: "config/admin/mailbox_key is version 2"},
		"an unreadable public half":    {record: record(8), pubErr: errors.New("version disabled"), warns: "not compared with its record: version disabled"},
	} {
		t.Run(name, func(t *testing.T) {
			r := mobileRig(t)
			oldSelf, oldKey, oldPub := selfCommand, mailboxKeyInCloud, consumerPublicKey
			t.Cleanup(func() { selfCommand, mailboxKeyInCloud, consumerPublicKey = oldSelf, oldKey, oldPub })
			selfCommand = func() string { return "fugaro" }
			k := soundMailboxKey()
			if tc.key != nil {
				tc.key(&k)
			}
			mailboxKeyInCloud = func(context.Context, *localcfg.Config) (cloudMailboxKey, error) { return k, tc.readErr }
			if tc.pubErr != nil {
				consumerPublicKey = func(context.Context, *localcfg.Config) ([]byte, error) { return nil, tc.pubErr }
			}
			if tc.record != nil {
				r.db.Set(mailbox.ConsumerKeyNodePath, tc.record)
			}
			r.db.Set(PathRemoved, map[string]any{"removed": tc.removed})
			if tc.deny != "" {
				r.db.DenyRead(tc.deny)
			}
			e := rigEngine(t, r.initRig, &initOptions{door: updateDoor.name})
			if err := e.setup(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := e.wd.WriteVars([]byte(`{"operators": ["` + admin + `", "group:admins@example.com"]}`)); err != nil {
				t.Fatal(err)
			}
			before := len(e.r.res.Warnings)
			var im infra.Imports
			err := e.r.adoptMailboxKey(t.Context(), &tf.State{}, e.wd, e.lc, &im)

			var wrong *mailboxKeyWrong
			switch {
			case tc.wrong != "":
				if !errors.As(err, &wrong) || wrong.why != tc.wrong {
					t.Errorf("the refusal is %v, want %q", err, tc.wrong)
				}
			case tc.failed != "":
				if err == nil || errors.As(err, &wrong) || !strings.Contains(err.Error(), tc.failed) {
					t.Errorf("the failed read is %v, want %q and not a wrong key", err, tc.failed)
				}
			case err != nil:
				t.Errorf("not adopted: %v", err)
			}
			want := 0
			if err == nil {
				for _, id := range []string{k.ring, k.key} {
					if id != "" {
						want++
					}
				}
			}
			if len(im.List) != want {
				t.Errorf("imports %v, want %d", im.List, want)
			}
			if got := strings.Join(e.r.res.Warnings[before:], "\n"); !strings.Contains(got, tc.warns) || tc.warns == "" && got != "" {
				t.Errorf("warnings %q, want %q", got, tc.warns)
			}
		})
	}
}

type keyVersionsServer struct {
	kmspb.UnimplementedKeyManagementServiceServer
	versions []*kmspb.CryptoKeyVersion
	err      error
}

func (s *keyVersionsServer) ListCryptoKeyVersions(context.Context, *kmspb.ListCryptoKeyVersionsRequest) (*kmspb.ListCryptoKeyVersionsResponse, error) {
	return &kmspb.ListCryptoKeyVersionsResponse{CryptoKeyVersions: s.versions}, s.err
}

// A key with no version 1 can be given one only while it never had any.
func TestHasKeyVersions(t *testing.T) {
	fake := &keyVersionsServer{}
	srv := grpc.NewServer()
	kmspb.RegisterKeyManagementServiceServer(srv, fake)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(srv.Stop)
	client, err := kms.NewKeyManagementClient(t.Context(), option.WithEndpoint(l.Addr().String()), option.WithoutAuthentication(),
		option.WithGRPCDialOption(grpc.WithTransportCredentials(insecure.NewCredentials())))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if has, err := hasKeyVersions(t.Context(), client, "key"); has || err != nil {
		t.Errorf("a key with none = %v, %v", has, err)
	}
	fake.versions = []*kmspb.CryptoKeyVersion{{Name: "key/cryptoKeyVersions/2"}}
	if has, err := hasKeyVersions(t.Context(), client, "key"); !has || err != nil {
		t.Errorf("a key with version 2 alone = %v, %v", has, err)
	}
	fake.err = status.Error(codes.PermissionDenied, "denied")
	if _, err := hasKeyVersions(t.Context(), client, "key"); err == nil {
		t.Error("a refused list reads as an answer")
	}
}

// A key that is refused costs the service alone, and turning phones off, as the
// line says, ends it.
func TestUpdateGoesOnPastAWrongMailboxKey(t *testing.T) {
	r := mobileRig(t)
	k := soundMailboxKey()
	k.about.Purpose = kmspb.CryptoKey_ENCRYPT_DECRYPT
	old := mailboxKeyInCloud
	mailboxKeyInCloud = func(context.Context, *localcfg.Config) (cloudMailboxKey, error) { return k, nil }
	t.Cleanup(func() { mailboxKeyInCloud = old })
	setCredentialsMember(t, r, "image", oldCredentialsRef(convergePrev))

	out := mobileUpdate(t)
	if !strings.Contains(out, "mobile service not deployed: key fugaro-mailbox-consumer has purpose ENCRYPT_DECRYPT: ") {
		t.Errorf("the update does not name the fault:\n%s", out)
	}
	if !strings.Contains(out, "credentials service updated") {
		t.Errorf("the refusal stopped the rest of the update:\n%s", out)
	}
	r.db.Set(mobilesession.EnabledPath, false)
	if out := mobileUpdate(t); strings.Contains(out, "fugaro-mailbox-consumer") {
		t.Errorf("the update still speaks of the key with phones off:\n%s", out)
	}
}

// Cloud KMS unavailable for as long as it is asked costs the service alone.
func TestUpdateGoesOnPastAMailboxKeyThatNeverAnswers(t *testing.T) {
	r := mobileRig(t)
	oldKey, oldTimeout := mailboxKeyInCloud, mailboxKeyTimeout
	t.Cleanup(func() { mailboxKeyInCloud, mailboxKeyTimeout = oldKey, oldTimeout })
	mailboxKeyTimeout = 20 * time.Millisecond
	mailboxKeyInCloud = func(ctx context.Context, _ *localcfg.Config) (cloudMailboxKey, error) {
		select {
		case <-ctx.Done():
			return cloudMailboxKey{}, ctx.Err()
		case <-time.After(10 * time.Second):
			return soundMailboxKey(), errors.New("the read had no deadline")
		}
	}
	setCredentialsMember(t, r, "image", oldCredentialsRef(convergePrev))

	out := mobileUpdate(t)
	if !strings.Contains(out, "reading the phones' signing key: Cloud KMS did not answer in 20ms") || strings.Contains(out, "had no deadline") {
		t.Errorf("the update does not say that the read ran out of time:\n%s", out)
	}
	if !strings.Contains(out, "credentials service updated") {
		t.Errorf("the read stopped the rest of the update:\n%s", out)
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
