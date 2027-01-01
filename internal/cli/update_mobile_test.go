package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/computersession"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox"
	"github.com/dimipaun/fugaro/internal/mailbox/keychain"
	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const (
	mobileTestAccount = "fugaro-mobile@" + initProject + ".iam.gserviceaccount.com"
	mobileTestURL     = "https://fugaro-mobile-123456789012.us-east5.run.app"
)

// testConsumerPublicKey stands for the installation's Cloud KMS key.
var testConsumerPublicKey = bytes.Repeat([]byte{7}, mailbox.ConsumerPublicKeySize)

// goldenMobileRows are the rows the mobile service adds to the installation
// root, as real terraform plans them, so the gate judges the plan it meets.
func goldenMobileRows(t *testing.T, image string) []planChange {
	t.Helper()
	var plan struct {
		ResourceChanges []planChange `json:"resource_changes"`
	}
	doc := strings.ReplaceAll(readRepoFile(t, "internal/infra/tf/testdata/golden/installation-mobile.plan.json"), "aurora-fp", initProject)
	if err := json.Unmarshal([]byte(doc), &plan); err != nil {
		t.Fatal(err)
	}
	var rows []planChange
	for _, rc := range plan.ResourceChanges {
		a, _ := rc["address"].(string)
		if strings.Contains(a, ".mailbox_admin_signer[") {
			continue // the golden's admin is not on this rig's roster
		}
		if a == "module.installation.google_cloud_run_v2_service.mobile[0]" {
			after := rc["change"].(map[string]any)["after"].(map[string]any)
			after["template"].([]any)[0].(map[string]any)["containers"].([]any)[0].(map[string]any)["image"] = image
		}
		if strings.Contains(a, "mailbox") || strings.Contains(a, ".mobile") {
			rows = append(rows, rc)
		}
	}
	if len(rows) != 6 {
		t.Fatalf("the golden plan holds %d mobile rows, want 6", len(rows))
	}
	return rows
}

// mobileConvergeRig is an installation at the previous release: the credentials
// service one image behind, the rules and the policy behind, no mobile service.
func mobileConvergeRig(t *testing.T) *convergeRig {
	t.Helper()
	r := orchestratorConvergeRig(t, true)
	lc := updatedConfig(t)
	lc.Budget.FirebaseAPIKey = fpAPIKey
	b, err := lc.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	// The rows a real plan adds, so the managed gate judges them, public
	// binding included.
	r.setPlanAt(t, "installation", append(append(
		installationCredentialsPlan("update", r.credentialsRef()),
		installationServicePlan(orchestratorServiceShape(), "update", r.credentialsRef())...),
		goldenMobileRows(t, r.credentialsRef())...)...)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service":    credentialsServiceOutput(),
		"intake":                 intakeServiceOutput(),
		"mobile_service_account": mobileTestAccount, "history_service_account": historyAccount, "history_job": nil,
	})}
	holdSigner(t, r.imagesRig)
	r.save(t)
	return r
}

func mobileDeploymentOf(t *testing.T, r *imagesRig) mobileDeployment {
	t.Helper()
	var d mobileDeployment
	b, err := json.Marshal(r.db.Value(mobileDeploymentPath))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

// One plain update takes the previous release's installation to the mobile
// service, with a run in flight and a phone paired the old way.
func TestUpdateMobileConvergesThePreviousVersion(t *testing.T) {
	r := mobileConvergeRig(t)
	r.db.Set(rules.PathDevices+"/m~phone", map[string]any{"name": "Pixel", "email": "a@example.com", "role": "admin"})
	r.db.Set(mobilesession.EnabledPath, true)
	run := startRunInFlight(t, r)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if on := r.tfvars(t)[infra.MobileServiceKey]; on != true {
		t.Fatalf("%s = %v after the update, want true:\n%s", infra.MobileServiceKey, on, out)
	}
	if node, _ := r.db.Value(mobileDeploymentPath).(map[string]any); node["serving"] != true {
		t.Errorf("the deployment node does not say the service runs: %v", node)
	}
	d := mobileDeploymentOf(t, r.imagesRig)
	if d.Endpoint != mobileTestURL || d.APIKey != fpAPIKey || d.SignerAccount != "fugaro-device-signer@"+initProject+".iam.gserviceaccount.com" {
		t.Errorf("the deployment node is %+v", d)
	}
	if _, err := mobileChallengeKey(d.ChallengeKey); err != nil {
		t.Errorf("the service would refuse the challenge key: %v", err)
	}
	key, _ := r.db.Value(mailbox.ConsumerKeyNodePath).(map[string]any)
	if pub, _ := key["public_key"].(string); pub != mailbox.EncodeConsumerPublicKey(testConsumerPublicKey) {
		t.Errorf("the published consumer key is %v:\n%s", key, out)
	}
	if r.db.Value(rules.PathDevices+"/m~phone") == nil {
		t.Error("the update removed a phone paired the old way")
	}

	if line := inFlightLine(t, out); !strings.Contains(line, "1 run in flight: update waits for none") {
		t.Errorf("the note about the run in flight: %q", line)
	}
	rec, err := run.store.ReadRecord(context.Background())
	if err != nil || rec.Status != runstore.StatusRunning {
		t.Errorf("the run in flight reads %+v, %v", rec, err)
	}
	run.laterWrites(t, r)
	for _, claim := range []string{"identity pairing", "sign in on your phone"} {
		if strings.Contains(out, claim) {
			t.Errorf("the update offers %q, which the mobile app has no screen for:\n%s", claim, out)
		}
	}
}

// An installation at the previous release already runs the mobile service and its
// key: one plain update lets its admins sign, with a run in flight, and warns of
// nothing. The next one plans the same document.
func TestUpdateLetsTheAdminsSignOnThePreviousVersion(t *testing.T) {
	const admin = "user:admin@example.com"
	r := mobileConvergeRig(t)
	lc := updatedConfig(t)
	lc.Terraform.Operators, lc.Terraform.Admins = []string{admin}, []string{admin}
	b, err := lc.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(installationConfigPath(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	r.db.Set(mobilesession.EnabledPath, true)
	r.db.Set(rules.PathDevices+"/m~phone", map[string]any{"name": "Pixel", "email": "a@example.com", "role": "admin"})
	recordMobileService(t, r.imagesRig, true)
	mobileState(t, r.imagesRig, "", mobileWhole...)
	const grant = "module.installation.google_kms_crypto_key_iam_member.mailbox_admin_signer"
	r.setPlanAt(t, "installation", append(installationCredentialsPlan("update", r.credentialsRef()), planChange{
		"address": grant + `["` + admin + `"]`, "type": "google_kms_crypto_key_iam_member", "mode": "managed",
		"change": map[string]any{"actions": []string{"create"}, "before": nil, "after_unknown": map[string]any{"id": true, "etag": true}, "after": map[string]any{
			"crypto_key_id": mailbox.ConsumerCryptoKeyPath(initProject, "us-east5"), "member": admin, "condition": []any{},
			"role": "projects/" + initProject + "/roles/" + tf.MailboxSignerRole}},
	})...)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(), "intake": intakeServiceOutput(), "mobile_service_account": mobileTestAccount,
		"history_service_account": historyAccount, "history_job": nil,
		"launchers": []string{admin}, "operators": []string{admin},
	})}
	r.save(t)
	run := startRunInFlight(t, r)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if !slices.Contains(r.applies(t), "installation") {
		t.Fatalf("the update did not apply the installation root:\n%s", out)
	}
	if got := fmt.Sprint(r.tfvars(t)["operators"]); got != "["+admin+"]" {
		t.Errorf("the plan's admins are %s, want %s: they are who the module lets sign", got, admin)
	}
	if strings.Contains(out, "who is not one of the project's admins") || strings.Contains(out, "is outside what the review announced") {
		t.Errorf("the update warns of the admins' own grant:\n%s", out)
	}
	if r.db.Value(rules.PathDevices+"/m~phone") == nil {
		t.Error("the update removed a paired phone")
	}
	rec, err := run.store.ReadRecord(context.Background())
	if err != nil || rec.Status != runstore.StatusRunning {
		t.Errorf("the run in flight reads %+v, %v", rec, err)
	}
	run.laterWrites(t, r)
}

