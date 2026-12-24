package cli

//fugaro:labels setup

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// The adopted project's APIs are off until the stage enables them, so the
// footprint read and the label write bill the credentials' own project.
func TestAdoptionReadsNameNoQuotaProject(t *testing.T) {
	r := newInitRig(t)
	e := rigEngine(t, r, &initOptions{door: setupDoor.name})
	c, err := (&projectStage{e: e, id: e.lc.GCPProject}).initClients(t.Context())
	if err != nil || c.QuotaProject != "" {
		t.Fatalf("quota project %q (%v)", c.QuotaProject, err)
	}
}

// A first setup whose apply failed left no local config: the rerun resumes it
// until the installation has converged once.
func TestSetupResumesAnUnfinishedInstallWithNoLocalConfig(t *testing.T) {
	r := forgetRig(t)
	e := rigEngine(t, r, &initOptions{door: setupDoor.name})
	if err := e.setupCloud(t.Context()); err != nil {
		t.Fatal(err)
	}
	spec, err := installOptions(e.r.o, e.lc)
	if err != nil {
		t.Fatal(err)
	}
	e.spec, e.old = spec, nil
	check := func(label string, want bool) {
		t.Helper()
		e.r.resumedCreation = label
		if got, err := e.resumesFirstApply(t.Context()); err != nil || got != want {
			t.Errorf("label %q: resumes = %v, %v, want %v", label, got, err, want)
		}
	}
	check("", false) // a project setup never made Fugaro's
	check(infra.AdoptedLabelValue, true)
	r.gcs.Put(spec.StateBucket, infra.StatePrefixInstallation+"/fingerprint.json", []byte("{}"))
	check(infra.AdoptedLabelValue, false)

	// A managed installation is past its first setup, fingerprint or not.
	m := newInitRig(t)
	m.stateBucket()
	e = rigEngine(t, m, &initOptions{door: setupDoor.name})
	if err := e.setupCloud(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.spec, e.old = spec, nil
	check(infra.AdoptedLabelValue, false)
}

func TestSetupArmsThePendingMarkForAnAdoptedProject(t *testing.T) {
	e := pendingEngine(t, newInitRig(t))
	e.r.res.Created, e.r.res.Adopted = "", e.lc.GCPProject
	e.writeFirstApplyPending()
	if e.r.beforeFirstApply == nil {
		t.Fatal("an adopting run armed no write before its apply")
	}
}

// A first apply has no remote repository to pin the service's image through:
// the same run deploys both services once it does.
func TestOneRunDeploysTheServicesTheFirstApplyCouldNotPin(t *testing.T) {
	r := credentialsRig(t)
	r.setPlanAt(t, "installation", installationCredentialsPlan("create", r.credentialsRef())...)
	// The outputs name no service until the run has resolved its image.
	const issuer = "fugaro-credentials@proj-1234.iam.gserviceaccount.com"
	const grant = `module.firebase.google_service_account_iam_member.issuer_minter[0]`
	isolateGateCredentials(t)
	convergedState := runIndexAddresses()
	r.firebaseState(t)
	mayCreate(t, r.fbRig)
	r.fbPlan(t, nil, nil, convergedState)
	r.script["plan@firebase"] = map[string]any{"exit": 2, "stdout": planJSON(t, planChange{
		"address": grant, "type": "google_service_account_iam_member",
		"change": map[string]any{"actions": []string{"create"}, "before": nil, "after": map[string]any{}}})}
	r.save(t)
	if got := localConfigOf(t, r).CredentialsService; got != nil {
		t.Fatalf("the rig already records %+v", got)
	}
	resolve, failed := resolvePinnedBase, false
	resolvePinnedBase = func(ctx context.Context, source, kind, version string) (string, error) {
		if kind == credentialsKind && !failed {
			failed = true
			return "", errors.New("the remote repository cannot serve it: HTTP 403")
		}
		if kind == credentialsKind {
			svc := credentialsServiceOutput()
			svc["account"] = issuer
			r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
				"credentials_service": svc, "intake": intakeServiceOutput(),
				"history_service_account": historyAccount, "history_job": nil,
			})}
			r.save(t)
		}
		return resolve(ctx, source, kind, version)
	}
	t.Cleanup(func() { resolvePinnedBase = resolve })
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil || !failed {
		t.Fatalf("failed=%v: %v\n%s%s", failed, err, out, errOut)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != r.credentialsRef() {
		t.Errorf("image = %v\n%s", got, out)
	}
	intakeEntry(t, r)
	lc := localConfigOf(t, r)
	if lc.CredentialsService == nil || lc.CredentialsService.URL != credentialsServiceURL || lc.Intake == nil || lc.Intake.URL != intakeServiceURL {
		t.Errorf("the config records %+v and %+v\n%s", lc.CredentialsService, lc.Intake, out)
	}
	if !strings.Contains(out, "✔ credentials-copy") {
		t.Errorf("credentials-copy did not run after the deploy:\n%s", out)
	}
	if !strings.Contains(out, "lacks the issuer_minter grant") || !slices.Contains(r.applies(t), "firebase") {
		t.Errorf("the issuer's grant was not applied: %v\n%s", r.applies(t), out)
	}
	if got := r.fbVars(t)["issuer_account"]; got != issuer {
		t.Errorf("issuer_account = %v", got)
	}
}

