package cli

//fugaro:labels project

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// accountAdmissionsYAML is an operator's config with two Claude accounts, both
// admitted to acme/app, and one profile that serves them over that repository
// only. acme/other is enrolled in the project's repos: map — it is in the
// allow-list — but no Claude account admits it: only the axis's two non-account
// values do, which reach every enrolled repository (D3804).
const accountAdmissionsYAML = "claude_accounts:\n" +
	"  ops: { allow_data_to: [acme/app] }\n" +
	"  spare: { allow_data_to: [acme/app] }\n" +
	"job_shapes:\n" +
	"  standard: { provider: github, cpu: 2, memory: 4Gi, timeout_class: 6h, claude_accounts: [ops, spare], allow_repos: [\"github/acme/app\"] }\n"

// TestPolicyPublishWritesNoChildren: a publish writes nothing under
// config/policy/repos, and the operator still reads each account's reach as a
// count (D3803).
func TestPolicyPublishWritesNoChildren(t *testing.T) {
	f := newProjectFixture(t, accountAdmissionsYAML)
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("publish: %v\n%s", err, out)
	}
	for _, repo := range [][2]string{{"github", "acme/app"}, {"bitbucket", "acme/other"}} {
		slug, err := task.Slug(repo[0], repo[1])
		if err != nil {
			t.Fatal(err)
		}
		if v := f.db.Value(projectpolicy.PathRepo(slug)); v != nil {
			t.Errorf("the publish wrote %s: %v", projectpolicy.PathRepo(slug), v)
		}
	}
	for _, want := range []string{"account ops: 2 repositories", "account spare: 2 repositories"} {
		if !strings.Contains(out, want) {
			t.Errorf("the publish output does not contain %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "admits ") {
		t.Errorf("the publish prints a per-repository admission line:\n%s", out)
	}
}

// TestPolicyPublishKeepsTheCredentialsBlock: D153 makes every member of
// `credentials` operator-written policy — the cascade's fallback, its
// threshold, its backoff and D142's two controls — so this release's publisher
// has no value to write there and keeps what the node holds (the same treatment
// clone_urls and an unaccounted-for routing block get). The node is the only
// place the block exists, and a publish that dropped it would put a project
// back on oauth-only, silently, with nobody having written that.
//
// The block reaches the node through one route, and what this test holds is
// that route plus the shape of what it carries:
//
//   - drop `pol.Credentials = old.Credentials` in buildProjectPolicy: the node
//     loses the block altogether (nothing in this release sets it in the built
//     policy), so does the "credentials kept:" line, and the project is back on
//     the defaults it never chose — silently onto oauth-only for a project that
//     had turned the cascade's fallback on.
//   - the members are asserted as bytes and as decoded values, which is what
//     makes a *written* false or 0 (D142's opt-outs, the two values a
//     value-typed re-encode would fold onto their defaults) part of what this
//     test holds: the publish must write the operator's block, not the
//     defaults, for every member.
//
// (The first mutation verified, run and restored.)
func TestPolicyPublishKeepsTheCredentialsBlock(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), map[string]any{
		"version": projectpolicy.Version,
		"budget":  map[string]any{"mode": "enforce", "per_run_usd": 5},
		"credentials": map[string]any{
			"fallback":                         "auto",
			"wait_threshold":                   "90s",
			"backoff":                          map[string]any{"initial": "1m", "cap": "2h"},
			"stop_after_exhaustion_per_window": false,
			"concurrency_per_token":            3,
		},
	})
	// The node carries no allow-list and this publish does not re-seed one
	// (P4), so the document it would write admits no repository: that is the
	// warning an empty allow-list is published under (#1674), answered by the
	// person at the terminal with nothing typed (T7).
	typed(t)
	out, _, err := executeStdin(t, "aurora\n", "project", "policy", "publish")
	if err != nil {
		t.Fatalf("publish: %v\n%s", err, out)
	}
	raw := f.db.Value(projectpolicy.PathShared())
	b, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	// The block is on the node and it is the operator's block, member by member:
	// the durations as the strings they wrote rather than re-spelt, the controls
	// as the booleans and numbers they wrote. A count as well as the members, so
	// a member added to the block by this binary would show up here.
	var doc struct {
		Credentials map[string]json.RawMessage `json:"credentials"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Credentials) != 5 {
		t.Fatalf("the published credentials block is %s, want the operator's five members", b)
	}
	for member, want := range map[string]string{
		"fallback":                         `"auto"`,
		"wait_threshold":                   `"90s"`,
		"backoff":                          `{"cap":"2h","initial":"1m"}`,
		"stop_after_exhaustion_per_window": `false`,
		"concurrency_per_token":            `3`,
	} {
		if got := string(doc.Credentials[member]); got != want {
			t.Errorf("the published credentials.%s = %s, want %s (the operator's value, kept)", member, got, want)
		}
	}
	// And it still reads as the policy the operator wrote.
	p, found, err := projectpolicy.Decode(b)
	if err != nil || !found {
		t.Fatalf("the published node does not decode (found=%v): %v", found, err)
	}
	c := p.Credentials
	if c == nil {
		t.Fatal("the published node carries no credentials block: the publish dropped it")
	}
	if c.ConcurrencyCap() != 3 || c.StopsAfterExhaustion() {
		t.Errorf("the published block reads as %q, want the operator's 3/stop", credentialsText(c))
	}
	// The operator is told it was kept: that line is the only place a publish
	// says what it did with the block.
	if !strings.Contains(out, "credentials kept: backoff") {
		t.Errorf("the publish does not say the credentials block was kept:\n%s", out)
	}
	// A null member is an absent one to Decode (the two are the same policy), so
	// a publish writes the node without the key rather than keeping a null —
	// the same treatment a null routing member gets, and it means a published
	// null is still publishable over.
	f.db.Set(projectpolicy.PathShared(), map[string]any{
		"version":     projectpolicy.Version,
		"budget":      map[string]any{"mode": "enforce", "per_run_usd": 5},
		"credentials": nil,
	})
	// The node carries no allow-list once more, so the same confirmation:
	// typed here as above.
	out, _, err = executeStdin(t, "aurora\n", "project", "policy", "publish")
	if err != nil {
		t.Fatalf("a published null credentials member was unpublishable: %v\n%s", err, out)
	}
	if node, ok := f.db.Value(projectpolicy.PathShared()).(map[string]any); ok && node["credentials"] != nil {
		t.Errorf("a null credentials member survived the publish: %v", node["credentials"])
	}
}

// TestPolicyPublishRefusesACredentialsBlockItCannotRead: the other side of the
// carry-over, and the reason it cannot be a tolerant read. `credentials` is
// strict inside (the package doc's "strict in the other direction"), so a block
// this Fugaro cannot decode — a member a later release adds, a misspelt one, a
// value out of range — makes the publish refuse, naming the member, before
// anything is written. The operator is sent to fix the node by hand.
//
// This is worth its own test because the alternative is the tempting one: a
// publish that read the block tolerantly and wrote back what it understood
// would drop a setting it does not model — on the block that decides whether a
// project spends money and whether its cascade is on. Here the same block fails
// loudly instead, and neither the shared node nor an admission is written.
func TestPolicyPublishRefusesACredentialsBlockItCannotRead(t *testing.T) {
	for _, tc := range []struct{ name, key, block string }{
		{"a member a later release might add", "spend_threshold", `{"spend_threshold": "1h"}`},
		{"a misspelt member", "wait_thresold", `{"wait_thresold": "1h"}`},
		{"a value out of range", "concurrency_per_token", `{"concurrency_per_token": -1}`},
		{"a value this Fugaro has no meaning for", "fallback", `{"fallback": "maybe"}`},
	} {
		f := newProjectFixture(t, accountAdmissionsYAML)
		f.db.Set(projectpolicy.PathShared(), map[string]any{
			"version":     projectpolicy.Version,
			"budget":      map[string]any{"mode": "enforce", "per_run_usd": 5},
			"credentials": json.RawMessage(tc.block),
		})
		out, _, err := execute(t, "project", "policy", "publish")
		if err == nil {
			t.Fatalf("%s: the publish succeeded:\n%s", tc.name, out)
		}
		if !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s: the refusal is %q, want it to name %s", tc.name, err.Error(), tc.key)
		}
		// The refusal is a refusal: the admissions of this publish were not
		// written either, so a publish the operator has to fix leaves the
		// installation as it was.
		if v := f.db.Value(projectpolicy.PathRepos()); v != nil {
			t.Errorf("%s: the refused publish wrote admissions anyway: %v", tc.name, v)
		}
	}
}

// TestPolicyPublishWarnsBeforeTheMembersOlderReadersRefuse: the plan's C1.2
// skew section ends by handing this decision to the review of the task ("The
// review of this task decides whether `fugaro project policy publish` warns
// before publishing either"), and the review asked for the line in the diff.
// The two members are the ones an older Fugaro does not refuse *around* but
// refuses *whole*:
//
//   - `credentials`: an older CLI does not know the key, so it refuses every
//     launch and every publish of the project;
//   - `routing.claude.via: cascade`: the older shape check refuses the node for
//     a value it does not know, so an older CLI refuses launch and publish and
//     an older runner halts the run with that routing error.
//
// So a publish that puts either on the node is a publish that stops the
// installation until it is upgraded, and the diff — the one thing the operator
// reads — has to say so. The line lives in the diff, which this command prints
// after the write (the review finding that made it a claim about the node as it
// now is): the operator reads this warning about what they have just published,
// not about what they are about to.
//
// Mutation (verified, run and restored): drop the skewWarning loop in
// printPolicyDiff — the two cases fail; and print the lines unconditionally —
// the third case fails.
//
// The lines are worded about the *next launch*, not "before this publish"
// (security review m-5): they are printed after the write, so advice about the
// publish itself is advice about a moment that has already passed. The
// "before the next launch" assertion in each of the two cases pins the wording
// (mutation: put "before this publish" back — both fail).
func TestPolicyPublishWarnsBeforeTheMembersOlderReadersRefuse(t *testing.T) {
	// The operator's own config writes the cascade switch (D150, O3), so this
	// is the route by which a cascade reaches the node in this release.
	f := newProjectFixture(t, "routing:\n  claude:\n    via: cascade\n")
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("publish: %v\n%s", err, out)
	}
	for _, want := range []string{"warning", "routing.claude.via: cascade", "upgrade the CLI", "runner image", "before the next launch"} {
		if !strings.Contains(out, want) {
			t.Errorf("the publish of a cascade switch does not warn with %q:\n%s", want, out)
		}
	}
	// The credentials member reaches the node by the carry-over (nothing in
	// this release writes one), and it is the narrower warning: the CLI, not
	// the runner image.
	f = newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), map[string]any{
		"version":     projectpolicy.Version,
		"budget":      map[string]any{"mode": "enforce", "per_run_usd": 5},
		"credentials": map[string]any{"fallback": "oauth-only"},
	})
	// This node carries no allow-list either, and the publish does not re-seed
	// one (P4): the empty-allow-list confirmation (#1674), typed here.
	typed(t)
	out, _, err = executeStdin(t, "aurora\n", "project", "policy", "publish")
	if err != nil {
		t.Fatalf("publish: %v\n%s", err, out)
	}
	for _, want := range []string{"warning", "credentials member", "upgrade the CLI", "before the next launch"} {
		if !strings.Contains(out, want) {
			t.Errorf("the publish of a credentials member does not warn with %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "runner image") {
		t.Errorf("the credentials member's warning claims a runner requirement it does not have (the runner ignores the key):\n%s", out)
	}
	// Neither member: no warning at all. A warning printed beside every publish
	// is a warning an operator stops reading.
	f = newProjectFixture(t, "")
	out, _, err = execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("publish: %v\n%s", err, out)
	}
	if strings.Contains(out, "warning") {
		t.Errorf("a publish of neither member warns anyway:\n%s", out)
	}
}

// TestPolicyShowPrintsTheCredentialsBlock: the block has no writer in this
// release (D153 — the values are the operator's, per project), so `policy show`
// is the only place an operator reads them back; a block the node carries and
// the command does not print is a setting nobody can audit, on the one node
// that decides whether the project spends money and whose subscription quota it
// spends. An absent member prints as no line (the node does not write it), and
// a node with no block prints no line at all — printing one would read as a
// policy that has a block.
//
// Mutation (verified, run and restored): drop the `if p.Credentials != nil`
// print in printPolicy — this test fails, and the third case (a node with no
// block) is what the guard is for.
func TestPolicyShowPrintsTheCredentialsBlock(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), map[string]any{
		"version": projectpolicy.Version,
		"budget":  map[string]any{"mode": "enforce", "per_run_usd": 5},
		"credentials": map[string]any{
			"fallback":              "auto",
			"wait_threshold":        "90s",
			"concurrency_per_token": 3,
		},
	})
	out, _, err := execute(t, "project", "policy", "show")
	if err != nil {
		t.Fatalf("policy show: %v\n%s", err, out)
	}
	for _, want := range []string{"credentials:", "concurrency_per_token 3"} {
		if !strings.Contains(out, want) {
			t.Errorf("policy show does not print %q:\n%s", want, out)
		}
	}
	// A member the node does not write is not printed as one: the line is the
	// node's members, not the defaults a reader would resolve.
	if strings.Contains(out, "backoff.initial") {
		t.Errorf("policy show invents a member the node does not carry:\n%s", out)
	}
	// And a node with no credentials block prints no credentials line.
	f.db.Set(projectpolicy.PathShared(), map[string]any{
		"version": projectpolicy.Version,
		"budget":  map[string]any{"mode": "enforce", "per_run_usd": 5},
	})
	out, _, err = execute(t, "project", "policy", "show")
	if err != nil {
		t.Fatalf("policy show: %v\n%s", err, out)
	}
	if strings.Contains(out, "credentials:") {
		t.Errorf("policy show prints a credentials block the node does not carry:\n%s", out)
	}
}

// rewriteProjectExtra replaces the extra YAML a fixture was built with, so a
// test can publish twice from one project with a different config — the
// publisher reads the file on every run, and a second publish is a second
// command against the same installation.
func rewriteProjectExtra(t *testing.T, f *projectFixture, old, new string) {
	t.Helper()
	b, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := string(b)
	if !strings.Contains(cfg, old) {
		t.Fatalf("the fixture's config does not hold %q: %s", old, cfg)
	}
	if err := os.WriteFile(f.path, []byte(strings.Replace(cfg, old, new, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestPolicyPublishSaysHowACredentialsBlockItCarriesOverIsRemoved: the one
// refused state this release has no CLI way out of, and the sentence has to say
// so (security review m-1). The node carries credentials.fallback: auto, which
// D152 allows only while the policy's budget enforces a per-run ceiling; the
// operator's config changes the budget to observe, and the publish — which
// carries the node's block over, nothing here writing one — is refused. The
// refusal sends the operator to 'fugaro validate' for every other cause, and
// that cannot remove a member the config does not hold: the ways out are the
// node itself and a fresh policy, and the refusal names both.
func TestPolicyPublishSaysHowACredentialsBlockItCarriesOverIsRemoved(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), map[string]any{
		"version":     projectpolicy.Version,
		"budget":      map[string]any{"mode": "enforce", "per_run_usd": 5},
		"credentials": map[string]any{"fallback": "auto"},
	})
	before := nodeJSON(t, f, projectpolicy.PathShared())

	rewriteProjectExtra(t, f, "mode: enforce", "mode: observe")
	_, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("the publish wrote a policy whose fallback: auto has no enforcing ceiling:\n%s", nodeJSON(t, f, projectpolicy.PathShared()))
	}
	for _, want := range []string{"credentials", "fallback", "fugaro validate", "by hand", "--delete"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q, so the operator has no way out of it: %v", want, err)
		}
	}
	if now := nodeJSON(t, f, projectpolicy.PathShared()); now != before {
		t.Errorf("the refused publish changed the node:\n%s", now)
	}
}
