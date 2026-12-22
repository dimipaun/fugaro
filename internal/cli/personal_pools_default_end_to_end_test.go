package cli

//fugaro:labels accounts,chain

// personal_pools_default_end_to_end_test.go is I1 of personal-pools-default: the
// CLI's own commands and the credentials service's own routes held to each
// other, with no designation anywhere.
//
// `accounts add` and `accounts pool ls|rm` are the shipped commands, reaching a
// real credentials service over loopback; the launch's grant, the claim and the
// run's gateway are the chain world's. Faked is only what lies outside Fugaro:
// Anthropic, the person's Google ID token, and the intake that writes a
// per-user container (the containers are the one map the service reads back).

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gateway"
	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/secretname"
)

// gatewayCaller is a run's gateway and the record of what it was answered.
type gatewayCaller struct {
	srv     *gateway.Server
	answers *chainAnswers
}

const ppTwoPoolsLine = "you have 2 pools of your own: choose one with fugaro accounts pool designate POOL"

// ppCLI points the commands at the world's service: the config names its
// loopback address, the person's identity is the launcher's, and the intake
// writes into the map the service reads containers from.
func ppCLI(t *testing.T, w *chainWorld, secrets *e2ePersonalSecrets) {
	t.Helper()
	raw, err := os.ReadFile(w.f.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(w.f.path, append(raw, "\ncredentials_service:\n  url: "+intakeTestCredentialsURL+"\n"...), 0o600); err != nil {
		t.Fatal(err)
	}

	// A config only holds a Cloud Run address, so the four calls are the
	// shipped ones aimed at the loopback service instead.
	addr := w.svc.address()
	prevID, prevDo, prevPut, prevGet, prevLs, prevRm := accountsPoolPersonalIdentity, secretsIntakeDo,
		accountsPoolPersonalDo, accountsPoolPersonalReadDo, accountsPoolPersonalListDo, accountsPoolPersonalRmDo
	t.Cleanup(func() {
		accountsPoolPersonalIdentity, secretsIntakeDo = prevID, prevDo
		accountsPoolPersonalDo, accountsPoolPersonalReadDo = prevPut, prevGet
		accountsPoolPersonalListDo, accountsPoolPersonalRmDo = prevLs, prevRm
	})
	accountsPoolPersonalDo = func(ctx context.Context, _ string, req credsvc.PersonalPoolRequest) (credsvc.PersonalPoolRecord, error) {
		return prevPut(ctx, addr, req)
	}
	accountsPoolPersonalReadDo = func(ctx context.Context, _, pool string) (credsvc.PersonalPoolRecord, bool, error) {
		return prevGet(ctx, addr, pool)
	}
	accountsPoolPersonalListDo = func(ctx context.Context, _ string) ([]credsvc.PersonalPoolRecord, error) {
		return prevLs(ctx, addr)
	}
	accountsPoolPersonalRmDo = func(ctx context.Context, _, pool string) (bool, error) {
		return prevRm(ctx, addr, pool)
	}
	accountsPoolPersonalIdentity = func(context.Context, string, string) (personMint, error) {
		return personMint{Token: w.launcherToken()}, nil
	}
	secretsIntakeDo = func(_ context.Context, _ string, c secretsIntakeCall) error {
		req := c.Body.(intake.CreateRequest)
		id, err := secretname.User(chainLauncherSub, req.Name)
		if err != nil {
			return err
		}
		value, err := base64.StdEncoding.DecodeString(req.Value)
		if err != nil {
			return err
		}
		secrets.store(id, string(value))
		*c.Out.(*intake.SecretAnswer) = intake.SecretAnswer{ID: id, Version: "1"}
		return nil
	}
}

// ppOwnPools is what `accounts pool ls --json` says of the caller's own pools.
func ppOwnPools(t *testing.T) []routing.PoolEntry {
	t.Helper()
	out, _, err := execute(t, "accounts", "pool", "ls", "--json")
	if err != nil {
		t.Fatalf("accounts pool ls: %v\n%s", err, out)
	}
	var doc routing.PoolListDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("pool ls --json is not a document: %v\n%s", err, out)
	}
	return doc.PersonalPools
}

// ppServedBy makes one model call of the run and says which pool served it and
// with which credential the upstream was called.
func ppServedBy(t *testing.T, w *chainWorld, r *chainLaunchRun, g gatewayCaller) (routing.SourceName, string) {
	t.Helper()
	r.modelCall(t, g.srv)
	last := g.answers.last(t)
	if last.Fallback {
		t.Errorf("the call was served by a fallback source %+v, want the first source of the chain", last.Source)
	}
	calls := w.side.outside.answered()
	for i := len(calls) - 1; i >= 0; i-- {
		if calls[i].host == e2eAnthropicHost {
			return last.Source, cmpFirst(calls[i].apiKey, strings.TrimPrefix(calls[i].auth, "Bearer "))
		}
	}
	t.Fatal("the upstream saw no model call")
	return routing.SourceName{}, ""
}