func TestProjectRetryWaitsOutADisabledAPI(t *testing.T) {
	noEnableWait(t, 3)
	n := 0
	err := infra.RetryUserProjectDenied(context.Background(), func() error {
		if n++; n < 2 {
			return &googleapi.Error{Code: 403, Details: []any{map[string]any{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": "SERVICE_DISABLED"}}}
		}
		return nil
	})
	if err != nil || n != 2 {
		t.Fatalf("tries %d: %v", n, err)
	}
}

// An API the Firebase root has just enabled answers 403 for a while.
func TestRetryAPIOff(t *testing.T) {
	waits, sleep := propagationWaits, propagationSleep
	propagationWaits, propagationSleep = []time.Duration{0, 0}, func(context.Context, time.Duration) error { return nil }
	t.Cleanup(func() { propagationWaits, propagationSleep = waits, sleep })
	n := 0
	err := retryAPIOff(t.Context(), io.Discard, "the reads", func() error {
		if n++; n < 3 {
			return errors.New("403 PERMISSION_DENIED: Cloud Firestore API has not been used in project p before or it is disabled")
		}
		return nil
	})
	if err != nil || n != 3 {
		t.Fatalf("tries %d: %v", n, err)
	}
	if n = 0; retryAPIOff(t.Context(), io.Discard, "the reads", func() error { n++; return errors.New("403 forbidden") }) == nil || n != 1 {
		t.Errorf("another refusal was retried %d times", n)
	}
}

// A resumed first setup whose failed apply made the alert but no creation fact
// keeps the alert rather than planning its delete.
func TestResumedSetupKeepsAnAlertWithNoCreationFact(t *testing.T) {
	r := forgetRig(t)
	r.gcs.Put(initStateBucket, infra.StatePrefixInstallation+"/default.tfstate",
		[]byte(strings.Replace(string(installationStateWithBudget(billingAcc)), `"display_name"`, `"amount":[{"specified_amount":[{"currency_code":"EUR","units":"250"}]}],"display_name"`, 1)))
	e := rigEngine(t, r, &initOptions{door: setupDoor.name, createProject: true})
	if err := e.setupCloud(t.Context()); err != nil {
		t.Fatal(err)
	}
	spec, err := e.r.carriedBudget(t.Context(), e.c, infra.InstallationSpec{Project: initProject, FugaroProject: initProjectName, StateBucket: initStateBucket})
	if err != nil || spec.CarriedBudget == nil || *spec.CarriedBudget != (infra.Budget{BillingAccount: billingAcc, Amount: 250, CurrencyCode: "EUR"}) {
		t.Fatalf("carried %+v (%v)", spec.CarriedBudget, err)
	}
}

// A fresh setup has no bytes of the file in hand: the services are added to
// what the file holds, never written over it from the engine's copy.
func TestRecordServicesKeepsWhatTheFileHolds(t *testing.T) {
	r := newInitRig(t)
	e := rigEngine(t, r, &initOptions{door: setupDoor.name})
	stale := *e.lc
	stale.Repos = nil // a fresh setup's copy never saw the repository stage's entry
	r.appendConfig(t, "policy_generation: \"7\"\n")
	e.lc, e.old = &stale, nil
	outs := infra.InstallationOutputs{
		CredentialsService: &infra.CredentialsService{URL: credentialsServiceURL},
		Intake:             &infra.IntakeService{URL: intakeServiceURL},
	}
	if err := e.recordServices(t.Context(), outs); err != nil {
		t.Fatal(err)
	}
	got, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got.CredentialsService == nil || got.Intake == nil || e.lc.CredentialsService == nil || e.lc.Intake == nil {
		t.Fatalf("not recorded: %+v", got)
	}
	if got.Repos["acme/sandbox"].BaseBranch != "master" {
		t.Errorf("the repository entry was lost: %+v", got.Repos)
	}
	data, _ := localcfg.ReadConfigFile(r.cfg) // joined with the local half
	if !strings.Contains(string(data), "policy_generation") {
		t.Errorf("policy_generation was lost:\n%s", data)
	}
}