// recordMobileService writes the switch into this machine's tfvars, as 0.52.0 did.
func recordMobileService(t *testing.T, r *imagesRig, on bool) {
	t.Helper()
	path := filepath.Join(r.root(), infra.VarsFile)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	doc[infra.MobileServiceKey] = on
	if b, err = json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// mobileState is the installation's state holding these parts of the service,
// tainted being the one terraform would replace.
func mobileState(t *testing.T, r *imagesRig, tainted string, parts ...string) {
	t.Helper()
	var res []map[string]any
	for _, a := range parts {
		res = append(res, map[string]any{"address": "module.installation." + a + "[0]", "tainted": a == tainted})
	}
	b, err := json.Marshal(map[string]any{"format_version": "1.0", "values": map[string]any{"root_module": map[string]any{
		"child_modules": []any{map[string]any{"address": "module.installation", "resources": res}}}}})
	if err != nil {
		t.Fatal(err)
	}
	r.script["show -json@installation"] = map[string]any{"stdout": string(b)}
	r.save(t)
}

var mobileWhole = []string{"google_service_account.mobile", "google_cloud_run_v2_service.mobile",
	"google_cloud_run_v2_service_iam_member.mobile_public", "google_kms_key_ring.mailbox", "google_kms_crypto_key.mailbox_consumer", "google_project_iam_custom_role.mailbox_signer"}

// refuseMobileApply makes the installation root's apply fail wherever it would
// create the service, as an organisation policy does, until its answer is called.
func refuseMobileApply(t *testing.T, r *imagesRig) (lift func()) {
	t.Helper()
	path := filepath.Join(r.dir, "bin", "terraform")
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitN(string(old), "\n", 2)
	refuse := `if [ "$1" = apply ] && grep -q '"enable_mobile_service": *true' ` + infra.VarsFile + ` 2>/dev/null && ! grep -q mobile_service_held ` + infra.VarsFile +
		`; then echo 'Error: the organisation policy refuses allUsers' >&2; exit 1; fi` + "\n"
	if err := os.WriteFile(path, []byte(lines[0]+"\n"+refuse+lines[1]), 0o755); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.WriteFile(path, old, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// mobileOutputs is the installation root's answer once the service is deployed.
func mobileOutputs(t *testing.T, r *imagesRig) {
	t.Helper()
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service":     credentialsServiceOutput(),
		"intake":                  intakeServiceOutput(),
		"history_service_account": historyAccount,
		"history_job":             nil,
		"mobile_service_account":  mobileTestAccount,
	})}
	r.save(t)
}

func mobileRig(t *testing.T) *imagesRig {
	t.Helper()
	r := orchestratorRig(t)
	rewriteRigConfig(t, r, func(lc *localcfg.Config) { lc.Budget.FirebaseAPIKey = fpAPIKey })
	mobileOutputs(t, r)
	r.db.Set(mobilesession.EnabledPath, true)
	r.run.SetServiceImages(tf.MobileServiceName, r.credentialsRef())
	holdSigner(t, r)
	return r
}

func mobileUpdate(t *testing.T) string {
	t.Helper()
	out, errOut, err := executeStdin(t, "", "update", "--firebase-project", fpID)
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	return out + errOut
}

// The challenge key is drawn once, and a key a later release added survives.
func TestUpdateMobileKeepsTheDeploymentNode(t *testing.T) {
	r := mobileRig(t)
	mobileUpdate(t)
	node, _ := r.db.Value(mobileDeploymentPath).(map[string]any)
	key, _ := node["challenge_key"].(string)
	if _, err := mobileChallengeKey(key); err != nil {
		t.Fatalf("challenge key: %v", err)
	}
	r.db.Set(mobileDeploymentPath, map[string]any{"endpoint": "https://old.example.com", "api_key": fpAPIKey, "challenge_key": key,
		"signer_account": node["signer_account"], "later": "kept"})
	// An image behind again, so the stage runs.
	setCredentialsMember(t, r, "image", oldCredentialsRef(convergePrev))
	mobileUpdate(t)
	got, _ := r.db.Value(mobileDeploymentPath).(map[string]any)
	if got["challenge_key"] != key || got["later"] != "kept" || got["endpoint"] != mobileTestURL {
		t.Errorf("the second update left %v", got)
	}
}

