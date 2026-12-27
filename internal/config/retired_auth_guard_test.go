package config

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// retired_auth_guard_test.go is plan task RA25 of docs/retire-agent-auth: the
// last task, and the guard that asserts the whole plan (spec.md: "any trace of
// agent.auth should be gone!"; R6).
//
// It is the whole-tree, line-level counterpart of this package's two
// syntax-level guards (retired_readers_guard_test.go sweeps the serving path,
// no_auth_reader_test.go sweeps every non-test file outside this package for a
// read of the deleted field). Where those hold that no code *reads* the key,
// this one holds that no file *names* it -- a comment, a fixture, a message, a
// document -- outside the paths the plan allow-lists, each with its reason.
//
// The sweep is deliberately blunt: a line, a set of spellings, a path list. A
// guard that understood syntax could be argued with; this one cannot, which is
// what makes it the plan's closing assertion rather than another reader.

// mention matches the retired key and the ways a file names it: the key
// itself, its layer spelling, each of the four values A1 gives it as a fixture
// writes one, and the words "auth mode". Case-insensitive, so `Agent.Auth` and
// `agent.auth` are one match.
//
// All four values are here, not the `oauth` one alone: a fixture that writes
// `agent: { auth: api-key }` or `auth: vertex` names the retired key exactly as
// `auth: oauth` does, and a sweep that saw only the last would pass the class
// the plan exists to remove. The value is the bare spelling a document writes,
// as it was for the `oauth` arm: a quoted one is a Go literal of the record's
// own mark (D3763) or of `EnvSpec.Auth` (the exec hold), which this sweep does
// not carry.
var mention = regexp.MustCompile(`(?i)agent\.auth|agent_auth|auth:[[:space:]]*(vertex|api-key|oauth|cascade)\b|auth mode`)

// goNames are A1's Go symbols that carried the key. Release 2 deleted every one
// (RA20, RA27), so the only way a line names one is history, the retired-key
// table, the migration, or a reintroduction -- the last of which this sweep is
// here to catch. `modelAuth` and `servedAuth` are deliberately absent: RA27
// kept them, reduced to the exec hold (R8, D3764), and they are live calls in
// internal/runner, not a trace (no_auth_reader_test.go holds their readers'
// spelling instead). Matched case-sensitively and as whole identifiers.
var goNames = []string{
	"AgentAuths",
	"KnownAgentAuth",
	"DefaultAgentAuth",
	"AuthVertex",
	"AuthAPIKey",
	"AuthOAuth",
	"AuthCascade",
	"authVertex",
	"poolVertexAuth",
}

var goNameRes = func() []*regexp.Regexp {
	out := make([]*regexp.Regexp, 0, len(goNames))
	for _, n := range goNames {
		out = append(out, regexp.MustCompile(`\b`+regexp.QuoteMeta(n)+`\b`))
	}
	return out
}()

// currentStateDocs are the documents RA21-RA24 cleaned as current state. Every
// other path under docs/ is history a plan task wrote about the key as it was
// (D3760) and is allow-listed wholesale; these are not, so a trace that
// reappears in one of them fails here.
var currentStateDocs = map[string]bool{
	"docs/design/v1.md":                      true,
	"docs/dogfooding.md":                     true,
	"docs/git-providers.md":                  true,
	"docs/multi-model.md":                    true,
	"docs/project-claude-accounts.md":        true,
	"docs/repo-settings.md":                  true, // its scope-table row is allow-listed by line below
	"docs/recipes.md":                        true,
	"docs/release.md":                        true,
	"docs/credentials-service/README.md":     true,
	"docs/credentials-service/default-on.md": true,
	"docs/credentials-service/runbook.md":    true,
}

// authAllow is one allow-listed path, whole or by line. A path named without an
// anchor allows every matching line under it; a path with an anchor allows only
// a line containing it. Every entry must match at least once -- a permission
// that no longer matches hides the next trace added to that file (the rule
// retired_readers_guard_test.go states for its own allow-list).
type authAllow struct {
	path string
	line string // "" allows the path whole
	why  string
	seen bool
}

