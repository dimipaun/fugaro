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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox"
	"github.com/dimipaun/fugaro/internal/mailbox/keychain"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const (
	mobileTestAccount = "fugaro-mobile@" + initProject + ".iam.gserviceaccount.com"
	mobileTestGrant   = "module.firebase.google_service_account_iam_member.mobile_token_minter[0]"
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
		if a == "module.installation.google_cloud_run_v2_service.mobile[0]" {
			after := rc["change"].(map[string]any)["after"].(map[string]any)
			after["template"].([]any)[0].(map[string]any)["containers"].([]any)[0].(map[string]any)["image"] = image
		}
		if strings.Contains(a, "mailbox") || strings.Contains(a, ".mobile") {
			rows = append(rows, rc)
		}
	}
	if len(rows) != 7 {
		t.Fatalf("the golden plan holds %d mobile rows, want 7", len(rows))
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
		"mobile_service_account": mobileTestAccount,
	})}
	r.save(t)
	return r
}

func mobileDeploymentOf(t *testing.T, r *convergeRig) mobileDeployment {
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
	run := startRunInFlight(t, r)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if on := r.tfvars(t)[infra.MobileServiceKey]; on != true {
		t.Fatalf("%s = %v after the update, want true:\n%s", infra.MobileServiceKey, on, out)
	}
	d := mobileDeploymentOf(t, r)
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

// The Firebase root is handed the account the installation root created.
func TestUpdateMobileHandsTheAccountToTheFirebaseRoot(t *testing.T) {
	r := mobileRig(t)
	mobileUpdate(t)
	if got := r.fbVars(t)["mobile_account"]; got != mobileTestAccount {
		t.Errorf("mobile_account = %v, want %s", got, mobileTestAccount)
	}
}

// A converged installation whose Firebase state lacks the grant is not
// converged: a plain update applies that root, and only then.
func TestUpdateMobileAppliesTheMissingSignerGrant(t *testing.T) {
	screenOnly(t)
	for _, tc := range []struct {
		name    string
		managed []string
		want    bool
	}{
		{"missing", runIndexAddresses(), true},
		{"held", append(runIndexAddresses(), mobileTestGrant), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := alwaysRig(t)
			convergedFirebase(t, r)
			mayCreate(t, r)
			r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
				"mobile_service_account": mobileTestAccount, "history_service_account": historyAccount, "history_job": nil,
			})}
			r.fbPlan(t, nil, nil, tc.managed)
			r.script["plan@firebase"] = map[string]any{"exit": 2, "stdout": planJSON(t, planChange{
				"address": mobileTestGrant, "type": "google_service_account_iam_member",
				"change": map[string]any{"actions": []string{"create"}, "before": nil, "after": map[string]any{}}})}
			r.save(t)
			fakeTerminal(t)
			out, err := updateRun(t, r.initRig, "update")
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if got := slices.Contains(r.applies(t), "firebase"); got != tc.want {
				t.Errorf("the Firebase root applied = %v, want %v\n%s", got, tc.want, out)
			}
			if tc.want && !strings.Contains(out, "mobile service lacks the grant") {
				t.Errorf("the run does not name the missing grant:\n%s", out)
			}
		})
	}
}

// The switch stays off where the service could not start, and a recorded off is
// the owner's.
func TestUpdateMobileLeavesTheSwitchOff(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*testing.T, *imagesRig)
		want any
		says string
	}{
		"the owner's own off": {func(t *testing.T, r *imagesRig) {
			b, err := os.ReadFile(filepath.Join(r.root(), infra.VarsFile))
			if err != nil {
				t.Fatal(err)
			}
			b = bytes.Replace(b, []byte("{"), []byte(`{"enable_mobile_service": false,`), 1)
			if err := os.WriteFile(filepath.Join(r.root(), infra.VarsFile), b, 0o600); err != nil {
				t.Fatal(err)
			}
		}, false, ""},
		"no API key recorded": {func(t *testing.T, r *imagesRig) {
			rewriteRigConfig(t, r, func(lc *localcfg.Config) { lc.Budget.FirebaseAPIKey = "" })
		}, nil, "the mobile service is left off: the project config records no budget.firebase_api_key"},
		"a node that cannot be written": {func(t *testing.T, r *imagesRig) {
			r.db.Deny(mobileDeploymentPath)
		}, nil, "deployment node was not published"},
	} {
		t.Run(name, func(t *testing.T) {
			r := mobileRig(t)
			tc.edit(t, r)
			out, errOut, err := executeStdin(t, "", "update")
			if err != nil {
				t.Fatalf("%v\n%s%s", err, out, errOut)
			}
			if got := r.tfvars(t)[infra.MobileServiceKey]; got != tc.want {
				t.Errorf("%s = %v, want %v\n%s", infra.MobileServiceKey, got, tc.want, out)
			}
			if r.db.Value(mobileDeploymentPath) != nil {
				t.Error("a deployment node was published for a service that is off")
			}
			if !strings.Contains(out+errOut, tc.says) {
				t.Errorf("the run does not say %q:\n%s%s", tc.says, out, errOut)
			}
		})
	}
}

// A run that never applies the switch takes it back out of the tfvars.
func TestUpdateMobileTakesTheSwitchBackWhenNothingWasApplied(t *testing.T) {
	r := mobileRig(t)
	r.script["plan@installation"] = []map[string]any{{"exit": 2}, {"exit": 2}, {"exit": 2},
		{"exit": 1, "stderr": "Error: the installation root's plan failed"}, {"exit": 2}}
	r.save(t)
	out, errOut, err := executeStdin(t, "", "update", "--firebase-project", fpID)
	if err == nil || stoppedStage(out) != initflow.CredentialsService {
		t.Fatalf("stopped at %q, %v\n%s%s", stoppedStage(out), err, out, errOut)
	}
	if v, ok := r.tfvars(t)[infra.MobileServiceKey]; ok {
		t.Errorf("the tfvars keep %s = %v", infra.MobileServiceKey, v)
	}
	mobileUpdate(t)
	if v := r.tfvars(t)[infra.MobileServiceKey]; v != true {
		t.Errorf("the next update left %s = %v", infra.MobileServiceKey, v)
	}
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

// The service waits out a database grant that IAM has not caught up with, since
// the apply that creates it grants it moments before.
func TestUpdateMobileServiceWaitsForItsGrant(t *testing.T) {
	wait, poll := mobileGrantWait, mobileGrantPoll
	mobileGrantWait, mobileGrantPoll = 5*time.Second, time.Millisecond
	t.Cleanup(func() { mobileGrantWait, mobileGrantPoll = wait, poll })
	f := gcpfake.NewRTDB(t)
	f.Set(mobileDeploymentPath, map[string]any{"endpoint": mobileTestURL, "api_key": fpAPIKey, "signer_account": "s@p.iam.gserviceaccount.com"})
	db, err := newBudgetClient(context.Background(), f.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	f.DenyRead(mobileDeploymentPath)
	time.AfterFunc(50*time.Millisecond, func() { f.DenyRead("") })
	if d, err := mobileDeploymentRead(context.Background(), db); err != nil || d.Endpoint != mobileTestURL {
		t.Errorf("got %+v, %v", d, err)
	}
	mobileGrantWait = 0
	f.DenyRead(mobileDeploymentPath)
	if _, err := mobileDeploymentRead(context.Background(), db); !errors.Is(err, rtdb.ErrPermission) {
		t.Errorf("a grant that never comes answered %v", err)
	}
}