// A service whose signer grant is missing gets it from its own step, and one
// that holds it applies no Firebase root for it.
func TestUpdateMobileAppliesTheMissingSignerGrant(t *testing.T) {
	for name, tc := range map[string]struct {
		managed []string
		want    bool
	}{
		"missing": {runIndexAddresses(), true},
		"held":    {append(runIndexAddresses(), mobileSignerAddress, mobileGrantAddress), false},
	} {
		t.Run(name, func(t *testing.T) {
			r := mobileRig(t)
			r.firebaseState(t)
			mayCreate(t, r.fbRig)
			r.fbPlan(t, nil, nil, tc.managed)
			r.script["plan@firebase"] = map[string]any{"exit": 2, "stdout": planJSON(t, planChange{
				"address": mobileGrantAddress, "type": "google_service_account_iam_member",
				"change": map[string]any{"actions": []string{"create"}, "before": nil, "after": map[string]any{}}})}
			r.save(t)
			out, errOut, err := executeStdin(t, "", "update")
			if err != nil {
				t.Fatalf("%v\n%s%s", err, out, errOut)
			}
			if got := strings.Contains(out, "granted the mobile service its signer") || slices.Contains(r.applies(t), "firebase"); got != tc.want {
				t.Fatalf("the grant was applied = %v, want %v\n%s%s", got, tc.want, out, errOut)
			}
			if tc.want && r.fbVars(t)["mobile_account"] != mobileTestAccount {
				t.Errorf("mobile_account = %v", r.fbVars(t)["mobile_account"])
			}
		})
	}
}

// Every installation gets the public service, with phones left off: one that never had
// it and one whose admin turned phones off under an older release. The second update
// changes nothing.
func TestUpdateStartsThePublicServiceWithPhonesOff(t *testing.T) {
	for name, off := range map[string]bool{"no recorded choice": false, "recorded off": true} {
		t.Run(name, func(t *testing.T) {
			r := mobileRig(t)
			r.db.Set(mobilesession.EnabledPath, nil)
			if off {
				recordMobileService(t, r, false)
			}
			out := mobileUpdate(t)
			first := r.tfvars(t)
			node, _ := r.db.Value(mobileDeploymentPath).(map[string]any)
			if !runsMobile(first) || node["serving"] != true || node["gcp_project"] != initProject || node["region"] != "us-east5" {
				t.Fatalf("the service was not started: %v\n%s", node, out)
			}
			if got := r.db.Value(mobilesession.EnabledPath); got != false {
				t.Fatalf("the switch is %v, want an explicit off", got)
			}

			mobileRunning(t, r, r.credentialsRef(), mobileWhole...)
			servePublicly(r)
			if out := mobileUpdate(t); !reflect.DeepEqual(r.tfvars(t), first) || !reflect.DeepEqual(r.db.Value(mobileDeploymentPath), any(node)) {
				t.Errorf("the second update moved something:\n%v\n%v\n%s", first, r.tfvars(t), out)
			}
			if got := r.db.Value(mobilesession.EnabledPath); got != false {
				t.Errorf("the second update turned phones to %v", got)
			}
		})
	}
}

// An installation at the previous release, phones never turned on, a run in flight:
// one plain update starts the service and admits no phone.
func TestUpdateFromThePreviousVersionKeepsPhonesOff(t *testing.T) {
	r := mobileConvergeRig(t)
	run := startRunInFlight(t, r)
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	if node, _ := r.db.Value(mobileDeploymentPath).(map[string]any); node["serving"] != true {
		t.Errorf("the deployment node is %v, want it serving", node)
	}
	if got := r.db.Value(mobilesession.EnabledPath); got != false {
		t.Errorf("the switch is %v, want an explicit off", got)
	}
	rec, err := run.store.ReadRecord(context.Background())
	if err != nil || rec.Status != runstore.StatusRunning {
		t.Errorf("the run in flight reads %+v, %v", rec, err)
	}
	run.laterWrites(t, r)
}

// signInDocument publishes a project config the CLI accepts, which the rig's own, with
// its local database, is not. edit may be nil.
func signInDocument(t *testing.T, r *imagesRig, edit func(*localcfg.Config)) {
	t.Helper()
	lc := *localConfigOf(t, r)
	budget := *lc.Budget
	budget.RTDBURL = "https://" + initProject + "-default-rtdb.firebaseio.com"
	budget.TokenSigner = "fugaro-token-signer@" + initProject + ".iam.gserviceaccount.com"
	lc.Budget = &budget
	lc.Build.ServiceAccount = ""
	lc.RegistryHost = "us-east5-docker.pkg.dev/" + initProject
	lc.CredentialsService = &localcfg.CredentialsService{URL: credentialsServiceURL}
	lc.Intake = &localcfg.IntakeService{URL: intakeServiceURL}
	if edit != nil {
		edit(&lc)
	}
	putProjectDocument(t, r, &lc)
}

// holdSigner is a Firebase root whose state has the service's signer and its grant.
func holdSigner(t *testing.T, r *imagesRig) {
	t.Helper()
	r.firebaseState(t)
	mayCreate(t, r.fbRig)
	r.fbPlan(t, nil, nil, append(runIndexAddresses(), mobileSignerAddress, mobileGrantAddress))
	r.save(t)
}

// loseSigner is a Firebase root without the service's signer, in a project whose IAM
// this account may not change.
func loseSigner(t *testing.T, r *imagesRig) {
	t.Helper()
	r.crm.SetHeldPermissions(fpID)
	r.fbPlan(t, nil, nil, runIndexAddresses())
}

func deploymentNode(r *imagesRig) map[string]any {
	node, _ := r.db.Value(mobileDeploymentPath).(map[string]any)
	return node
}

// What one update leaves for a computer is what `fugaro login` proves a project by: a
// person with a link signs in against it.
func TestLoginProvesTheNodeUpdateWrites(t *testing.T) {
	r := mobileRig(t)
	signInDocument(t, r, nil)
	holdSigner(t, r)
	out := mobileUpdate(t)
	node := deploymentNode(r)
	config, _ := node["config"].(string)
	services, _ := node["services"].([]any)
	if !reflect.DeepEqual(services, []any{credentialsServiceURL, intakeServiceURL}) || config == "" {
		t.Fatalf("the node is not complete: %v\n%s", node, out)
	}

	w := newLoginWorld(t)
	w.endpoint, _ = node["endpoint"].(string)
	w.project, w.gcp, w.config = initProjectName, initProject, config
	w.frontDoor = map[string]string{}
	for _, s := range services {
		w.frontDoor[s.(string)] = w.google.sign(t, map[string]any{
			"iss": "https://accounts.google.com", "aud": s, "email_verified": true,
			"email": computersession.OperatorAccountID + "@" + initProject + ".iam.gserviceaccount.com",
			"iat":   time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
		})
	}
	if out, errOut, err := execute(t, "login", loginLink(t, w.endpoint)); err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
}