// retiredAuthAllow is the plan's allow-list, in the four groups RA25 names:
// history, the retired-key readers and their migration, the fixtures of the
// refusal and the drop, and the exec hold.
var retiredAuthAllow = []authAllow{
	// -- History: release notes, the live checklist's records, status. These
	//    name the key as it was (D3760); rewriting them falsifies the record.
	{path: "docs/releases/", why: "release notes record what was true then (D3760)"},
	{path: "docs/status.md", why: "the merger's status file, edited around the tasks, not by them (CLAUDE.md)"},
	{path: "docs/gcp-live-checklist.md", why: "the past checks' records (D3760)"},

	// -- The retired-key table and its readers (D3761, D3766): the one row the
	//    key keeps for good, and the code that names, drops and migrates it.
	{path: "internal/config/retired.go", why: "the retired keys are named here (D3761)"},
	{path: "internal/config/retired_auth.go", why: "RetiredAuthOf and the drop read the raw key (D3761, RA8)"},
	{path: "internal/config/retired_auth_test.go", why: "the raw read's own test"},
	{path: "internal/config/retired_test.go", why: "the retired-key table's test"},
	{path: "internal/config/retired_refuse_test.go", why: "the refusal of the key, which names it to fix it"},
	{path: "internal/config/retired_readers_guard_test.go", why: "this package's serving-path guard names the key it holds"},
	{path: "internal/config/no_auth_reader_test.go", why: "RA27's reader guard names the field it sweeps"},
	{path: "internal/config/scope.go", why: "the scope table's retired row and its whyRetiredAuth sentence (D3761)"},
	{path: "internal/config/scope_test.go", why: "the scope table's test"},
	{path: "internal/config/resolve.go", why: "the drop of the retired keys on every ref (D3762, RA20)"},

	// -- The migration readers (D3761, F25): the update path that moves the old
	//    value into the routing table, reading it from the raw document.
	{path: "internal/cli/models_write.go", why: "the routing migration reads the raw key (RA8, F25)"},
	{path: "internal/cli/update_layer_routing.go", why: "the layer's retired key is stripped here (X5)"},
	{path: "internal/cli/update_repoauth.go", why: "the migration maps the raw key to a source (RA8)"},
	{path: "internal/cli/update_lift.go", why: "the update door takes the retired key out of checkouts (#5124)"},
	{path: "internal/cli/update_retired_auth_file.go", why: "removes the retired key from a checkout file (#5124)"},
	{path: "internal/cli/update_retired_auth_file_test.go", why: "its fixtures write the key it removes (#5124)"},
	{path: "internal/cli/update_routing_migrate.go", why: "the routing migration reads the raw key (RA8, F25)"},
	{path: "internal/craft/legacy.go", why: "the crafts migration reads the key as a whole (MG1)"},
	{path: "internal/routing/migrate.go", why: "the routing migration reads the key as a whole (MG1)"},

	// -- The migration fixtures, cut from documents that wrote the key.
	{path: "internal/routing/testdata/migrate/", why: "the migration's own fixtures write the old key"},
	{path: "internal/cli/testdata/craft_model_checkout.yaml", why: "the crafts migration's fixture"},
	{path: "internal/cli/testdata/writer_gaps.golden", why: "the retired rows the settings registry still carries (D3766)"},
	{path: "docs/repo-settings.md", line: "agent.auth", why: "the scope table's row for the retired layer key (TestScopeTableMatchesDocs, D3761)"},

	// -- The settings rows (D3766): the two retired keys stay rows with no
	//    default, published in the schema.
	{path: "internal/settings/registry.go", why: "the retired rows stay in the registry (D3766)"},
	{path: "internal/settings/meta_agent.go", why: "the agent.auth row (D3766)"},
	{path: "internal/settings/meta_layer.go", why: "the layer.defaults.agent.auth row (D3766)"},
	{path: "internal/settings/defaults_test.go", why: "the retired rows' test"},
	{path: "internal/cli/settings_refusal_test.go", why: "the settings write of the retired row is refused"},
	{path: "internal/cli/settings_meta_layer_test.go", why: "the layer's retired row"},
	{path: "internal/apply/steps_test.go", why: "the retired layer member's test"},
	{path: "schemas/settings.schema.json", why: "the retired rows' published schema (D3766)"},
	{path: "schemas/schemas_test.go", why: "the retirement check over the wire schemas (X2)"},

	// -- The run feed's auth mark (D3763): watch --json keeps the key with its
	//    D3070 meaning while a deployed console decodes it. The console's own
	//    contract documents the mark under the field it names (`runs[].auth`),
	//    which this sweep does not match.
	{path: "internal/watch/json.go", why: "watch --json keeps runs[].auth as the mark (D3763)"},
	{path: "internal/watch/build.go", why: "the mark's own doc (D3763)"},

	// -- Release history the website carries.
	{path: "website/data/release-summaries.yaml", why: "a release summary records what was true then (D3760)"},

	// -- Check 885 writes the key on purpose, to see it refused (D3765).
	{path: "scripts/live-checks/check-885-retired-keys.sh", why: "the check writes the key to see it refused (D3765)"},
	{path: "scripts/live-checks/check-885-retired-keys_test.sh", why: "the check's own test (D3765)"},

	// -- Tests that exercise the refusal or the drop, whose fixture must write
	//    the key to do so. Each named (RA25).
	{path: "internal/config/cascade_test.go", why: "pins the layer's refusal of defaults.agent.auth (X2)"},
	{path: "internal/config/config_test.go", why: "pins the drop and the default branch's refusal of the retired keys (X2, D3762)"},
	{path: "internal/config/layer_test.go", why: "pins the layer's refusal message for the retired key (X2)"},
	{path: "internal/config/lifted_drop_test.go", why: "exercises the drop of the retired keys"},
	{path: "internal/cli/update_layer_routing_test.go", why: "pins the strip of defaults.agent.auth from the layer (X5)"},
	{path: "internal/cli/update_local_retired_key_test.go", line: "func retiredLayer()", why: "pins the strip of a key only the local layer file writes (#6736)"},
	{path: "internal/cli/update_retired_auth_test.go", why: "pins the drop and the naming of the retired key (D3762)"},
	{path: "internal/cli/update_routing_migrate_test.go", why: "the routing migration's fixtures write the old key (RA8)"},
	{path: "internal/cli/update_screen_summary.go", line: `"agent.auth"`, why: "the screen keeps the retired key's update-time lines: a billable or access change"},
	{path: "internal/cli/update_screen_keep_test.go", line: "defaults.agent.auth", why: "pins that the screen keeps the layer's retired-key warning"},
	{path: "internal/cli/update_screen_keep_test.go", line: "removed agent.auth from fugaro.yaml", why: "pins that the screen keeps the retired-key removal line"},
	{path: "internal/cli/validate_test.go", why: "pins validate's one retirement note about the key"},
	{path: "internal/cli/run_stage_account_test.go", why: "asserts the launch note names no auth"},
	{path: "internal/cli/doctor_test.go", why: "asserts doctor names no agent.auth"},
	{path: "internal/cli/doctor_routing_test.go", why: "asserts doctor reports no auth mode"},
	{path: "internal/cli/help_auth_mode_test.go", why: "asserts the help names no auth mode"},
	{path: "internal/cli/launch_no_auth_test.go", why: "asserts a launch names no auth"},
	{path: "internal/cli/models_use_test.go", why: "asserts the listing names no agent.auth"},
	{path: "internal/cli/reads_no_auth_test.go", why: "RA5's reader guard names the key it sweeps"},
	{path: "internal/cli/image_refresh_test.go", why: "exercises the offer to remove the retired key from a file (X5)"},
	{path: "internal/cli/project_job_test.go", why: "the shared-job account gate's tests name the credential axis's old key"},
	{path: "internal/cli/docs_cloud_senior_review_test.go", why: "asserts a design doc names the retired key as retired"},
	{path: "internal/cli/docs_mixed_credentials_test.go", why: "asserts the doc's retired lines are gone"},
	{path: "internal/cli/docs_project_centric_test.go", why: "asserts the Check 50 section names no agent.auth"},
	{path: "internal/cli/docs_project_layer_test.go", why: "asserts the layer doc names no agent.auth run"},
	{path: "internal/cli/docs_security_test.go", why: "asserts SECURITY.md names no auth mode"},
	{path: "internal/cli/docs_usage_limit_switch_test.go", why: "asserts a doc's retired spellings are gone"},
	{path: "internal/lift/models_test.go", why: "asserts lift proposes no agent.auth (R2)"},
	{path: "internal/credsvc/bundle_test.go", why: "a provider entry's own auth shape (bearer/x-api-key), not the run's (A1)"},
	{path: "internal/infra/retire_test.go", why: "an infra spec fixture cut from the pre-retirement goldens; resolves as vertex now (RA12)"},
	{path: "internal/infra/spec_test.go", why: "the address golden's agent-block fixture; the arms collapsed to vertex (RA12)"},
	{path: "internal/testutil/pins_test.go", why: "the harness pins an oauth file to hold the gateway it is refused"},

	// -- The exec hold (R8, D3764), by line and not by file: a local `fugaro
	//    exec` authenticates exactly as on main until its own spec (O7) lands,
	//    so each entry carries execHoldWhy and not a reason of its own.
	{path: "internal/agent/agent_test.go", line: "auth: oauth", why: execHoldWhy},
	{path: "internal/agent/env.go", line: "auth: oauth", why: execHoldWhy},
	{path: "internal/agent/env.go", line: "which holds none", why: execHoldWhy},
	{path: "internal/e2e/live_gateway_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/gateway_test.go", line: "auth: oauth", why: execHoldWhy},
	{path: "internal/runner/gateway_test.go", line: "agent.auth", why: execHoldWhy},
	{path: "internal/runner/gateway.go", line: "agent.auth cascade needs", why: execHoldWhy},
	{path: "internal/runner/agentenv_noauth_test.go", line: "Agent.Auth", why: execHoldWhy},
	{path: "internal/runner/exec_auth_hold_test.go", line: "agent.auth", why: execHoldWhy},
	{path: "internal/runner/noauth_model_path_test.go", line: "agent.auth", why: execHoldWhy},
	{path: "internal/runner/routing_internal_test.go", line: "agent.auth", why: execHoldWhy},
	{path: "internal/runner/service_auth_test.go", line: "agent.auth", why: execHoldWhy},
	{path: "internal/runner/workflowsecrets_test.go", line: "agent.auth", why: execHoldWhy},
	{path: "internal/runner/workflowsecrets_vertex_test.go", line: "agent.auth", why: execHoldWhy},
	{path: "internal/runner/lifted_readers_test.go", line: "agent.auth", why: execHoldWhy},
	{path: "internal/runner/cascade_notional_test.go", line: "agent.auth", why: execHoldWhy},
	{path: "internal/runner/backend_run_test.go", line: "auth: oauth", why: execHoldWhy},
	{path: "internal/runner/diagnose_test.go", line: "auth: oauth", why: execHoldWhy},
	{path: "internal/runner/layer_claim_test.go", line: "auth: oauth", why: execHoldWhy},
	{path: "internal/runner/model_tokens_test.go", line: "auth: oauth", why: execHoldWhy},
	{path: "internal/runner/policy_record_test.go", line: "auth: oauth", why: execHoldWhy},
	{path: "internal/runner/prflow_test.go", line: "auth: oauth", why: execHoldWhy},
	{path: "internal/runner/provider_policy_test.go", line: "auth: oauth", why: execHoldWhy},
	{path: "internal/runner/reviewmode_test.go", line: "auth: oauth", why: execHoldWhy},
	{path: "internal/runner/triage_stage_test.go", line: "auth: oauth", why: execHoldWhy},
	{path: "internal/runner/runner_test.go", line: "auth: oauth", why: execHoldWhy},
	{path: "internal/runner/gateway.go", line: "Use agent.auth api-key or oauth locally", why: execHoldWhy},
	{path: "internal/runner/runner.go", line: "rawAuth is the retired agent.auth", why: execHoldWhy},
	// The arms' own values in the fixture each test switches to: every one of
	// these is `strings.Replace(..., "auth: api-key", "auth: <arm>")` on the
	// shared fixture, which is the local run's arm and nothing else.
	{path: "internal/agent/env.go", line: "auth: api-key runs through the gateway", why: execHoldWhy},
	{path: "internal/runner/backend_run_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/cascade_notional_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/exec_auth_hold_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/gateway_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/lifted_readers_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/policy_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/provider_policy_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/shadow_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/stamp_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/triage_stage_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/triage_stage_test.go", line: "Contains(cfg, \"auth: vertex\")", why: execHoldWhy},
	{path: "internal/runner/workflowsecrets_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/workflowsecrets_vertex_test.go", line: "auth: api-key", why: execHoldWhy},
	// The runner suite's own fixture: the local arms above are switched out of
	// its baseline key, and every test that reads it reads a local run's file.
	{path: "testdata/fixture-repo/fugaro.yaml", line: "auth: api-key", why: execHoldWhy},
	// A harness fixture that is a local run of its own (runnertest sets
	// Local, and `internal/runner`'s harness says so in as many words): its
	// file's arm is the arm the run takes, so the line is load-bearing.
	{path: "ee/governance/runner_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/cachelink_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/layer_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/lockcache_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/provision_test.go", line: "auth: api-key", why: execHoldWhy},
	{path: "internal/runner/runnertest/runnertest_test.go", line: "auth: api-key", why: execHoldWhy},

	// -- A fixture cut from a repository that still writes the key, kept for
	//    the drop: the launch's own read of such a ref is what these exercise
	//    (D3762, RA20).
	{path: "internal/cli/cascade_test.go", line: "auth: cascade", why: "a launch fixture that still writes the key, which is the drop its address and mount tests exercise (D3762, RA20)"},
	{path: "internal/e2e/cloud_test.go", line: "auth: api-key", why: "the e2e fixture strips the key off the shared one, which is the drop a cloud ref reads (D3762, RA20)"},
	{path: "internal/e2e/verify_scope_test.go", line: "auth: api-key", why: "the scope rig's own file, cut with the key so the rig's strip has one to drop (D3762, RA20)"},
	{path: "internal/cli/config_status_test.go", line: "auth: api-key", why: "the fixture of the refusal: a local layer that still holds the retired key (#6720)"},
	{path: "internal/cli/config_status_test.go", line: "delete retired defaults.agent.auth", why: "the refusal's own words, which name the key to delete (#6720)"},
	{path: "internal/cli/chain_end_to_end_test.go", line: "auth: api-key", why: "the chain fixture's own file: the migration reads both sources out of it, and its bytes are pinned into the pause record fixtures (D3762, RA20)"},

	// -- RA21's two security documents still describe the runs by the retired
	//    key's values; the sweep found them once the values widened. Rewording
	//    them is RA21's own, pinned work (its acceptance names both files), so
	//    RA25 reports rather than edits them: the pull request's Deferred
	//    section carries them.
	{path: "SECURITY.md", line: "auth: vertex", why: "RA21's document still describes the runs by the retired values (follow-up: RA21's reword, pinned by internal/cli/docs_security_test.go)"},
	{path: "website/content/security.md", line: "auth: vertex", why: "RA21's document still describes the runs by the retired values (follow-up: RA21's reword, pinned by internal/cli/docs_security_test.go)"},
}

