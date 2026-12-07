package agent

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/fence"
	"github.com/dimipaun/fugaro/internal/procgroup"
)

// testGateway is the gateway every api-key EnvSpec in this package's tests
// carries: since AB1b an api-key run has one in every mode (D3009), so a test
// about what the agent's environment holds builds the one a run has. The
// address and the token are placeholders, never credentials.
var testGateway = &Gateway{BaseURL: "http://127.0.0.1:4000", Token: "gw-token-abcdef"}

// TestNoAPIKeyRunPutsTheKeyInTheAgentsEnvironment (AB1b, F15, D3009): no
// api-key run's environment carries the job's key, and the arm that used to
// mount one for want of a gateway is gone. The gateway holds the key and the
// agent presents the gateway's per-run token; a run that reached here without
// a gateway is refused rather than handed the key, exactly as the cascade arm
// refuses it (D143).
//
// Red step: with no gateway — the state every api-key run whose job left the
// mode unset was in — the key itself was in the environment.
//
// Hand mutation this fails on: restoring the fallback (an api-key arm that
// writes p["ANTHROPIC_API_KEY"] into the environment when spec.Gateway is nil),
// which hands the agent a credential no call of its can be accounted for on.
func TestNoAPIKeyRunPutsTheKeyInTheAgentsEnvironment(t *testing.T) {
	realKey := "key-" + strings.ReplaceAll(t.Name(), "/", "-")
	parent := []string{"PATH=/bin", "ANTHROPIC_API_KEY=" + realKey}

	// Without a gateway there is no environment to hold the key: the run is
	// refused, and nothing at all is handed back.
	for _, declared := range [][]string{nil, {"ANTHROPIC_API_KEY"}} {
		env, secretValues, err := BuildEnv(parent, EnvSpec{Auth: "api-key", Secrets: declared})
		if err == nil {
			t.Fatalf("declared %v: an api-key run with no gateway was built: %v", declared, env)
		}
		if env != nil || secretValues != nil {
			t.Errorf("declared %v: a refused run returned env %v, secrets %v", declared, env, secretValues)
		}
		if !strings.Contains(err.Error(), "runs through the gateway") {
			t.Errorf("declared %v: the refusal does not name the gateway: %v", declared, err)
		}
	}

	// With one, the gateway's token is what the agent presents and the job's
	// key is registered for redaction and nothing else — a workflow that
	// declares a mount of ANTHROPIC_API_KEY does not put it back.
	env, secretValues, err := BuildEnv(parent, EnvSpec{Auth: "api-key", Gateway: testGateway, Secrets: []string{"ANTHROPIC_API_KEY"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := envValue(env, "ANTHROPIC_API_KEY"); got != testGateway.Token {
		t.Errorf("ANTHROPIC_API_KEY = %q, want the gateway's per-run token", got)
	}
	if got := envValue(env, "ANTHROPIC_BASE_URL"); got != testGateway.BaseURL {
		t.Errorf("ANTHROPIC_BASE_URL = %q, want the gateway's address", got)
	}
	if !slices.Contains(secretValues, realKey) {
		t.Errorf("the job's key is not registered for redaction: %v", secretValues)
	}
	for _, kv := range env {
		if strings.Contains(kv, realKey) {
			t.Errorf("the job's key is in the agent's environment: %s", kv)
		}
	}

	// A declared secret that is missing keeps the plain sentence: the key's
	// own actionable one went with the arm that mounted it.
	if _, _, err := BuildEnv(parent, EnvSpec{Auth: "api-key", Gateway: testGateway, Secrets: []string{"MISSING"}}); err == nil || !strings.Contains(err.Error(), "secret MISSING is not set in the runner environment") {
		t.Errorf("a missing declared secret err = %v, want the plain message", err)
	}
}

// TestAnOAuthRunIsUnchanged (AB1b, D3026, R12): oauth is the one credential
// the gateway does not carry — it is Anthropic's subscription token, presented
// to Anthropic's own endpoint — so its arm, and OAuthStageEnv with it, is
// exactly what it was.
func TestAnOAuthRunIsUnchanged(t *testing.T) {
	token := "oauth-" + strings.ReplaceAll(t.Name(), "/", "-")
	parent := []string{"PATH=/bin", "ANTHROPIC_API_KEY=key-placeholder-123", "CLAUDE_CODE_OAUTH_TOKEN=" + token}
	env, _, err := BuildEnv(parent, EnvSpec{Auth: "oauth"})
	if err != nil {
		t.Fatalf("an oauth run: %v", err)
	}
	if got := envValue(env, "CLAUDE_CODE_OAUTH_TOKEN"); got != token {
		t.Errorf("CLAUDE_CODE_OAUTH_TOKEN = %q, want the run's own token", got)
	}
	for _, kv := range env {
		if strings.HasPrefix(kv, "ANTHROPIC_BASE_URL=") || strings.HasPrefix(kv, "ANTHROPIC_API_KEY=") {
			t.Errorf("an oauth run carries a routing variable: %s", kv)
		}
	}
	// The run presents its own token, so a gateway is an error and a missing
	// token is the same refusal.
	if _, _, err := BuildEnv(parent, EnvSpec{Auth: "oauth", Gateway: testGateway}); err == nil || !strings.Contains(err.Error(), "oauth never goes through the gateway") {
		t.Errorf("oauth with a gateway err = %v, want the unchanged refusal", err)
	}
	if _, _, err := BuildEnv([]string{"PATH=/bin"}, EnvSpec{Auth: "oauth"}); err == nil || !strings.Contains(err.Error(), "CLAUDE_CODE_OAUTH_TOKEN") {
		t.Errorf("oauth without a token err = %v, want the unchanged refusal", err)
	}
	// A stage on an account of its own is built the way it was: the gateway's
	// routing dropped, the account's token set (its own test is
	// TestOAuthStageEnvDropsTheGatewayAndSetsTheToken).
	gwEnv, _, err := BuildEnv(parent, EnvSpec{Auth: "api-key", Gateway: testGateway})
	if err != nil {
		t.Fatal(err)
	}
	stage, err := OAuthStageEnv(gwEnv, token)
	if err != nil {
		t.Fatal(err)
	}
	if got := envValue(stage, "CLAUDE_CODE_OAUTH_TOKEN"); got != token {
		t.Errorf("the stage presents %q, want the account's token", got)
	}
	if envValue(stage, "ANTHROPIC_BASE_URL") != "" || envValue(stage, "ANTHROPIC_API_KEY") != "" {
		t.Errorf("the stage still carries the run's gateway routing: %v", stage)
	}
}

// fenceDialEnv is the address the child of TestChildProcessesIsolatedFromMetadata
// dials, set for that child alone.
const fenceDialEnv = "FUGARO_TEST_FENCE_DIAL"

// TestFenceDialProbe is that child: the test binary itself, so the check needs
// no shell, no python and no tool the image might not carry. It connects to
// the address it was handed and fails the test when it cannot — which is the
// expected, pinned outcome inside a fence.
func TestFenceDialProbe(t *testing.T) {
	addr := os.Getenv(fenceDialEnv)
	if addr == "" {
		t.Skip("started only as a child of TestChildProcessesIsolatedFromMetadata")
	}
	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		t.Fatalf("the runner's network is unreachable: %v", err)
	}
	c.Close()
}

// TestChildProcessesIsolatedFromMetadata (RS5, F3/F15/F19, D3601): a process
// that runs repository-controlled code starts in a fence, from which the
// runner's own network — the instance metadata server's shape, and the one a
// test can measure without a metadata server (RS0's A3.gateway-loopback) — is
// out of reach; and the agent's calls reach the gateway over a unix socket
// rather than the loopback address a namespace of its own cannot see (RS0's
// A3.gateway-socket).
//
// The argv every such spawn site builds is pinned here, and the mechanism is
// measured where the kernel gives it. A kernel that refuses unprivileged user
// namespaces is not a failure of this test: the runner refuses the run at
// bootstrap, and what is pinned then is that the refusal names the cause
// rather than the fence being skipped (fence.Probe).
//
// Red step: the fence did not exist, so the child below reached the listener
// on the runner's own loopback and no repository-controlled process was cut
// off from the job's identity.
func TestChildProcessesIsolatedFromMetadata(t *testing.T) {
	// The mechanism, spelled once for every spawn site in the runner
	// (internal/runner's childFence — mise is its one exception, keeping the
	// run's network so that its download can resolve at all): RS0's -n, -r, -p
	// and --mount-proc, this binary as the fence's own entry, and the entry's
	// services list.
	prefix := fence.Argv(fence.Options{Services: "postgres redis"})
	flags := []string{"unshare", "-Urnpf", "--mount-proc"}
	if !slices.Equal(prefix[:len(flags)], flags) {
		t.Errorf("fence.Argv starts %v, want %v: a network namespace, a user namespace and a /proc of the child's own are the whole mechanism (RS0's A3)", prefix[:len(flags)], flags)
	}
	if len(prefix) < len(flags)+2 || prefix[len(flags)] == "" || prefix[len(flags)+1] != fence.EntryArg {
		t.Errorf("fence.Argv = %v, want this binary and %s under the namespaces", prefix, fence.EntryArg)
	}
	if !slices.Contains(prefix, "postgres redis") {
		t.Errorf("fence.Argv = %v, want the entry's services in it: a namespace has a loopback of its own, so the runner's services are on the other side of it", prefix)
	}

	// What the fenced agent's environment says: the socket, and the URL
	// Claude Code still reads the request's URL and Host from.
	socket := filepath.Join(t.TempDir(), "gateway.sock")
	env, _, err := BuildEnv([]string{"PATH=/bin"}, EnvSpec{Auth: "api-key", Gateway: &Gateway{
		BaseURL: testGateway.BaseURL, Token: testGateway.Token, Socket: socket,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got := envValue(env, "ANTHROPIC_UNIX_SOCKET"); got != socket {
		t.Errorf("ANTHROPIC_UNIX_SOCKET = %q, want %q: a fenced agent reaches the gateway over the socket and not at the loopback address", got, socket)
	}
	if got := envValue(env, "ANTHROPIC_BASE_URL"); got != testGateway.BaseURL {
		t.Errorf("ANTHROPIC_BASE_URL = %q, want %q: Claude Code reads the request's URL and Host from it", got, testGateway.BaseURL)
	}

	// The mechanism itself. A listener on this process's own loopback stands
	// for what an unfenced child reaches and a fenced one must not: the
	// runner's services, and — under a real job — the metadata server.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	child := func(f []string) int {
		code, err := procgroup.Run(ctx, procgroup.Cmd{
			Name: os.Args[0], Args: []string{"-test.run=^TestFenceDialProbe$"}, Fence: f,
			Dir: t.TempDir(), Env: append(os.Environ(), fenceDialEnv+"="+ln.Addr().String()),
		})
		if err != nil {
			t.Fatalf("running the child: %v", err)
		}
		return code
	}
	if code := child(nil); code != 0 {
		t.Fatalf("an unfenced child could not reach a listener on this process's own loopback (exit %d), so this test measures nothing", code)
	}
	if err := fence.Probe(ctx); err != nil {
		if msg := err.Error(); !strings.Contains(msg, "unprivileged user namespace") && !strings.Contains(msg, "unshare is missing") {
			t.Errorf("the refusal does not name the cause, so a run cannot be told what happened: %v", err)
		}
		t.Logf("this kernel refuses the fence, and the run is refused with it: %v", err)
		return
	}
	if code := child(fence.Namespaces()); code == 0 {
		t.Errorf("a fenced child reached the runner's own loopback: the fence does not cut repository-controlled code off from the job's identity")
	}
}

// TestChildEnvHasNoTicket (RS5, F15, D3601): the run's identity ticket is a
// secret of the runner's, and no environment the runner builds for a child
// carries it — not through the allow-list, not through the operator's own
// image variables, and not through a workflow that declares it. The two
// halves of F15 are this one and the fence: the ticket is not handed over,
// and the /proc the runner's own environment is readable through is not
// visible from a fence either (TestChildProcessesIsolatedFromMetadata).
func TestChildEnvHasNoTicket(t *testing.T) {
	// ticketEnv's name, spelled here: this package cannot import
	// internal/identitywire (it reaches internal/agent through internal/budget
	// and internal/runstore, so the import is a cycle), and internal/identitywire's
	// own test pins the name itself.
	const ticketEnv = "FUGARO_IDENTITY_TICKET"
	ticket := "ticket-" + strings.ReplaceAll(t.Name(), "/", "-")
	parent := []string{
		"PATH=/bin", "HOME=/home/runner",
		ticketEnv + "=" + ticket,
	}

	env, secretValues, err := BuildEnv(parent, EnvSpec{
		Auth: "api-key", Gateway: testGateway,
		// What an operator's catalog image declares, unnarrowed: the runner
		// narrows it, and this filter is the second reason a reserved name
		// cannot come through.
		ImageEnv: map[string]string{ticketEnv: ticket, "GOMAXPROCS": "4"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, kv := range append(append([]string{}, env...), secretValues...) {
		if strings.Contains(kv, ticket) {
			t.Errorf("the run's identity ticket reached the agent: %s", ticketEnv)
		}
	}
	if got := envValue(env, ticketEnv); got != "" {
		t.Errorf("%s = %q, want it absent: the ticket is the runner's own and no child's environment carries it", ticketEnv, got)
	}
	if got := envValue(env, "GOMAXPROCS"); got != "" {
		t.Errorf("GOMAXPROCS = %q, want it absent: it is a reserved name no image may set either (config.ReservedEnvNames)", got)
	}

	// A workflow cannot declare it either: the name is reserved, so
	// config.Validate refuses the workflow rather than the runner mounting
	// it (FUGARO_ is one of config.ReservedEnvPrefixes).
	if !config.ReservedEnv(ticketEnv) {
		t.Errorf("%s is not reserved, so a repository's own workflow could mount it into the agent (config.ReservedEnvPrefixes)", ticketEnv)
	}
}