// The computer's half of the node always comes from one document that names this
// service: an unusable one leaves what was there, and a moved address leaves none.
func TestTheDeploymentNodeStaysConsistent(t *testing.T) {
	r := mobileRig(t)
	e := rigEngine(t, r.initRig, &initOptions{door: updateDoor.name})
	e.lc.CredentialsService = &localcfg.CredentialsService{URL: credentialsServiceURL}
	db, err := e.r.ownMobileDatabase(t.Context(), e.lc)
	if err != nil {
		t.Fatal(err)
	}
	signInDocument(t, r, nil)
	if err := errors.Join(e.publishMobileDeployment(t.Context(), []byte(`{}`)), e.publishComputerDeployment(t.Context(), db)); err != nil {
		t.Fatal(err)
	}
	whole := deploymentNode(r)
	if whole["config"] == nil || whole["services"] == nil {
		t.Fatalf("the node is %v", whole)
	}

	signInDocument(t, r, func(lc *localcfg.Config) {
		lc.CredentialsService.URL = strings.Replace(credentialsServiceURL, "123456789012", "999999999999", 1)
	})
	if err := e.publishMobileDeployment(t.Context(), []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if err := e.publishComputerDeployment(t.Context(), db); err == nil || !strings.Contains(err.Error(), "does not name this installation's credentials service") {
		t.Errorf("err = %v", err)
	}
	if got := deploymentNode(r); !reflect.DeepEqual(got, whole) {
		t.Errorf("the node moved to %v", got)
	}

	r.db.Set(mobileDeploymentPath+"/endpoint", "https://old.example.com")
	if err := e.publishMobileDeployment(t.Context(), []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if got := deploymentNode(r); got["endpoint"] != mobileTestURL || got["config"] != nil || got["services"] != nil {
		t.Errorf("the new address stands beside the old document: %v", got)
	}
}

// A public service that cannot sign a computer in yet, because its own apply or its
// signer's grant fails, leaves a new operator their cloud access at every update.
func TestUpdateGrantsWhileNobodyCanSignIn(t *testing.T) {
	const admin, added = "user:root@example.com", "user:new@example.com"
	for name, tc := range map[string]struct {
		set  func(*testing.T, *imagesRig)
		says string
	}{
		"the service's apply fails": {func(t *testing.T, r *imagesRig) {
			holdSigner(t, r)
			refuseMobileApply(t, r)
		}, "mobile service not deployed"},
		"its signer is not granted": {loseSigner, "the mobile service cannot sign anyone in yet"},
		"its new revision never started": {func(t *testing.T, r *imagesRig) {
			holdSigner(t, r)
			mobileRunning(t, r, r.credentialsRef(), mobileWhole...)
			r.run.SetServiceImages(tf.MobileServiceName, oldCredentialsRef(convergePrev))
		}, "the new one did not start"},
		"its revision cannot be read": {func(t *testing.T, r *imagesRig) {
			holdSigner(t, r)
			r.run.SetServiceImages(tf.MobileServiceName)
		}, "Cloud Run has no service"},
	} {
		t.Run(name, func(t *testing.T) {
			r := mobileRig(t)
			r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
				"credentials_service": credentialsServiceOutput(), "intake": intakeServiceOutput(), "mobile_service_account": mobileTestAccount,
				"history_service_account": historyAccount, "history_job": nil, "launchers": []string{admin}, "operators": []string{admin},
			})}
			mobileRunning(t, r, oldCredentialsRef(convergePrev), mobileWhole...)
			servePublicly(r)
			signInDocument(t, r, nil)
			r.db.Set(mobileDeploymentPath, map[string]any{"endpoint": mobileTestURL, "api_key": fpAPIKey, "serving": true,
				"signer_account": "fugaro-device-signer@" + initProject + ".iam.gserviceaccount.com"})
			r.db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(admin, accesslib.RoleAdmin), projectGrant(added, accesslib.RoleOperator)))
			tc.set(t, r)
			for i := range 3 {
				out := mobileUpdate(t)
				if !strings.Contains(out, tc.says) {
					t.Fatalf("update %d does not say %q:\n%s", i+1, tc.says, out)
				}
				if got := members(r.tfvars(t)["launchers"]); !slices.Contains(got, added) {
					t.Errorf("update %d grants %v, want %s too:\n%s", i+1, got, added, out)
				}
				if node := deploymentNode(r); node["config"] != nil || node["services"] != nil {
					t.Errorf("update %d says a computer can sign in: %v", i+1, node)
				}
			}
		})
	}
}

// A revision that never started is tried once more by each update, until it serves; from
// then on an update plans nothing of it.
func TestUpdateTriesARevisionThatNeverStartedAgain(t *testing.T) {
	r := mobileRig(t)
	signInDocument(t, r, nil)
	holdSigner(t, r)
	servePublicly(r)
	mobileRunning(t, r, r.credentialsRef(), mobileWhole...)
	r.run.SetServiceImages(tf.MobileServiceName, oldCredentialsRef(convergePrev))
	attempt := func() any {
		config, _ := r.tfvars(t)["mobile_service_config"].(map[string]any)
		return config["attempt"]
	}
	for _, want := range []float64{1, 2} {
		applies := r.captureApplies(t)
		out := mobileUpdate(t)
		tries := map[any]bool{}
		for _, doc := range capturedApplies(t, applies, "installation") {
			config, _ := doc["mobile_service_config"].(map[string]any)
			tries[config["attempt"]] = true
		}
		if attempt() != want || !tries[want] || tries[want+1] || !strings.Contains(out, "the new one did not start") {
			t.Fatalf("attempt %v, applied %v, want %v:\n%s", attempt(), tries, want, out)
		}
		if node := deploymentNode(r); node["config"] != nil || node["services"] != nil {
			t.Errorf("a computer is said to sign in: %v", node)
		}
		mobileRunningAsWritten(t, r, fmt.Sprint(want))
	}

	// The try itself fails: the tfvars go back, the state keeps it, and the next update
	// counts on from the state.
	lift := refuseMobileApply(t, r)
	path := filepath.Join(r.dir, "bin", "terraform")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b = bytes.Replace(b, []byte("! grep -q mobile_service_held"), []byte(`grep -q '"attempt": *3'`), 1)
	if err := os.WriteFile(path, b, 0o755); err != nil {
		t.Fatal(err)
	}
	if out := mobileUpdate(t); attempt() != float64(2) || !strings.Contains(out, "mobile service not deployed: the organisation policy") {
		t.Fatalf("attempt %v after a failed try:\n%s", attempt(), out)
	}
	lift()
	mobileRunningAsWritten(t, r, "3")
	if out := mobileUpdate(t); attempt() != float64(4) {
		t.Fatalf("attempt %v, want 4:\n%s", attempt(), out)
	}
	mobileRunningAsWritten(t, r, "4")

	r.run.SetServiceImages(tf.MobileServiceName, r.credentialsRef())
	for range 2 {
		out := mobileUpdate(t)
		if attempt() != float64(4) || strings.Contains(out, "deployed the mobile service") {
			t.Errorf("a service that serves was moved to attempt %v:\n%s", attempt(), out)
		}
		if node := deploymentNode(r); node["config"] == nil || node["services"] == nil {
			t.Errorf("a computer cannot sign in: %v\n%s", node, out)
		}
	}
}