// execHoldWhy is the reason every entry of the exec hold carries (R8, D3764):
// a local `fugaro exec` routes exactly as on main until its own spec (O7) lands.
const execHoldWhy = "local exec routing: its own spec (owner 2026-12-05)"

// TestNoAgentAuthOutsideTheAllowList sweeps every tracked text file and fails on
// any line that names the retired key outside retiredAuthAllow, and on any
// allow-listed path or line that no longer matches (RA25, R6).
//
// The sweep is by line over the checkout, so it sees a comment and a
// fixture as well as code -- which is the point: release 2 is done when nothing
// a person or a program reads names the key any more.
//
// The files are the checkout's own list, not a walk: `reports/`, an installed
// `node_modules` and every other ignored artifact are not files of this
// repository and can carry any bytes.
func TestNoAgentAuthOutsideTheAllowList(t *testing.T) {
	const root = "../.."
	for i := range retiredAuthAllow {
		retiredAuthAllow[i].seen = false
	}

	var failures []string
	for _, rel := range sweptFiles(t, root) {
		if rel == "internal/config/retired_auth_guard_test.go" {
			continue // this file names the key throughout, on purpose
		}
		data, rerr := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if rerr != nil || isBinary(data) {
			continue
		}
		for n, line := range strings.Split(string(data), "\n") {
			if !namesRetiredAuth(line) {
				continue
			}
			if allowed, mark := retiredAuthAllowed(rel, line); allowed {
				if mark != nil {
					mark.seen = true
				}
				continue
			}
			failures = append(failures, fmt.Sprintf("%s:%d: %s", rel, n+1, strings.TrimSpace(line)))
		}
	}

	for _, e := range retiredAuthAllow {
		if !e.seen {
			t.Errorf("retiredAuthAllow allows %s (%s), and it names no retired auth any more: "+
				"a permission for a line that is gone hides the next trace added to that file -- drop it, "+
				"or fix the anchor, in the same change", entryLabel(e), e.why)
		}
	}
	if len(failures) > 0 {
		sort.Strings(failures)
		t.Errorf("the retired `agent.auth` is named outside the plan's allow-list (RA25, R6):\n  %s\n"+
			"release 2 is done when nothing names the key any more; a real remaining reader, fixture of a "+
			"refusal, or the exec hold goes in retiredAuthAllow with its line and its reason",
			strings.Join(failures, "\n  "))
	}
}