func cmpFirst(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func TestPersonalPoolsByDefaultEndToEnd(t *testing.T) {
	f, roots := chainInstallation(t)
	chainMigration(t, f)
	w := chainWorldUp(t, f, roots)
	secrets := &e2ePersonalSecrets{doc: chainBundleDoc(t), tokens: map[string]string{}}
	w.source = secrets
	w.answers()

	// The chain's head is the launcher's pool, in the table the service reads
	// and in the one the launch grants from (what update's U1 writes).
	if _, err := w.repointChain(t, routing.KindLauncherPool); err != nil {
		t.Fatal(err)
	}
	w.lc = ppHeadLauncherPool(t, w.lc)
	ppCLI(t, w, secrets)

	first, second := e2eValue(t, "first"), e2eValue(t, "second")
	firstID, _ := secretname.User(chainLauncherSub, "claude-a1")

	if out, _, err := executeStdin(t, first+"\n", "accounts", "add", "claude-a1"); err != nil {
		t.Fatalf("accounts add claude-a1: %v\n%s", err, out)
	}
	pools := ppOwnPools(t)
	if len(pools) != 1 || pools[0].Name != "mine" {
		t.Fatalf("personal_pools = %+v, want the one pool mine", pools)
	}

	// No designation is written anywhere, and the sole pool serves.
	run1, warned := w.launchChainRun(chainProviderA, chainAppRepo, chainAppAccount, "20261129-120000-aa11")
	if len(run1.env) != 1 {
		t.Fatalf("the first grant gave the run no slip: %s", warned)
	}
	_, run1.slip, _ = strings.Cut(run1.env[0], "=")
	run1.claim = run1.claimSlip()
	g1, a1 := run1.gateway(context.Background())
	served := gatewayCaller{srv: g1, answers: a1}
	src, auth := ppServedBy(t, w, run1, served)
	if src.Kind != routing.KindLauncherPool || src.Name != "mine" || auth != first {
		t.Fatalf("the first call was served by %+v with the credential for %q, want pool mine and the first token", src, firstID)
	}

	// A second pool, added while the run is in flight: its pinned pool keeps
	// serving it (D4770), and a new grant is refused with the line (D4762).
	if out, _, err := executeStdin(t, second+"\n", "accounts", "add", "claude-a2", "--pool", "other"); err != nil {
		t.Fatalf("accounts add claude-a2 --pool other: %v\n%s", err, out)
	}
	if src, auth := ppServedBy(t, w, run1, served); src.Name != "mine" || auth != first {
		t.Errorf("the run in flight was served by %+v after a second pool was added, want its pinned pool mine", src)
	}
	run2, warned := w.launchChainRun(chainProviderA, chainAppRepo, chainAppAccount, "20261129-120000-aa22")
	if len(run2.env) != 0 || !strings.Contains(warned, ppTwoPoolsLine) {
		t.Errorf("a grant with two pools and no designation gave env %v and said %q, want no slip and %q", run2.env, warned, ppTwoPoolsLine)
	}

	// Back to one pool, and a new run is served again, once the first run has
	// ended: the pool's one member is leased to a run at a time. The lease is
	// dropped in the database, as the service does for a run whose outcome is
	// written: the store's own call is the service's alone (boundary_test.go).
	lease := creds.PathLease(creds.Run{Slug: run1.slug, ID: run1.run})
	if err := w.db.Patch(context.Background(), "creds", map[string]any{strings.TrimPrefix(lease, "creds/"): nil}); err != nil {
		t.Fatal(err)
	}
	if out, _, err := execute(t, "accounts", "pool", "rm", "other"); err != nil {
		t.Fatalf("accounts pool rm other: %v\n%s", err, out)
	}
	if pools := ppOwnPools(t); len(pools) != 1 || pools[0].Name != "mine" {
		t.Fatalf("personal_pools = %+v after the removal, want mine alone", pools)
	}
	run3, warned := w.launchChainRun(chainProviderA, chainAppRepo, chainAppAccount, "20261129-120000-aa33")
	if len(run3.env) != 1 {
		t.Fatalf("the grant after the removal gave the run no slip: %s", warned)
	}
	_, run3.slip, _ = strings.Cut(run3.env[0], "=")
	run3.claim = run3.claimSlip()
	g3, a3 := run3.gateway(context.Background())
	if src, auth := ppServedBy(t, w, run3, gatewayCaller{srv: g3, answers: a3}); src.Name != "mine" || auth != first {
		t.Errorf("the new run was served by %+v, want pool mine and the first token", src)
	}
}

// ppHeadLauncherPool is the local config whose table names the launcher's pool
// first for the fixture's model, so the launch's grant covers that source.
func ppHeadLauncherPool(t *testing.T, lc *localcfg.Config) *localcfg.Config {
	t.Helper()
	for i, e := range lc.ModelRouting {
		if e.Match == chainModel {
			lc.ModelRouting[i].Chain[0] = routing.Source{Kind: routing.KindLauncherPool}
			return lc
		}
	}
	t.Fatalf("the migrated table names no entry for %s", chainModel)
	return lc
}

// TestSlipGrantCarriesTheTwoPoolsRefusal: the service's one actionable refusal
// reaches the launch warning, and any other refusal body stays unquoted.
func TestSlipGrantCarriesTheTwoPoolsRefusal(t *testing.T) {
	body := `{"error":"request_refused","message":"` + ppTwoPoolsLine + `"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	prev := slipIdentity
	slipIdentity = func(context.Context, string) (personMint, error) { return personMint{Token: fakeLauncherToken}, nil }
	t.Cleanup(func() { slipIdentity = prev })

	_, err := slipGrantOverService(context.Background(), srv.URL, credsvc.SlipGrantRequest{})
	if err == nil || err.Error() != ppTwoPoolsLine {
		t.Fatalf("the grant's error is %v, want the service's line %q", err, ppTwoPoolsLine)
	}
	body = `{"error":"request_refused","message":"something else, with detail"}`
	if _, err = slipGrantOverService(context.Background(), srv.URL, credsvc.SlipGrantRequest{}); err == nil ||
		!strings.Contains(err.Error(), "refused the grant call (400)") || strings.Contains(err.Error(), "detail") {
		t.Errorf("another refusal reads %v, want the status line alone", err)
	}
}