// What Cloud Run does not say for certain moves no revision.
func TestUpdateTriesNothingAgainOnADoubt(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(*imagesRig)
		says string
	}{
		"split traffic": {func(r *imagesRig) {
			r.run.SetServiceImages(tf.MobileServiceName, oldCredentialsRef(convergePrev), r.credentialsRef())
		}, "its traffic is split between images"},
		"a failed read": {func(r *imagesRig) {
			r.run.FailServiceOf = map[string]int{tf.MobileServiceName: http.StatusForbidden}
		}, "fugaro login may not work yet: the read of the public service failed"},
	} {
		t.Run(name, func(t *testing.T) {
			r := mobileRig(t)
			signInDocument(t, r, nil)
			holdSigner(t, r)
			servePublicly(r)
			mobileUpdate(t)
			mobileRunningAsWritten(t, r, "")
			r.db.Set(mobileDeploymentPath+"/config", nil)
			r.db.Set(mobileDeploymentPath+"/services", nil)
			tc.set(r)
			out := mobileUpdate(t)
			config, _ := r.tfvars(t)["mobile_service_config"].(map[string]any)
			if config["attempt"] != nil || strings.Contains(out, "deployed the mobile service") || !strings.Contains(out, tc.says) {
				t.Errorf("attempt %v, want none and %q:\n%s", config["attempt"], tc.says, out)
			}
			if node := deploymentNode(r); node["config"] != nil || node["services"] != nil {
				t.Errorf("a computer is said to sign in: %v", node)
			}
		})
	}
}

// A signer's grant that is lost takes nothing from computers already signed in, and a new
// operator gets cloud access until an update has the grant again.
func TestUpdateGrantsWhileTheSignerIsUnproven(t *testing.T) {
	const admin, added = "user:root@example.com", "user:new@example.com"
	r := mobileRig(t)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(), "intake": intakeServiceOutput(), "mobile_service_account": mobileTestAccount,
		"history_service_account": historyAccount, "history_job": nil, "launchers": []string{admin}, "operators": []string{admin},
	})}
	mobileRunning(t, r, r.credentialsRef(), mobileWhole...)
	servePublicly(r)
	signInDocument(t, r, nil)
	r.db.Set(mobileDeploymentPath, map[string]any{"endpoint": mobileTestURL, "api_key": fpAPIKey, "serving": true, "config": "project: aurora",
		"services": []any{credentialsServiceURL}, "signer_account": "fugaro-device-signer@" + initProject + ".iam.gserviceaccount.com"})
	r.db.Set(accesslib.PathNode, accessNodeDoc(projectGrant(admin, accesslib.RoleAdmin), projectGrant(added, accesslib.RoleOperator)))
	r.save(t)

	loseSigner(t, r)
	mobileUpdate(t)
	out := mobileUpdate(t)
	if got := members(r.tfvars(t)["launchers"]); !slices.Contains(got, added) {
		t.Errorf("the second update grants %v, want %s too:\n%s", got, added, out)
	}
	if node := deploymentNode(r); node["config"] == nil || node["services"] == nil || node[mobileSignerUnproven] != true {
		t.Errorf("the node is %v", node)
	}

	holdSigner(t, r)
	out = mobileUpdate(t)
	if node := deploymentNode(r); node["config"] == nil || node[mobileSignerUnproven] != nil {
		t.Errorf("the grant is back and the node is %v\n%s", node, out)
	}
}

// putProjectDocument publishes lc as the project config of the rig's runs bucket.
func putProjectDocument(t *testing.T, r *imagesRig, lc *localcfg.Config) {
	t.Helper()
	if err := r.gcs.Bucket(t, initRunsBucket).Put(t.Context(), infra.ProjectConfigObject, projectDocOf(t, lc), "application/yaml"); err != nil {
		t.Fatal(err)
	}
}

// A revision that changed only settings and never started leaves the earlier one, of
// the same image, serving.
func TestUpdateTriesFailedSettingsAgain(t *testing.T) {
	r := mobileRig(t)
	signInDocument(t, r, nil)
	holdSigner(t, r)
	servePublicly(r)
	mobileRunningAsWritten(t, r, "")
	r.run.SetServiceImages(tf.MobileServiceName, r.credentialsRef())
	r.run.StalledServiceOf = map[string]bool{tf.MobileServiceName: true}
	attempt := func() any {
		config, _ := r.tfvars(t)["mobile_service_config"].(map[string]any)
		return config["attempt"]
	}
	for _, want := range []float64{1, 2} {
		if out := mobileUpdate(t); attempt() != want || !strings.Contains(out, "still runs its earlier settings") {
			t.Fatalf("attempt %v, want %v:\n%s", attempt(), want, out)
		}
		mobileRunningAsWritten(t, r, fmt.Sprint(want))
	}
	r.run.StalledServiceOf = nil
	if out := mobileUpdate(t); attempt() != float64(2) || strings.Contains(out, "earlier settings") {
		t.Errorf("attempt %v once it serves:\n%s", attempt(), out)
	}
}

func TestPublicRefusedIsTheMemberPolicyAlone(t *testing.T) {
	for text, want := range map[string]bool{
		"One or more users named in the policy do not belong to a\n│ permitted customer.": true,
		"violates constraint constraints/iam.managed.allowedPolicyMembers":                true,
		"Organization Policy: constraints/gcp.resourceLocations violated":                 false,
	} {
		if got := publicRefused(errors.New(text)); got != want {
			t.Errorf("%q = %v, want %v", text, got, want)
		}
	}
}