// sweptFiles is the files this check reads: the checkout's own list when git
// can answer -- tracked files and the untracked ones the ignore rules do not
// cover, so a generated report or an installed node_modules is no file of this
// repository and a read of one could differ between two checkouts of the same
// commit -- and the working tree otherwise. The paths come back relative to
// root, slash-separated and sorted.
func sweptFiles(t *testing.T, root string) []string {
	t.Helper()
	cmd := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	// No home directory and no system config: what the checkout holds must not
	// depend on the machine the check runs on.
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_OPTIONAL_LOCKS=0")
	if out, err := cmd.Output(); err == nil {
		var files []string
		for _, name := range strings.Split(string(out), "\x00") {
			if name != "" {
				files = append(files, name)
			}
		}
		if len(files) > 0 {
			sort.Strings(files)
			return files
		}
	}
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch filepath.Base(path) {
			case ".git", "node_modules", "reports", "dist", ".astro", ".next":
				return fs.SkipDir
			}
			return nil
		}
		files = append(files, filepath.ToSlash(strings.TrimPrefix(path, root+"/")))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	return files
}

// namesRetiredAuth answers whether a line names the key: the mention spellings,
// or one of A1's deleted Go symbols as a whole identifier.
func namesRetiredAuth(line string) bool {
	// Every pattern below holds "auth", and running them on every line of the
	// checkout takes 14 minutes under -race.
	if !strings.Contains(strings.ToLower(line), "auth") {
		return false
	}
	if mention.MatchString(line) {
		return true
	}
	for _, re := range goNameRes {
		if re.MatchString(line) {
			return true
		}
	}
	return false
}