// An organisation policy that refuses the public binding costs one short line, and the
// next update tries again.
func TestUpdateSaysAPolicyRefusesTheService(t *testing.T) {
	r := mobileRig(t)
	refuseMobileApply(t, r)
	path := filepath.Join(r.dir, "bin", "terraform")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b = bytes.Replace(b, []byte("the organisation policy refuses allUsers"), []byte("googleapi: Error 400: One or more users named in the policy do not belong to a\n│ permitted customer."), 1)
	if err := os.WriteFile(path, b, 0o755); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		out := mobileUpdate(t)
		if !strings.Contains(out, "policy refuses the public sign-in service") {
			t.Fatalf("the run does not say so:\n%s", out)
		}
		if node, _ := r.db.Value(mobileDeploymentPath).(map[string]any); node["serving"] != false {
			t.Errorf("the node says the service runs: %v", node)
		}
	}
}

// A switched-on service that cannot start costs a warning and its own apply.
func TestUpdateMobileSaysWhyItWasNotDeployed(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*testing.T, *imagesRig)
		says string
	}{
		"no API key recorded": {func(t *testing.T, r *imagesRig) {
			rewriteRigConfig(t, r, func(lc *localcfg.Config) { lc.Budget.FirebaseAPIKey = "" })
			// Another database's root, which completes nothing.
			r.script["output@firebase"] = map[string]any{"stdout": strings.ReplaceAll(r.firebaseOutputs(t), r.db.URL, "http://127.0.0.1:1")}
			r.save(t)
		}, "the project config records no budget.firebase_api_key"},
		"a node that cannot be written": {func(t *testing.T, r *imagesRig) { r.db.Deny(mobileDeploymentPath) }, "its deployment node was not published"},
		"a database that is not this installation's": {func(t *testing.T, r *imagesRig) {
			r.db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": "borealis", "gcp_project": "proj-9999", "version": 1})
			recordMobileService(t, r, true)
		}, "the phone-access switch could not be read"},
	} {
		t.Run(name, func(t *testing.T) {
			r := mobileRig(t)
			tc.edit(t, r)
			applies := r.captureApplies(t)
			out, errOut, err := executeStdin(t, "", "update")
			if err != nil {
				t.Fatalf("%v\n%s%s", err, out, errOut)
			}
			if !strings.Contains(out+errOut, "the mobile service was ") || !strings.Contains(out+errOut, tc.says) {
				t.Errorf("the run does not say %q:\n%s%s", tc.says, out, errOut)
			}
			for _, doc := range capturedApplies(t, applies, "installation") {
				if runsMobile(doc) {
					t.Error("an apply ran with the service switched on")
				}
			}
			if r.db.Value(mobileDeploymentPath) != nil || r.db.Value(mailbox.ConsumerKeyNodePath) != nil {
				t.Error("a node was published for a service nobody deployed")
			}
		})
	}
}

// A config an older release left without a field the public service starts from is
// completed and recorded by the one update, before any job's environment is written.
func TestUpdateCompletesAnOlderConfigForTheMobileService(t *testing.T) {
	for name, edit := range map[string]func(*localcfg.Config){
		"no web API key":      func(lc *localcfg.Config) { lc.Budget.FirebaseAPIKey = "" },
		"no Firebase project": func(lc *localcfg.Config) { lc.Budget.FirebaseProject = "" },
		"the database's address alone": func(lc *localcfg.Config) {
			lc.Budget.FirebaseProject, lc.Budget.FirebaseAPIKey, lc.Budget.TokenSigner = "", "", ""
		},
		"no database address":    func(lc *localcfg.Config) { lc.Budget.RTDBURL = "" },
		"no credentials service": func(lc *localcfg.Config) { lc.CredentialsService = nil },
	} {
		t.Run(name, func(t *testing.T) {
			r := mobileRig(t)
			holdSigner(t, r)
			signInDocument(t, r, nil)
			rewriteRigConfig(t, r, edit)
			var first map[string]any
			for i := range 2 {
				out, errOut, err := executeStdin(t, "", "update")
				if err != nil {
					t.Fatalf("%v\n%s%s", err, out, errOut)
				}
				if all := out + errOut; strings.Contains(all, "⚠ Deploying the mobile service") || strings.Contains(all, "the mobile service was") {
					t.Fatalf("update %d left the service out:\n%s", i+1, all)
				}
				lc := localConfigOf(t, r)
				if b := lc.Budget; b.FirebaseAPIKey != fpAPIKey || b.FirebaseProject != fpID || b.RTDBURL != r.db.URL ||
					lc.CredentialsService == nil || lc.CredentialsService.URL != credentialsServiceURL {
					t.Errorf("update %d recorded %+v and %+v", i+1, b, lc.CredentialsService)
				}
				node := deploymentNode(r)
				if node["api_key"] != fpAPIKey || node["endpoint"] != mobileTestURL || node["config"] == nil ||
					node["signer_account"] != "fugaro-device-signer@"+fpID+".iam.gserviceaccount.com" {
					t.Errorf("update %d left the node %v", i+1, node)
				}
				if i == 0 {
					first = r.tfvars(t)
				} else if !reflect.DeepEqual(r.tfvars(t), first) {
					t.Errorf("the second update moved the tfvars:\n%v\n%v", first, r.tfvars(t))
				}
			}
		})
	}
}

// A config that moves under the update keeps both the other edit and the fill.
func TestUpdateCompletesAConfigThatMoves(t *testing.T) {
	r := mobileRig(t)
	holdSigner(t, r)
	signInDocument(t, r, nil)
	rewriteRigConfig(t, r, func(lc *localcfg.Config) { lc.Budget.FirebaseAPIKey = "" })
	moved := false
	serve := r.gcs.Config.Handler
	r.gcs.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.URL.Query().Get("prefix"), infra.StatePrefixFirebase) {
			moved = true
			data, err := os.ReadFile(r.cfg)
			if err == nil {
				err = os.WriteFile(r.cfg, append(data, "\n# moved\n"...), 0o600)
			}
			if err != nil {
				t.Error(err)
			}
		}
		serve.ServeHTTP(w, req)
	})
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if !moved {
		t.Fatal("the config never moved")
	}
	if got := localConfigOf(t, r).Budget.FirebaseAPIKey; got != fpAPIKey {
		t.Errorf("the config holds the key %q", got)
	}
	if deploymentNode(r)["api_key"] != fpAPIKey {
		t.Errorf("the service was left out:\n%s%s", out, errOut)
	}
}

// Another database's Firebase root completes nothing: the key would sign phones in there.
func TestUpdateTakesNoKeyOfAnotherDatabase(t *testing.T) {
	r := mobileRig(t)
	holdSigner(t, r)
	rewriteRigConfig(t, r, func(lc *localcfg.Config) { lc.Budget.FirebaseAPIKey = "" })
	outputs := strings.ReplaceAll(r.firebaseOutputs(t), r.db.URL, "http://127.0.0.1:1")
	r.script["output@firebase"] = map[string]any{"stdout": outputs}
	r.save(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if got := localConfigOf(t, r).Budget; got.FirebaseAPIKey != "" || got.RTDBURL != r.db.URL {
		t.Errorf("the config took %+v", got)
	}
	if !strings.Contains(out+errOut, "the project config records no budget.firebase_api_key") {
		t.Errorf("the run does not say what is missing:\n%s%s", out, errOut)
	}
}

// The image a service would run must be this release's: an earlier one has no
// mobile mode. A fresh setup's step reads the database block its own later stage
// wrote to the file, so it gets as far.
func TestUpdateMobileWaitsForThisReleasesImage(t *testing.T) {
	for _, door := range []string{updateDoor.name, setupDoor.name} {
		t.Run(door, func(t *testing.T) {
			r := mobileRig(t)
			e := rigEngine(t, r.initRig, &initOptions{door: door})
			if door == setupDoor.name {
				stale := *e.lc
				stale.Budget = nil
				e.lc = &stale
			}
			e.deployMobileService(t.Context())
			if got := strings.Join(e.r.res.Warnings, "\n"); !strings.Contains(got, "still runs an earlier release") {
				t.Errorf("warnings: %q", got)
			}
			if r.db.Value(mobileDeploymentPath) != nil {
				t.Error("the node was published beside an earlier release's image")
			}
		})
	}
}

// One failure of the service's apply stops neither this update nor the next,
// and the update after the cause is gone deploys it.
func TestUpdateMobileFailureCostsOnlyTheService(t *testing.T) {
	r := mobileRig(t)
	lift := refuseMobileApply(t, r)
	applies := r.captureApplies(t)

	for i := range 2 {
		if i == 1 {
			// What the first left: the account, the key, and a service that never
			// got healthy.
			mobileState(t, r, "google_cloud_run_v2_service.mobile", "google_service_account.mobile", "google_kms_key_ring.mailbox",
				"google_kms_crypto_key.mailbox_consumer", "google_cloud_run_v2_service.mobile")
			setCredentialsMember(t, r, "image", oldCredentialsRef(convergePrev))
		}
		out := mobileUpdate(t)
		if !strings.Contains(out, "mobile service not deployed: the organisation policy refuses allUsers") {
			t.Fatalf("update %d does not say why:\n%s", i+1, out)
		}
		if !strings.Contains(out, "credentials service updated") {
			t.Errorf("update %d did not move the credentials service:\n%s", i+1, out)
		}
		if r.db.Value(mailbox.ConsumerKeyNodePath) != nil {
			t.Error("the reply key was published with no service deployed")
		}
		if runsMobile(r.tfvars(t)) {
			t.Fatal("this machine records a service that was not deployed")
		}
	}
	var held []any
	for _, doc := range capturedApplies(t, applies, "installation") {
		if h, ok := doc["mobile_service_held"].([]any); ok && len(h) > len(held) {
			held = h
		}
	}
	// The key is the resident orchestrator's here, whose own block keeps it.
	if !slices.Equal(held, []any{"account"}) {
		t.Errorf("the second update held %v, want the account and not the unhealthy service", held)
	}

	lift()
	out := mobileUpdate(t)
	doc := r.tfvars(t)
	if _, still := doc["mobile_service_held"]; still || doc["mobile_service_config"] == nil || !strings.Contains(out, "deployed the mobile service") {
		t.Fatalf("the third update did not deploy the service: %v\n%s", doc["mobile_service_held"], out)
	}
	mobileState(t, r, "", mobileWhole...)
	servePublicly(r)
	out = mobileUpdate(t)
	if got := r.tfvars(t); !reflect.DeepEqual(got, doc) || strings.Contains(out, "(the mobile service)") {
		t.Errorf("an update with nothing to change moved the service:\n%v\n%v\n%s", doc, got, out)
	}
}

// The images, the rules and the policy of an installation a release behind all
// move in the update whose mobile apply is refused.
func TestUpdateMobileFailureStopsNoOtherStage(t *testing.T) {
	r := mobileConvergeRig(t)
	r.db.Set(mobilesession.EnabledPath, true)
	refuseMobileApply(t, r.imagesRig)
	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	if !strings.Contains(out, "the organisation policy refuses allUsers") {
		t.Errorf("the run does not say why the service is missing:\n%s", out)
	}
}

// One update deploys the credentials service, learns its address and deploys the
// mobile service beside it.
func TestUpdateMobileInTheRunThatFirstDeploysTheCredentialsService(t *testing.T) {
	r := credentialsRig(t)
	rewriteRigConfig(t, r, func(lc *localcfg.Config) { lc.Budget.FirebaseAPIKey = fpAPIKey })
	r.db.Set(budget.PathMark, map[string]any{"managed_by": "fugaro", "project": initProjectName, "gcp_project": initProject, "version": 1})
	r.setPlanAt(t, "installation", append(installationCredentialsPlan("create", r.credentialsRef()), goldenMobileRows(t, r.credentialsRef())...)...)
	if err := os.MkdirAll(r.root(), 0o700); err != nil {
		t.Fatal(err)
	}
	r.db.Set(mobilesession.EnabledPath, true)
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"history_service_account": historyAccount, "history_job": nil})}
	r.save(t)
	resolve := resolvePinnedBase
	resolvePinnedBase = func(ctx context.Context, source, kind, version string) (string, error) {
		if kind == credentialsKind {
			mobileOutputs(t, r)
		}
		return resolve(ctx, source, kind, version)
	}
	t.Cleanup(func() { resolvePinnedBase = resolve })
	holdSigner(t, r)
	applies := r.captureApplies(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	own := 0
	for _, doc := range capturedApplies(t, applies, "installation") {
		if runsMobile(doc) {
			own++
			if doc["credentials_service"] == nil {
				t.Error("the mobile service was applied before the credentials service")
			}
		}
	}
	if own != 1 || mobileDeploymentOf(t, r).Endpoint != mobileTestURL {
		t.Errorf("%d applies of its own, want 1; node %+v\n%s%s", own, mobileDeploymentOf(t, r), out, errOut)
	}
}