// retiredAuthAllowed answers whether a matching line is allow-listed, returning
// the entry to mark seen for a line anchor (nil for the wholesale rules).
func retiredAuthAllowed(rel, line string) (bool, *authAllow) {
	for i := range retiredAuthAllow {
		e := &retiredAuthAllow[i]
		match := e.line == "" && inPath(rel, e.path) || e.line != "" && rel == e.path && strings.Contains(line, e.line)
		if match {
			return true, e
		}
	}
	if strings.HasPrefix(rel, "docs/") && !currentStateDocs[rel] {
		return true, nil
	}
	return false, nil
}

// inPath reports whether rel is the named file or under the named directory.
func inPath(rel, path string) bool {
	if strings.HasSuffix(path, "/") {
		return strings.HasPrefix(rel, path)
	}
	return rel == path
}

func entryLabel(e authAllow) string {
	if e.line == "" {
		return e.path
	}
	return e.path + " " + fmt.Sprintf("%q", e.line)
}

// isBinary reports whether data looks binary, so the sweep skips an image,
// archive or object file (whose bytes could contain any substring).
func isBinary(data []byte) bool {
	n := len(data)
	if n > 8192 {
		n = 8192
	}
	for _, b := range data[:n] {
		if b == 0 {
			return true
		}
	}
	return false
}