// Another machine's update moves a deployed service in the service's own apply,
// though its tfvars record nothing about it.
func TestUpdateMobileFromAnotherMachine(t *testing.T) {
	r := mobileRig(t)
	mobileUpdate(t)
	config, _ := json.Marshal(map[string]any{"image": "old", "firebase_project": fpID, "rtdb_url": r.db.URL, "url": credentialsServiceURL, "job_accounts": []any{}})
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"credentials_service": credentialsServiceOutput(), "intake": intakeServiceOutput(), "history_service_account": historyAccount,
		"history_job": nil, "mobile_service_account": mobileTestAccount, "mobile_service_config": json.RawMessage(config),
	})}
	mobileState(t, r, "", mobileWhole...)
	if err := os.Remove(filepath.Join(r.root(), infra.VarsFile)); err != nil {
		t.Fatal(err)
	}
	applies := r.captureApplies(t)
	out := mobileUpdate(t)
	ran := capturedApplies(t, applies, "installation")
	if len(ran) == 0 {
		t.Fatalf("no apply:\n%s", out)
	}
	own := 0
	for _, doc := range ran {
		switch c, _ := doc["mobile_service_config"].(map[string]any); c["image"] {
		case r.credentialsRef():
			own++
		case "old":
		default:
			t.Errorf("an apply ran the service with %v", c)
		}
	}
	if own != 1 {
		t.Errorf("%d applies of its own, want 1\n%s", own, out)
	}
}

// An agent's session on a project that is not managed deploys nothing, publishes
// no key and destroys none; on a managed one it still destroys none.
func TestUpdateMobileTailStepsInAnAgentSession(t *testing.T) {
	r := mobileRig(t)
	keys := orphanedMACKey(t, r)
	mobileUpdate(t)
	if len(keys.Keys) != 0 {
		t.Fatal("the rig's key is not one the owner's update retires")
	}
	keys = orphanedMACKey(t, r)
	t.Setenv("CLAUDECODE", "1")
	out, errOut, _ := executeStdin(t, "", "update")
	if !strings.Contains(out+errOut, macSweepStep) {
		t.Fatalf("the session's update never reached the sweep:\n%s%s", out, errOut)
	}
	if len(keys.Keys) != 1 {
		t.Error("an agent's session on a managed project destroyed a phone's key")
	}
	e := rigEngine(t, r.initRig, &initOptions{door: updateDoor.name})
	if !e.mobileTailHeld() {
		t.Error("an agent's session on an unmanaged project runs the phone steps")
	}
}

// orphanedMACKey gives the installation one key no device node names.
func orphanedMACKey(t *testing.T, r *imagesRig) *keychain.Fake {
	t.Helper()
	keys := &keychain.Fake{}
	prev := pairKeychain
	pairKeychain = func() keychain.Store { return keys }
	t.Cleanup(func() { pairKeychain = prev })
	item, err := keychain.ParseItem("aurora-gone", initProjectName)
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.Put(context.Background(), item, keychain.NewKey([]byte("k"))); err != nil {
		t.Fatal(err)
	}
	rewriteRigConfig(t, r, func(lc *localcfg.Config) {
		lc.Mailbox = &localcfg.Mailbox{KeychainItem: map[string]string{pairDevB: "aurora-gone"}}
	})
	return keys
}

// The update retires the MAC key of a uid with no device node, and a phone
// paired the old way keeps the one it verifies with.
func TestUpdateMobileSweepsOrphanedMACKeys(t *testing.T) {
	const live, gone = pairDevA, pairDevB
	r := mobileRig(t)
	keys := &keychain.Fake{}
	prev := pairKeychain
	pairKeychain = func() keychain.Store { return keys }
	t.Cleanup(func() { pairKeychain = prev })
	items := map[string]string{live: "aurora-live", gone: "aurora-gone"}
	for _, name := range items {
		item, err := keychain.ParseItem(name, initProjectName)
		if err != nil {
			t.Fatal(err)
		}
		if err := keys.Put(context.Background(), item, keychain.NewKey([]byte("k"))); err != nil {
			t.Fatal(err)
		}
	}
	rewriteRigConfig(t, r, func(lc *localcfg.Config) { lc.Mailbox = &localcfg.Mailbox{KeychainItem: items} })
	r.db.Set(rules.PathDevices+"/"+live, map[string]any{"name": "Pixel", "email": "a@example.com", "role": "admin", "paired_at": "2026-10-01T00:00:00Z"})

	out := mobileUpdate(t)

	if _, ok := keys.Keys["aurora-live"]; !ok {
		t.Errorf("the update deleted a paired phone's key:\n%s", out)
	}
	if _, ok := keys.Keys["aurora-gone"]; ok {
		t.Errorf("the key of a phone no node names is still here:\n%s", out)
	}
	if mb := localConfigOf(t, r).Mailbox; mb == nil || len(mb.KeychainItem) != 1 || mb.KeychainItem[live] == "" {
		t.Errorf("the config's mailbox block is %+v", mb)
	}
}

func TestUpdateMobileReadsTheConsumerKeyFromPEM(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	encode := func(k any) string {
		der, err := x509.MarshalPKIXPublicKey(k)
		if err != nil {
			t.Fatal(err)
		}
		return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	}
	if got, err := consumerKeyFromPEM(encode(pub)); err != nil || !bytes.Equal(got, pub) {
		t.Errorf("got %x, %v", got, err)
	}
	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string]string{"another algorithm": encode(&ec.PublicKey), "no PEM": "x"} {
		if _, err := consumerKeyFromPEM(in); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// A setup that stops before it wrote a config still reports, whatever step it stopped at.
func TestMobileStepsStayOutOfARunWithNoConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("version: 1\nprovider: gcp\ngcp_project: proj-1234\nregion: us-central1\nbudget:\n  firebase_project: proj-1234\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &initEngine{r: &initRun{o: &initOptions{}, w: io.Discard}, path: path}
	e.deployMobileService(t.Context())
	e.retireOrphanedMACKeys(t.Context())
	if !e.mobileTailHeld() {
		t.Error("the steps run with no config")
	}
}
