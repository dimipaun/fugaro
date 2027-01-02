package cli

//fugaro:labels init

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/spf13/cobra"
	yaml "gopkg.in/yaml.v3"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/settings"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// init_policy_publish_test.go is the publish half of the policy stage
// (init_policy_publish.go): the node every run of the project is admitted by,
// built from the local config and written by the one command the user runs.

// staleBudgetNode is the node a release before this one left published: at the
// version this Fugaro writes, so nothing has to be migrated, carrying a
// per-run ceiling the local config no longer states. It is the state D854 is
// about — the node is at this version and is not what the file says.
func staleBudgetNode() map[string]any {
	return map[string]any{
		"mobile":                            defaultMobileNode(),
		projectpolicy.MobileCrashReportsKey: projectpolicy.DefaultMobileCrashReports,
		"version":                           projectpolicy.Version,
		"budget":                            map[string]any{"mode": "enforce", "per_run_usd": 9},
		"allow_repos":                       []string{"bitbucket/acme/other", "github/acme/app"},
		"accounts":                          fixtureSentinelAccounts(),
		"bitbucket_token":                   map[string]any{"allow_repos": []string{"bitbucket/acme/other"}, "proxy": true},
		"providers":                         fixtureProviders(),
	}
}

// TestUpdatePublishesThePolicyNodeWhenItIsUnpublished: the stage builds the
// node the local config states and writes it, so a config edit reaches every
// run of the project through the one command the user runs.
func TestUpdatePublishesThePolicyNodeWhenItIsUnpublished(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatalf("the check refused an installation whose node is unpublished: %v", err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the check says %s %q, want a pending publish", st.State, st.Detail)
	}
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the publish was refused: %v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if p.Budget.PerRunUSD != 5 || p.Budget.Mode != "enforce" {
		t.Errorf("the published budget is %+v, want the local config's mode and ceiling", p.Budget)
	}
	if p.Version != projectpolicy.Version {
		t.Errorf("the published node is version %d, want %d", p.Version, projectpolicy.Version)
	}
	// The allow-list the node carried is not rebuilt: a publish never re-adds
	// or drops a name (P4), and the seed is the first publish's business.
	if want := []string{"bitbucket/acme/other", "github/acme/app"}; len(p.AllowRepos) != len(want) {
		t.Errorf("allow_repos = %v, want the node's own list", p.AllowRepos)
	}
	// And the generation this machine's file is now written from is recorded,
	// so the next run can tell a local edit from another machine's publish
	// (D854).
	rec := recordedGeneration(t, f)
	if rec == "" {
		t.Errorf("the publish recorded no policy_generation in %s", f.path)
	}
}

// recordedGeneration is the generation the local config records as the one its
// own file was written from, read off the file the stage wrote.
func recordedGeneration(t *testing.T, f *projectFixture) string {
	t.Helper()
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	return lc.PolicyGeneration
}

// staleBudgetNodeAt is that node with another ceiling: what another writer's
// publish left behind while this run was in flight.
// defaultMobileNode is the mobile block a published node carries: the policy
// stage reports a node without one as a difference (it publishes O9's defaults
// into it), so a fixture node meant to be current in every other member has to
// state it.
func defaultMobileNode() map[string]any {
	raw, err := json.Marshal(projectpolicy.DefaultMobile())
	if err != nil {
		panic(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(err)
	}
	return out
}

func staleBudgetNodeAt(usd float64) map[string]any {
	n := staleBudgetNode()
	n["budget"] = map[string]any{"mode": "enforce", "per_run_usd": usd}
	return n
}

// nodeETag is the ETag the database holds the policy node at, read through a
// client of this test's own: the generation a run records is compared against
// this, and comparing it against the run's own read would pin nothing.
func nodeETag(t *testing.T, f *projectFixture) string {
	t.Helper()
	db, err := newBudgetClient(t.Context(), f.db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	etag, found, _, err := readPolicyNode(t.Context(), db, lc)
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatalf("no policy node at %s", projectpolicy.PathShared())
	}
	return etag
}

// blockBudgetConfig rewrites the fixture's budget block from the flow style
// projectConfigText writes into the block style one yamledit splice can reach
// into. It runs after the rig is built and before the stage plans anything, so
// the stage's own read of the config is the file this helper wrote.
func blockBudgetConfig(t *testing.T, f *projectFixture) {
	t.Helper()
	flow := "budget: { mode: enforce, per_run_usd: 5, firebase_project: proj-1234, rtdb_url: " + f.db.URL + " }"
	block := "budget:\n  mode: enforce\n  per_run_usd: 5\n  rtdb_url: " + f.db.URL + "\n  firebase_project: proj-1234"
	setConfig(t, f, func(s string) string {
		if !strings.Contains(s, flow) {
			t.Fatalf("the fixture's budget block is not the one this helper rewrites:\n%s", s)
		}
		return strings.Replace(s, flow, block, 1)
	})
}

// nodeCeiling is the per-run ceiling the published node carries.
func nodeCeiling(t *testing.T, f *projectFixture) float64 {
	t.Helper()
	return ceilingOn(t, f.db)
}

// accountMembersOn is the published node's account-choice members as the
// database stores the document: the project's default, and the stage accounts by
// stage. A member the node carries nothing for is left out, which is what a
// refusal that wrote nothing reads as.
func accountMembersOn(t *testing.T, db *gcpfake.RTDB) (string, map[string]string) {
	t.Helper()
	n, ok := db.Value(projectpolicy.PathShared()).(map[string]any)
	if !ok {
		t.Fatalf("the node at %s is %T (%v)", projectpolicy.PathShared(), db.Value(projectpolicy.PathShared()), db.Value(projectpolicy.PathShared()))
	}
	account, _ := n["default_claude_account"].(string)
	stages := map[string]string{}
	if raw, ok := n["claude_account_stages"].(map[string]any); ok {
		for stage, v := range raw {
			if name, ok := v.(string); ok {
				stages[stage] = name
			}
		}
	}
	return account, stages
}

// craftMembersOn is the published node's three craft members as one comparable
// line: encoding/json sorts the keys of every map it writes, so two documents
// carrying the same members print the same text whatever order they were built
// in. A member the node carries nothing for is left out, which is what a refusal
// that wrote nothing reads as.
func craftMembersOn(t *testing.T, db *gcpfake.RTDB) string {
	t.Helper()
	n, ok := db.Value(projectpolicy.PathShared()).(map[string]any)
	if !ok {
		t.Fatalf("the node at %s is %T (%v)", projectpolicy.PathShared(), db.Value(projectpolicy.PathShared()), db.Value(projectpolicy.PathShared()))
	}
	out := map[string]any{}
	for _, k := range []string{"crafts", "craft_credentials", "craft_pools"} {
		if v, ok := n[k]; ok {
			out[k] = v
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// ceilingOn is nodeCeiling for a database held without a fixture — the tests
// that hold the fake itself. The database hands numbers back as
// json.Number when the write came over HTTP and as float64 when the fake was
// seeded directly, and both shapes are read here.
func ceilingOn(t *testing.T, db *gcpfake.RTDB) float64 {
	t.Helper()
	n, ok := db.Value(projectpolicy.PathShared()).(map[string]any)
	if !ok {
		t.Fatalf("the node at %s is %T (%v)", projectpolicy.PathShared(), db.Value(projectpolicy.PathShared()), db.Value(projectpolicy.PathShared()))
	}
	b, ok := n["budget"].(map[string]any)
	if !ok {
		t.Fatalf("the node's budget is %T (%v)", n["budget"], n["budget"])
	}
	switch v := b["per_run_usd"].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case json.Number:
		usd, err := v.Float64()
		if err != nil {
			t.Fatalf("the node's budget.per_run_usd is not a number: %v", v)
		}
		return usd
	default:
		t.Fatalf("the node's budget.per_run_usd is %T (%v)", b["per_run_usd"], b["per_run_usd"])
		return 0
	}
}

// TestUpdatePolicyStageWritesNothingWhenTheNodeMatches: a node that carries
// what the local config states is left exactly as it is, down to the bytes —
// the stage is not a publisher that rewrites the document every run — and a
// file that already records the node's own generation is left as it is too.
// What the stage must not do is record nothing at all here: the record belongs
// to the agreement between the file and the node, so a stale or absent one is
// refreshed even when no node is written (see
// TestUpdatePolicyStageRecordsTheGenerationWhenTheNodeMatches).
func TestUpdatePolicyStageWritesNothingWhenTheNodeMatches(t *testing.T) {
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	before, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	// The explicit door records the generation of its own write, so the update
	// stage meets a file and a node that agree, with the generation already
	// recorded: the reference the stage must leave alone.
	if gen, want := recordedGeneration(t, f), nodeETag(t, f); gen != want {
		t.Fatalf("the publish recorded %q, want the node's own generation %q", gen, want)
	}
	// The rig writes the installation's firebase_project into the file, so the
	// reference for "the stage wrote nothing" is the file as the rig leaves it.
	h := newMigrationRig(t, f, &initOptions{})
	fileBefore, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}

	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Done {
		t.Fatalf("a node matching the local config is %s %q, want nothing to do", st.State, st.Detail)
	}
	if _, err := h.apply(t, true); err != nil {
		t.Fatal(err)
	}
	after, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("the node was rewritten:\nbefore %s\nafter  %s", before, after)
	}
	fileAfter, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if string(fileBefore) != string(fileAfter) {
		t.Errorf("a run with nothing to publish wrote the file:\nbefore %s\nafter  %s", fileBefore, fileAfter)
	}
	if gen := recordedGeneration(t, f); gen != nodeETag(t, f) {
		t.Errorf("the file records %q and the node is at %q: the run left the record disagreeing with the node", gen, nodeETag(t, f))
	}
}

// TestUpdatePolicyStageWritesUnderTheETag: the write carries the ETag the read
// returned, and it is held in flight here while another writer's node lands
// under it. A write that carried no precondition, or one made against an ETag
// read a second time on the way in, would overwrite a node it never read; this
// one is refused and the other writer's node stands. The hold is what makes the
// two writes overlap — without it the publish would simply have read a node
// that did not carry the change yet.
func TestUpdatePolicyStageWritesUnderTheETag(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	h := newMigrationRig(t, f, &initOptions{})
	if err := h.check(); err != nil {
		t.Fatal(err)
	}

	stamped, release := f.db.HoldNext(projectpolicy.PathShared())
	done := make(chan struct{})
	var out string
	var err error
	go func() {
		defer close(done)
		out, err = h.apply(t, true)
	}()
	<-stamped
	f.db.Set(projectpolicy.PathShared(), staleBudgetNodeAt(7))
	release()
	<-done

	if err == nil {
		t.Fatalf("the publish overwrote a node that moved while its write was in flight:\n%s", out)
	}
	if !strings.Contains(err.Error(), "changed since this publish read it") {
		t.Errorf("the refusal is not the ETag one: %v", err)
	}
	raw, jerr := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if jerr != nil {
		t.Fatal(jerr)
	}
	if !strings.Contains(string(raw), "7") {
		t.Errorf("the other writer's node is gone: %s", raw)
	}
}

// TestUpdatePolicyStageRefusesWhenTheNodeMovedUnderIt: the same guard, without
// the overlap — the node another writer published between the read the diff was
// made against and this apply. Nothing is written, and the node that stands is
// the other writer's, because the ETag this run read is no longer the node's.
func TestUpdatePolicyStageRefusesWhenTheNodeMovedUnderIt(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	h := newMigrationRig(t, f, &initOptions{})
	if err := h.check(); err != nil {
		t.Fatal(err)
	}
	f.db.Set(projectpolicy.PathShared(), staleBudgetNodeAt(7))

	out, err := h.apply(t, true)
	if err == nil {
		t.Fatalf("the publish overwrote a node that changed under it:\n%s", out)
	}
	if !strings.Contains(err.Error(), "changed since this publish read it") {
		t.Errorf("the refusal is not the ETag one, or it names the wrong write: %v", err)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Errorf("the node is version %d, want the version %d the other writer left", got, projectpolicy.Version)
	}
	if got := nodeCeiling(t, f); got != 7 {
		t.Errorf("the node's ceiling is %v: the other writer's value is gone", got)
	}
}

// TestUpdatePolicyStageRefusesWhenThePublishedGenerationIsNewer: D854. This
// machine's file records the generation its policy keys were written from, the
// node has moved past it — a second machine's publish, or the console — and the
// local config states something the node does not carry. Publishing from here
// would replace the newer node with an older file, so the stage refuses, prints
// the three-way state, and offers the re-seed instead: the file is written from
// the node, under the same confirmation, with a backup of what it replaced.
func TestUpdatePolicyStageRefusesWhenThePublishedGenerationIsNewer(t *testing.T) {
	f := newProjectFixture(t, "")
	setConfig(t, f, func(s string) string { return s + "policy_generation: etag-from-an-earlier-publish\n" })
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("a file behind the published node is %s %q, want the pending re-seed", st.State, st.Detail)
	}
	for _, want := range []string{"moved past the generation", "etag-from-an-earlier-publish"} {
		if !strings.Contains(st.Detail, want) {
			t.Errorf("the check does not name %q: %q", want, st.Detail)
		}
	}
	// The fixture's budget block is the flow style projectConfigText writes,
	// and a member inside a flow collection is one yamledit refuses to splice
	// (TestUpdatePolicyReseedRefusesAMemberItCannotSplice): the re-seed this
	// test is about is the one that lands.
	blockBudgetConfig(t, f)

	var log syncBuf
	h.s.e.r.detail = &log
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the refusal to publish over a newer node was not answerable: %v\n%s", err, out)
	}
	// The generation record is the log's, never the update screen's.
	record := "recorded the published policy node's generation"
	if strings.Contains(out, record) || !strings.Contains(log.String(), record) {
		t.Errorf("want %q in the log alone:\nscreen:\n%s\nlog:\n%s", record, out, log.String())
	}
	// The node is exactly as the other machine left it: nothing of this older
	// file was published.
	if got := nodeCeiling(t, f); got != 9 {
		t.Errorf("the node's ceiling is %v, want the other machine's 9", got)
	}
	// The file was re-seeded from it, under a backup of what it replaced.
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if lc.Budget == nil || lc.Budget.PerRunUSD != 9 {
		t.Errorf("the local config states %+v, want the published node's ceiling after the re-seed", lc.Budget)
	}
	backups, err := filepath.Glob(f.path + ".bak-*")
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) == 0 {
		t.Errorf("the re-seed replaced %s with no backup beside it", f.path)
	}
	for _, want := range []string{"re-seeded", "budget.per_run_usd"} {
		if !strings.Contains(out, want) {
			t.Errorf("the re-seed does not say %q:\n%s", want, out)
		}
	}
	// The three-way state points the way a re-seed moves the values — the node's
	// into this machine's file. The publish's own arrow would tell the operator
	// the reverse, which is the one thing the re-seed exists to stop.
	if !strings.Contains(out, "(this machine) re-seeded from") {
		t.Errorf("the re-seed does not say which way its values move:\n%s", out)
	}
	if strings.Contains(out, "(this machine) -> ") {
		t.Errorf("the re-seed is worded as a publish:\n%s", out)
	}
	// And the file's policy keys are now written from the generation that is
	// published, so the next run has nothing to refuse or to do.
	gen := recordedGeneration(t, f)
	if gen != nodeETag(t, f) {
		t.Errorf("policy_generation = %q, want the ETag the node is at (%q)", gen, nodeETag(t, f))
	}
	h.s.forget()
	st, err = h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Done {
		t.Errorf("the run after the re-seed is %s %q, want nothing to do", st.State, st.Detail)
	}
}

// TestUpdatePolicyPublishCarriesAKeyItDoesNotKnow: the publish builds the node
// from this machine's config, and keeps a newer Fugaro's key as it was.
func TestUpdatePolicyPublishCarriesAKeyItDoesNotKnow(t *testing.T) {
	f := newProjectFixture(t, "")
	node := staleBudgetNode()
	node["future_block"] = map[string]any{"a": 1}
	f.db.Set(projectpolicy.PathShared(), node)
	before := nodeETag(t, f)
	if out, err := newMigrationRig(t, f, &initOptions{}).apply(t, true); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if nodeETag(t, f) == before {
		t.Fatal("the stage published nothing")
	}
	if raw := nodeJSON(t, f, projectpolicy.PathShared()); !strings.Contains(raw, `"future_block":{"a":1}`) {
		t.Errorf("the publish dropped or changed the key:\n%s", raw)
	}
}

// TestUpdatePolicyReseedRefusesAMemberItCannotSplice: the re-seed writes the
// published node's values with yamledit, one splice per member, and a member
// the editor cannot place is one it refuses rather than rewrites around: a
// budget block written in flow style takes a scalar splice now, but a list the
// block does not hold yet would be a flow sequence inside a flow mapping, which
// stays refused.
//
// The members it could splice are written all the same — the refusal names them
// — and the generation is not: a file left holding the older value for a member
// the refusal does not name is one the publish it recommends carries back over
// the newer node, and a file whose record named a generation while a member was
// still behind is the baseline D854 exists to prevent. The node itself is not
// written either: the run returns on the error.
func TestUpdatePolicyReseedRefusesAMemberItCannotSplice(t *testing.T) {
	f := newProjectFixture(t, "")
	setConfig(t, f, func(s string) string {
		// A list of the file's own, in the inline block no edit splices into.
		s = strings.Replace(s, "budget: { ", "budget: { allowed_models: [claude-opus-5-6], ", 1)
		return s + "policy_generation: etag-from-an-earlier-publish\n"
	})
	node := staleBudgetNode()
	node["budget"] = map[string]any{"mode": "enforce", "per_run_usd": 9, "allowed_models": []string{"claude-sonnet-5-5"}}
	f.db.Set(projectpolicy.PathShared(), node)
	h := newMigrationRig(t, f, &initOptions{})
	before, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}

	out, err := h.apply(t, true)
	if err == nil {
		t.Fatalf("the re-seed wrote a member it cannot splice:\n%s", out)
	}
	for _, want := range []string{
		"budget.allowed_models",
		"cannot be re-seeded",
		"the node's own values for budget.per_run_usd were written there and no generation was recorded",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	after, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) == string(after) {
		t.Error("the file is unchanged: the member the re-seed could splice was dropped instead of written")
	}
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if lc.Budget.PerRunUSD != 9 {
		t.Errorf("the file's budget.per_run_usd is %v, want the node's 9 before the publish is recommended", lc.Budget.PerRunUSD)
	}
	if gen := recordedGeneration(t, f); gen != "etag-from-an-earlier-publish" {
		t.Errorf("policy_generation = %q: the refusal recorded a generation for a file it did not finish writing", gen)
	}
	if got := nodeCeiling(t, f); got != 9 {
		t.Errorf("the node's ceiling is %v, want the other machine's 9: the publish was made anyway", got)
	}
	if backups, err := filepath.Glob(f.path + ".bak-*"); err != nil {
		t.Fatal(err)
	} else if len(backups) == 0 {
		t.Error("the spliced member was written with no backup of the file it replaced")
	}
}

// TestUpdatePolicyReseedRefusalNamesThePublishForAnAccountKey: the members a
// re-seed cannot write are two kinds, and the sentence written for one is the
// wrong remedy for the other. An account choice has no published value a hand
// edit could put into the file — the local config is its only store — and
// `fugaro update` run again refuses this same file (publishPlanFor's generation
// check), so a refusal that named only the hand edit and the update would leave
// the operator exactly where the refusal found them. `fugaro project policy
// publish` is the command that writes those members to the node, and it is the
// one this sentence has to name.
//
// The node here also differs on a member the re-seed can splice (base_branch),
// because that publish builds the node from this file: a refusal that dropped
// the splicable member and recommended the publish would have the operator write
// this file's older base_branch over the newer node's — the overwrite D854
// refuses, made by the command the refusal recommends. The member is written
// into the file before the publish is named, and the refusal says which one.
func TestUpdatePolicyReseedRefusalNamesThePublishForAnAccountKey(t *testing.T) {
	f := newProjectFixture(t, "")
	setConfig(t, f, func(s string) string { return s + "policy_generation: etag-from-an-earlier-publish\n" })
	node := staleBudgetNode()
	node["default_claude_account"] = "team-b"
	node["base_branch"] = "develop"
	f.db.Set(projectpolicy.PathShared(), node)
	h := newMigrationRig(t, f, &initOptions{})

	out, err := h.apply(t, true)
	if err == nil {
		t.Fatalf("the re-seed carried an account key it cannot splice:\n%s", out)
	}
	for _, want := range []string{
		"default_claude_account",
		"`fugaro project policy publish`",
		"`fugaro settings set default_claude_account <name>`",
		"the node's own values for budget.per_run_usd, base_branch were written there and no generation was recorded",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "put the published values") {
		t.Errorf("the refusal sends an account key to a hand edit, and there is no published value for one: %v", err)
	}
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if lc.BaseBranch != "develop" {
		t.Errorf("base_branch = %q, want the node's %q: the publish the refusal recommends would carry this file's stale branch over the newer node", lc.BaseBranch, "develop")
	}
	if gen := recordedGeneration(t, f); gen != "etag-from-an-earlier-publish" {
		t.Errorf("policy_generation = %q: the refusal recorded a generation for a file that still differs from the node", gen)
	}
}

// TestUpdatePolicyReseedRefusalOrdersTheHandEditBeforeThePublish: when the
// members it cannot write are of both kinds, the sentence names two remedies
// and their order is the whole of their being safe. The publish builds the node
// from this file, so a publish made before the hand edits writes this file's
// older values for those members over the node's — the overwrite D854 refuses,
// made by the command the refusal just recommended. The remedy that reads first
// is therefore the one to run first, and the sentence says so.
func TestUpdatePolicyReseedRefusalOrdersTheHandEditBeforeThePublish(t *testing.T) {
	f := newProjectFixture(t, "")
	setConfig(t, f, func(s string) string {
		// A list of the file's own, in the inline block no edit splices into.
		s = strings.Replace(s, "budget: { ", "budget: { allowed_models: [claude-opus-5-6], ", 1)
		return s + "policy_generation: etag-from-an-earlier-publish\n"
	})
	node := staleBudgetNode()
	node["budget"] = map[string]any{"mode": "enforce", "per_run_usd": 9, "allowed_models": []string{"claude-sonnet-5-5"}}
	node["default_claude_account"] = "team-b"
	f.db.Set(projectpolicy.PathShared(), node)
	h := newMigrationRig(t, f, &initOptions{})

	out, err := h.apply(t, true)
	if err == nil {
		t.Fatalf("the re-seed carried members it cannot splice:\n%s", out)
	}
	msg := err.Error()
	for _, want := range []string{
		"put the published values of budget.allowed_models",
		"once this file states the node's own values for the members above",
		"would write this file's older values for them over the node's",
		"`fugaro project policy publish`",
		"the node's own values for budget.per_run_usd were written there and no generation was recorded",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if hand, publish := strings.Index(msg, "put the published values"), strings.Index(msg, "publish it with"); hand < 0 || publish < 0 || hand > publish {
		t.Errorf("the two remedies are not in the order that keeps the file safe (hand edit at %d, publish at %d): %v", hand, publish, err)
	}
}

// TestProjectPolicyPublishRecordsTheGenerationOfItsOwnWrite: the explicit door
// writes one node, so it keeps the record the stage keeps (D854), in the file it
// built that node from. The record is what the operator's next config edit is
// read against: a door that recorded nothing would refuse that edit against the
// node it had just written, and offer a re-seed as the way out that would revert
// the edit.
func TestProjectPolicyPublishRecordsTheGenerationOfItsOwnWrite(t *testing.T) {
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if gen, want := recordedGeneration(t, f), nodeETag(t, f); gen != want {
		t.Errorf("policy_generation = %q, want the ETag of the node the door wrote (%q)", gen, want)
	}

	// The operator's next edit. The node the door wrote is the generation the
	// file is written from, so this is the publish it asks for — not the state
	// that refuses it and hands back a re-seed of the file over the edit. The
	// edit raises the ceiling, which is D846's direction, so it is typed.
	setConfig(t, f, func(s string) string { return strings.Replace(s, "per_run_usd: 5", "per_run_usd: 7", 1) })
	h := typedRig(t, f)
	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo || !strings.Contains(st.Detail, "the local config states what the published policy does not carry") {
		t.Fatalf("the edit after the door's own publish is %s %q, want the publish it asks for", st.State, st.Detail)
	}
	if out, err := h.apply(t, false); err != nil {
		t.Fatalf("the edit after the door's own publish was refused: %v\n%s", err, out)
	}
	if got := nodeCeiling(t, f); got != 7 {
		t.Errorf("the node's ceiling is %v, want the edit's 7", got)
	}
}

// reposDoorThenEdit is the three allow-list doors' one test: the node is
// published, the door edits the allow-list, one member of the config is edited,
// and the stage is asked what it makes of that edit. The edit changes one member
// of the config, so the answer must be the publish it asks for — not the
// generation refusal with a re-seed of the file over it, which is what a record
// left behind by the door leaves the operator with.
//
// The allow-list edit is a PutIfMatch of the whole node, so the node's
// generation — the ETag of the document, which is what the record holds — moves
// exactly as a publish's does.
func reposDoorThenEdit(t *testing.T, door func(t *testing.T, f *projectFixture)) {
	t.Helper()
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	door(t, f)
	if gen, want := recordedGeneration(t, f), nodeETag(t, f); gen != want {
		t.Fatalf("policy_generation = %q, want the generation the allow-list edit wrote (%q)", gen, want)
	}

	setConfig(t, f, func(s string) string { return strings.Replace(s, "per_run_usd: 5", "per_run_usd: 7", 1) })
	h := typedRig(t, f)
	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo || !strings.Contains(st.Detail, "the local config states what the published policy does not carry") {
		t.Fatalf("the edit after the allow-list write is %s %q, want the publish it asks for", st.State, st.Detail)
	}
	if out, err := h.apply(t, false); err != nil {
		t.Fatalf("the edit after the allow-list write was refused: %v\n%s", err, out)
	}
	if got := nodeCeiling(t, f); got != 7 {
		t.Errorf("the node's ceiling is %v, want the edit's 7", got)
	}
}

func TestReposAddThenEditThenUpdatePublishes(t *testing.T) {
	reposDoorThenEdit(t, func(t *testing.T, f *projectFixture) {
		if _, _, err := execute(t, "project", "repos", "add", "github/acme/new", "--allow-list-only"); err != nil {
			t.Fatal(err)
		}
	})
}

func TestReposRmThenEditThenUpdatePublishes(t *testing.T) {
	reposDoorThenEdit(t, func(t *testing.T, f *projectFixture) {
		typed(t)
		if _, _, err := executeStdin(t, "aurora\n", "project", "repos", "rm", "github/acme/app"); err != nil {
			t.Fatal(err)
		}
	})
}

func TestReposSyncThenEditThenUpdatePublishes(t *testing.T) {
	reposDoorThenEdit(t, func(t *testing.T, f *projectFixture) {
		typed(t)
		newSyncRig(t, "acme/app", "Acme/New")
		if _, _, err := executeStdin(t, "aurora\n", "project", "sync", "--github-app-id", "12345", "--github-app-key"); err != nil {
			t.Fatal(err)
		}
	})
}

// TestReposAddLeavesAStaleRecordStale is the other half of that rule: the door
// records the generation it wrote only when this machine's file was written from
// the one it wrote against. A file that already names another generation is one
// whose keys are older than the node — another machine published in between —
// and refreshing the record there would hide exactly what D854's refusal exists
// to catch: the operator's next edit would publish an older file over a newer
// node, with no question asked.
func TestReposAddLeavesAStaleRecordStale(t *testing.T) {
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	// Another machine's publish: the node moves to a generation this file does
	// not name.
	stale := recordedGeneration(t, f)
	f.db.Set(projectpolicy.PathShared(), staleBudgetNodeAt(9))
	if now := nodeETag(t, f); now == stale {
		t.Fatalf("the other machine's node carries the generation this file records (%q): nothing is stale in this fixture", now)
	}
	out, _, err := execute(t, "project", "repos", "add", "github/acme/new", "--allow-list-only")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if gen := recordedGeneration(t, f); gen != stale {
		t.Errorf("policy_generation = %q, want the stale %q left as it is: a record written here would hide the other machine's publish from the next update", gen, stale)
	}

	// And the edit after it is the refusal D854 answers, not a publish over the
	// newer node.
	setConfig(t, f, func(s string) string { return strings.Replace(s, "per_run_usd: 5", "per_run_usd: 7", 1) })
	h := newMigrationRig(t, f, &initOptions{})
	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo || !strings.Contains(st.Detail, "moved past the generation") {
		t.Fatalf("the edit after the stale record is %s %q, want the generation refusal", st.State, st.Detail)
	}
	// With the flow splice the re-seed can run under --yes: it is a write to the
	// local file (with a backup), never to the node, so what this pins is the
	// node, whatever the re-seed does to the file.
	_, _ = h.apply(t, true)
	if got := nodeCeiling(t, f); got != 9 {
		t.Errorf("the node's ceiling is %v, want the other machine's 9: the file's edit was published over it", got)
	}
}

// TestProjectPolicyPublishSaysTheWriteLandedWhenItCannotRecord: the record is
// made after the write, so every way the record can fail is a way that leaves
// the node moved. The door reports the failure — the operator has to put the two
// back in step — and the failure has to carry that fact: a sentence that read as
// a publish that failed would send them looking for a write that is already
// there, and the file's own next edit is the one that pays for it. The read-back
// is the read that fails here: it is denied while it is in flight, which is the
// shape of a database that stops answering between the two requests.
func TestProjectPolicyPublishSaysTheWriteLandedWhenItCannotRecord(t *testing.T) {
	f := newProjectFixture(t, "")
	// Three requests to the node, in order: the publish's own read, the write,
	// and the read the generation is recorded from.
	stampedRead, releaseRead := f.db.HoldNext(projectpolicy.PathShared())
	stampedWrite, releaseWrite := f.db.HoldNext(projectpolicy.PathShared())
	stampedRecord, releaseRecord := f.db.HoldNext(projectpolicy.PathShared())
	done := make(chan struct{})
	var out string
	var err error
	go func() {
		defer close(done)
		out, _, err = execute(t, "project", "policy", "publish")
	}()
	<-stampedRead
	releaseRead()
	<-stampedWrite
	releaseWrite()
	<-stampedRecord
	f.db.DenyRead(projectpolicy.PathShared())
	releaseRecord()
	<-done

	if err == nil {
		t.Fatalf("the publish claimed a record it could not make:\n%s", out)
	}
	if !strings.Contains(err.Error(), "was written, but the generation to record") {
		t.Errorf("the failure does not say the node was written: %v", err)
	}
	if !strings.Contains(out, "set "+projectpolicy.PathShared()) {
		t.Errorf("the door does not show the write that landed:\n%s", out)
	}
	if got := nodeCeiling(t, f); got != 5 {
		t.Errorf("the node's ceiling is %v, want the door's 5: the write this failure is about did not land", got)
	}
	if gen := recordedGeneration(t, f); gen != "" {
		t.Errorf("policy_generation = %q: a generation was recorded for a read that failed", gen)
	}
}

// TestUpdatePolicyStageRefreshesAStaleRecordWhenTheNodeMatches: the record
// belongs to the agreement between the file and the node, not to this run's own
// write. A file whose policy keys are exactly what the node carries, whose
// record names another generation — an earlier release's migration-only write,
// the explicit door's publish, a hand-fixed re-seed refusal — is the state that
// refuses the operator's next legitimate edit and offers a re-seed of the file
// over it. So the run refreshes the record, writes no node, and every other byte
// of the file stays where it is.
func TestUpdatePolicyStageRefreshesAStaleRecordWhenTheNodeMatches(t *testing.T) {
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	gen := recordedGeneration(t, f)
	if gen == "" {
		t.Fatal("the door recorded no generation, so this test is not about a stale record")
	}
	setConfigJoined(t, f.path, func(s string) string {
		return strings.Replace(s, "policy_generation: "+gen, "policy_generation: etag-from-an-earlier-publish", 1)
	})
	before, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("a file whose record names another generation is %s %q, want the record it asks for", st.State, st.Detail)
	}
	for _, want := range []string{"carries what the local config states", "etag-from-an-earlier-publish", nodeETag(t, f)} {
		if !strings.Contains(st.Detail, want) {
			t.Errorf("the check does not say %q: %q", want, st.Detail)
		}
	}
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the record was not refreshed: %v\n%s", err, out)
	}
	if gen, want := recordedGeneration(t, f), nodeETag(t, f); gen != want {
		t.Errorf("policy_generation = %q, want the generation of the node it agrees with (%q)", gen, want)
	}
	after, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("the node was written for a record that belongs to the file:\nbefore %s\nafter  %s", before, after)
	}
	if len(out) == 0 || !strings.Contains(out, "recorded the published policy node's generation") {
		t.Errorf("the run does not say what it recorded:\n%s", out)
	}
	if backups, err := filepath.Glob(f.path + ".bak-*"); err != nil {
		t.Fatal(err)
	} else if len(backups) == 0 {
		t.Errorf("the record replaced %s with no backup beside it", f.path)
	}

	h.s.forget()
	st, err = h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Done {
		t.Errorf("the run after the refresh is %s %q, want nothing to do", st.State, st.Detail)
	}
}

// TestUpdatePolicyRecordsTheGenerationOfAMigrationOnlyWrite: the migration
// writes the same node the publish writes, so the record follows it too. A run
// that recorded only when it published would leave the file behind the node it
// had just migrated, and the operator's next edit refused against it.
func TestUpdatePolicyRecordsTheGenerationOfAMigrationOnlyWrite(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	if gen := recordedGeneration(t, f); gen != "" {
		t.Fatalf("the fixture records a generation (%q) and this test is about a file that records none", gen)
	}
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(st.Detail, "is version 3 and this Fugaro writes version") {
		t.Fatalf("the check is %q, want the migration's own line: this test is about a run that publishes nothing", st.Detail)
	}
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Fatalf("the node is version %d, want %d", got, projectpolicy.Version)
	}
	if gen, want := recordedGeneration(t, f), nodeETag(t, f); gen != want {
		t.Errorf("policy_generation = %q, want the generation of the node this run migrated to (%q)", gen, want)
	}
}

// TestUpdatePolicyReseedWithAMigrationRecordsTheGenerationItWrote: D854's
// re-seed and a pending migration are one run, and the record belongs to the
// node the run ends at. A run that recorded the generation the file was
// re-seeded from would leave the file naming the node as it was before its own
// write — and the next edit refused against the node this very run wrote.
func TestUpdatePolicyReseedWithAMigrationRecordsTheGenerationItWrote(t *testing.T) {
	f := newProjectFixture(t, "")
	setConfig(t, f, func(s string) string { return s + "policy_generation: etag-from-an-earlier-publish\n" })
	f.db.Set(projectpolicy.PathShared(), derivedV3Node(map[string]any{
		"budget": map[string]any{"mode": "enforce", "per_run_usd": 9},
	}))
	h := newMigrationRig(t, f, &initOptions{})
	// The fixture's budget block is the flow style projectConfigText writes, and
	// a member inside a flow collection is one yamledit refuses to splice: the
	// re-seed this test is about is the one that lands.
	blockBudgetConfig(t, f)

	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo || !strings.Contains(st.Detail, "moved past the generation") {
		t.Fatalf("a file behind a node that is also older than this version is %s %q, want the re-seed it asks for", st.State, st.Detail)
	}
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the re-seed and the migration did not finish: %v\n%s", err, out)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Fatalf("the node is version %d, want %d: the migration beside the re-seed never ran", got, projectpolicy.Version)
	}
	if gen, want := recordedGeneration(t, f), nodeETag(t, f); gen != want {
		t.Errorf("policy_generation = %q, want the generation of the node this run wrote (%q)", gen, want)
	}

	// The operator's next edit is read against the node this run wrote: the file
	// and this node agree, and the node has a new ETag, so nothing may refuse it.
	h.s.forget()
	st, err = h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Done {
		t.Errorf("the run after the re-seed and the migration is %s %q, want nothing to do", st.State, st.Detail)
	}
}

// TestUpdatePolicyReseedLetsTheDerivedAccountsBlockMoveOn: the accounts block is
// the one member of the drift a publish DERIVES and no key of this file holds,
// so a re-seed has no shape to write it into — and the file already holds its
// sources (claude_accounts, project_secrets and the repositories' own
// providers), so the next publish derives the block from the file this run
// leaves. A re-seed that refused the member instead would send the operator to a
// hand edit for a key that does not exist, and that refusal is the one that stops
// `fugaro update` — the command that is the whole upgrade (the 2026-12-08 stall,
// R4b). The node here is the state that reaches it: an accounts block naming a
// reach this file's repositories cannot derive.
//
// The generation is recorded all the same. The file is the node's own on every
// member the re-seed has a shape for, so the run leaves it written from this
// node — and a record left at the older generation would refuse the operator's
// own next edit against the node this very run re-seeded from.
func TestUpdatePolicyReseedLetsTheDerivedAccountsBlockMoveOn(t *testing.T) {
	f := newProjectFixture(t, "")
	setConfig(t, f, func(s string) string { return s + "policy_generation: etag-from-an-earlier-publish\n" })
	node := staleBudgetNodeAt(5)
	accounts := fixtureSentinelAccounts()
	accounts[config.AnthropicKeyAccount] = map[string]any{"allow_repos": []string{"github/acme/nowhere"}}
	node["accounts"] = accounts
	f.db.Set(projectpolicy.PathShared(), node)
	h := newMigrationRig(t, f, &initOptions{})

	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	var members []string
	for _, d := range policyConfigDrift(lc, publishedPolicy(t, f), nil) {
		members = append(members, d.Member)
	}
	if !slices.Equal(members, []string{"accounts"}) {
		t.Fatalf("the fixture's drift is %v, want the derived accounts block alone: this test is about the one member a re-seed cannot write", members)
	}

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the re-seed refused the block a publish derives: %v\n%s", err, out)
	}
	if gen, want := recordedGeneration(t, f), nodeETag(t, f); gen != want {
		t.Errorf("policy_generation = %q, want the generation of the node this run re-seeded from (%q)", gen, want)
	}
}

// TestUpdatePolicyReseedSplicesAModelPriceEdit is #6950's own case: a price edit
// on a machine whose file records a generation the node has moved past is
// re-seeded from the node, not refused. The member had no case in the re-seed,
// so the run ended in "cannot be re-seeded ... by one edit" and wrote nothing;
// now the node's prices are written into the file whole, and the generation the
// file is from is recorded over a file that is the node's own on the member.
func TestUpdatePolicyReseedSplicesAModelPriceEdit(t *testing.T) {
	f := newProjectFixture(t, "")
	setConfig(t, f, func(s string) string {
		return s + "model_prices:\n  claude-sonnet-5-5:\n    input_per_m: 1\n    output_per_m: 2\npolicy_generation: etag-from-an-earlier-publish\n"
	})
	node := staleBudgetNodeAt(5)
	node["model_prices"] = map[string]any{"claude-sonnet-5-5": map[string]any{"input_per_m": 3, "output_per_m": 15}}
	f.db.Set(projectpolicy.PathShared(), node)
	h := newMigrationRig(t, f, &initOptions{})

	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	var members []string
	for _, d := range policyConfigDrift(lc, publishedPolicy(t, f), nil) {
		members = append(members, d.Member)
	}
	if !slices.Equal(members, []string{"model_prices"}) {
		t.Fatalf("the fixture's drift is %v, want the price edit alone: this test is about the member #6950 named", members)
	}

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the re-seed of a price edit was refused: %v\n%s", err, out)
	}
	if gen, want := recordedGeneration(t, f), nodeETag(t, f); gen != want {
		t.Errorf("policy_generation = %q, want the generation of the node this run re-seeded from (%q)", gen, want)
	}
	got, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if e := got.ModelPrices["claude-sonnet-5-5"]; e.InputPerM == nil || *e.InputPerM != 3 || e.OutputPerM == nil || *e.OutputPerM != 15 {
		t.Errorf("the file's price is %+v, want the node's 3/15", e)
	}
}

// TestAModelPriceEditOnABehindFileIsKeptAndNotLive is #6950's case as the
// command that makes the edit reaches it: `models price set` on a file the
// published node has moved past is re-seeded from the node, the entry the
// command wrote stays in the file, and the command ends on the sentence that
// says the change is not live — not on the claim that the node carries it. The
// node does not carry the entry until a publish does, so the step stays owed
// (D1575) and the re-seed writes the node's own prices around the entry rather
// than over it.
func TestAModelPriceEditOnABehindFileIsKeptAndNotLive(t *testing.T) {
	f := collectionFixture(t)
	n := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	n["model_prices"] = map[string]any{"vendor%2Fold": map[string]any{"input_per_m": 1.5, "output_per_m": 2.0}}
	f.db.Set(projectpolicy.PathShared(), n)

	out, errOut, err := execute(t, "models", "price", "set", "vendor/new", "--input-per-m", "1", "--output-per-m", "2")
	if err == nil || !strings.Contains(err.Error(), "is saved and is not live yet") {
		t.Fatalf("err = %v, want the sentence that says the price is not live\n%s\n%s", err, out, errOut)
	}
	if strings.Contains(out, "no further command is needed") {
		t.Errorf("the command says the node carries a price it did not publish:\n%s", out)
	}
	got := readFileString(t, f.cfg)
	if !strings.Contains(got, "vendor/new") {
		t.Errorf("the re-seed lost the entry the command wrote:\n%s", got)
	}
	if !strings.Contains(got, "vendor/old") || !strings.Contains(got, "1.5") {
		t.Errorf("the re-seed did not write the node's own price:\n%s", got)
	}
	// The generation the file is now from is recorded all the same: the file's
	// other keys are the node's own, and without the record the next run's
	// re-seed would write the node's block over the entry this one kept.
	cfg, err := localcfg.Load(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PolicyGeneration == "" {
		t.Errorf("the re-seed recorded no generation, so the entry it kept stands only until the next run:\n%s", got)
	}
}

// TestUpdatePolicyStageAdoptsTheGenerationWhenNothingIsRecorded: the other half
// of D854, and the state of every installation before its first publish of this
// release — a file that records no generation has no baseline to compare
// against, so refusing would ask a question with no information in it. The run
// publishes, and records the generation it read as the one the file it wrote is
// now from.
func TestUpdatePolicyStageAdoptsTheGenerationWhenNothingIsRecorded(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	h := newMigrationRig(t, f, &initOptions{})
	if gen := recordedGeneration(t, f); gen != "" {
		t.Fatalf("the fixture records a generation (%q) and this test is about a file that records none", gen)
	}

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("a file with no baseline refused to adopt the published node: %v\n%s", err, out)
	}
	// The adoption is said: it is the answer to the question a reader of the
	// file has afterwards — where the generation that appeared in it came from.
	if !strings.Contains(out, "adopts the one it publishes") {
		t.Errorf("the run does not say it adopted the published node's generation:\n%s", out)
	}
	if got := nodeCeiling(t, f); got != 5 {
		t.Errorf("the node's ceiling is %v, want the local config's 5", got)
	}
	if gen, want := recordedGeneration(t, f), nodeETag(t, f); gen != want {
		t.Errorf("policy_generation = %q, want the ETag the published node is at (%q)", gen, want)
	}

	// A second run: the file's keys are what the node carries and its record is
	// the node's own generation, so there is nothing to publish again.
	before, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	h.s.forget()
	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Done {
		t.Errorf("the run after the adoption is %s %q, want nothing to do", st.State, st.Detail)
	}
	if _, err := h.apply(t, true); err != nil {
		t.Fatal(err)
	}
	after, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("the second run rewrote the node:\nbefore %s\nafter  %s", before, after)
	}
}

// TestUpdatePolicyStageAppliesNothingInAnAgentSessionEvenWithYes: the publish
// half of the refusal the migration half already holds
// (TestUpdatePolicyMigrationRefusedInAgentSession), and the half a scripted
// session would reach first: a config edit with a node that carries the old
// value needs no migration at all. --yes is the flag a script passes, and it is
// not a way past this: the write is the operator's, and the file's own record of
// the generation is not written either.
func TestUpdatePolicyStageAppliesNothingInAnAgentSessionEvenWithYes(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	h := newMigrationRig(t, f, &initOptions{})
	t.Setenv("CLAUDECODE", "1")

	before, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	out, err := h.apply(t, true)
	var ae *initflow.AgentError
	if !errors.As(err, &ae) {
		t.Fatalf("a coding agent's session published the policy with --yes: %v\n%s", err, out)
	}
	if ae.Marker == "" || !strings.Contains(err.Error(), "coding agent") {
		t.Errorf("the refusal does not say why: %v", err)
	}
	after, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("the node was written in a coding agent's session:\nbefore %s\nafter  %s", before, after)
	}
	if gen := recordedGeneration(t, f); gen != "" {
		t.Errorf("a coding agent's session recorded policy_generation = %q", gen)
	}
}

// TestUpdateStageAndTheExplicitDoorBuildTheSameNode: the stage and
// `fugaro project policy publish` write one node from one local config, byte for
// byte. They are two doors onto the same build (policyNodeForPublish), and a
// second build path appearing later is a node whose shape depends on which door
// the operator came through.
func TestUpdateStageAndTheExplicitDoorBuildTheSameNode(t *testing.T) {
	stage := newProjectFixture(t, "")
	stage.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	h := newMigrationRig(t, stage, &initOptions{})
	if out, err := h.apply(t, true); err != nil {
		t.Fatalf("the stage refused to publish: %v\n%s", err, out)
	}

	door := newProjectFixture(t, "")
	door.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}

	byStage := nodeJSON(t, stage, projectpolicy.PathShared())
	byDoor := nodeJSON(t, door, projectpolicy.PathShared())
	if byStage != byDoor {
		t.Errorf("the two doors built two nodes from one config:\nupdate   %s\npublish  %s", byStage, byDoor)
	}
}

// TestInstallationAtThePreviousVersionConvergesPolicyStage: the HARD RULE's own
// test for this stage. An installation whose node predates this release ends the
// update with it at this version, carrying what the local config states, and the
// run after that writes nothing at all: `fugaro update` is the whole upgrade,
// and running it again is not a second repair. The node here has both halves
// pending — the version move and a member the config states otherwise — and they
// are one write.
func TestInstallationAtThePreviousVersionConvergesPolicyStage(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), derivedV3Node(map[string]any{
		"budget": map[string]any{"mode": "enforce", "per_run_usd": 9},
	}))
	h := newMigrationRig(t, f, &initOptions{})

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("an installation at the previous version did not converge: %v\n%s", err, out)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Fatalf("the node is version %d after the update, want %d", got, projectpolicy.Version)
	}
	if got := nodeCeiling(t, f); got != 5 {
		t.Errorf("the node's ceiling is %v, want the local config's 5", got)
	}
	// The allow-list the node carried is the node's own (P4): the migration and
	// the publish are not a re-seed of it.
	p := publishedPolicy(t, f)
	if want := []string{"github/acme/app", "github/acme/hand-added"}; len(p.AllowRepos) != len(want) {
		t.Errorf("allow_repos = %v, want the node's own list %v", p.AllowRepos, want)
	}
	if gen := recordedGeneration(t, f); gen != nodeETag(t, f) {
		t.Errorf("policy_generation = %q, want the ETag the node is at (%q)", gen, nodeETag(t, f))
	}

	settled, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	h.s.forget()
	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Done {
		t.Errorf("the converged installation is %s %q, want nothing to do", st.State, st.Detail)
	}
	if _, err := h.apply(t, true); err != nil {
		t.Fatal(err)
	}
	after, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	if string(settled) != string(after) {
		t.Errorf("a second update rewrote the converged node:\nbefore %s\nafter  %s", settled, after)
	}
}

// convergeJSONOf reads the --json result out of a run's whole stdout. The
// document is the tail of it (initRun.printResult writes it last, indented two
// spaces) and the stages print their own diffs ahead of it, so decoding the
// stream from its first byte makes a stage that printed where it should have
// skipped fail as malformed JSON instead of as the state it is — which is the
// assertion this helper exists for.
func convergeJSONOf(t *testing.T, out string) convergeJSON {
	t.Helper()
	start := 0
	if i := strings.LastIndex(out, "\n{"); i >= 0 {
		start = i + 1
	} else if !strings.HasPrefix(out, "{") {
		t.Fatalf("the run printed no JSON result:\n%s", out)
	}
	var res convergeJSON
	if err := json.Unmarshal([]byte(out[start:]), &res); err != nil {
		t.Fatalf("the tail of the run's output is not the JSON result (%v):\n%s", err, out)
	}
	return res
}

// TestUpdatePolicyPublishSkipsTheDatabaseTheRulesStageSkips: the publish half
// holds #1460's adoption gate, and it holds the same one the migration half
// does. The node here is already at this version and the local config states
// something it does not carry, so nothing but the publish would write: a
// publish that opened a path of its own — its own gate, its own read — is the
// second writer #1460's review found, and this is the database it would write
// into. The other half of the same test is policyNodeUnreachable: a project
// whose config names no budget backend at all has no node to read and none to
// publish, and the stage skips rather than failing the run.
func TestUpdatePolicyPublishSkipsTheDatabaseTheRulesStageSkips(t *testing.T) {
	for _, s := range unadoptedShapes {
		t.Run(s.name, func(t *testing.T) {
			_, db, _ := unadoptedRig(t, s)
			db.Set(projectpolicy.PathShared(), staleBudgetNode())

			// The person is at their own terminal, which is what confirms the
			// covered stages now that no flag does (T11): --json confirms no
			// step, so a run that reaches the stages at all is this one, and
			// the state it reads is the account the run prints.
			fakeTerminal(t)
			out, errOut, err := executeStdin(t, "", "update")
			if err != nil {
				t.Fatalf("a database the pair does not prove is ours stopped the whole update: %v\n%s%s", err, out, errOut)
			}
			if l := stepLineOf(reportLines(out), initflow.Policy); !strings.HasPrefix(l, markWarned+" "+initflow.DisplayName(initflow.Policy)) {
				t.Errorf("the policy stage is %q, want the owed-skip mark: the publish wrote the node into a database this installation never adopted\n%s", l, out)
			}
			detail := out + errOut + newestLog(t, "update")
			for _, want := range s.wants {
				if !strings.Contains(detail, want) {
					t.Errorf("the skip does not name %q: %q", want, detail)
				}
			}
			unadoptedPublishAssertions(t, db)
		})
	}

	t.Run("no budget backend at all", func(t *testing.T) {
		f := newProjectFixture(t, "")
		setConfig(t, f, func(s string) string {
			return strings.Replace(s, "budget: { mode: enforce, per_run_usd: 5, firebase_project: proj-1234, rtdb_url: "+f.db.URL+" }\n", "", 1)
		})
		h := newMigrationRig(t, f, &initOptions{})

		st, err := h.s.Check(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		// Undone is the half a caller settling the record reads: the skip
		// published nothing, so the step it was run for stays owed rather than
		// being cleared as answered (applyAnswered).
		if st.State != initflow.Skipped || st.Detail != policyNoDBReason || !st.Undone {
			t.Errorf("a project with no budget backend is %s %q (undone=%v), want the skip of a project with no node to read, with the step left owed",
				st.State, st.Detail, st.Undone)
		}
		if _, err := h.apply(t, true); err != nil {
			t.Errorf("the skip is an error: %v", err)
		}
		if v := f.db.Value(projectpolicy.PathShared()); v != nil {
			t.Errorf("a publish wrote %v into a database the config does not name", v)
		}
	})
}

// unadoptedPublishAssertions is what unadoptedAssertions asserts for the state
// the publish half is about: the node is at this version and carries the other
// installation's ceiling, and neither it nor the mark moved. The node is read
// member by member rather than by version alone, because a publish that landed
// leaves the version where it is — only the members it writes would say so.
func unadoptedPublishAssertions(t *testing.T, db *gcpfake.RTDB) {
	t.Helper()
	node, ok := db.Value(projectpolicy.PathShared()).(map[string]any)
	if !ok {
		t.Fatalf("the node at %s is gone: %v", projectpolicy.PathShared(), db.Value(projectpolicy.PathShared()))
	}
	if got := nodeVersionOn(t, db); got != projectpolicy.Version {
		t.Errorf("the node is version %d, want the %d the other installation left", got, projectpolicy.Version)
	}
	raw, err := json.Marshal(node)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "9") {
		t.Errorf("the publish wrote this machine's ceiling into a database this installation never adopted: %s", raw)
	}
	if repos, _ := node["allow_repos"].([]any); len(repos) != 2 {
		t.Errorf("another installation's allow-list was rewritten: %s", raw)
	}
	if got := db.Value(budget.PathMark); got == nil || got.(map[string]any)["project"] != "workspace-a" {
		t.Errorf("another installation's mark moved: %v", got)
	}
}

// looserPublishFixture is the state D846's second door is about: the node is
// published at a ceiling the local config now states a higher one for, so the
// publish this run would make raises what every run of the project is admitted
// by. The file's own edit is written the way an operator writes it — the config
// text, not the node — so the drift the stage reads is the one a real edit
// leaves.
func looserPublishFixture(t *testing.T) *projectFixture {
	t.Helper()
	f := newProjectFixture(t, "")
	setConfig(t, f, func(s string) string { return strings.Replace(s, "per_run_usd: 5", "per_run_usd: 7", 1) })
	f.db.Set(projectpolicy.PathShared(), staleBudgetNodeAt(5))
	return f
}

// typedRig is newMigrationRig with an operator at a terminal.
func typedRig(t *testing.T, f *projectFixture) *migrationRig {
	t.Helper()
	typed(t)
	return newMigrationRig(t, f, &initOptions{})
}

// accountChoiceConfigYAML is the account-choice keys as this machine's own file
// writes them: one account, named for the project and for the review stage
// (docs/mixed-credentials/spec.md §11, rungs 2 and 4). The account is defined
// here because a key that names an account this file does not define is refused
// at load, and no profile names it because the keys are what the runner reads
// it off and not a profile's list.
const accountChoiceConfigYAML = "claude_accounts:\n  team-b:\n    allow_data_to: [acme/app]\n" +
	"default_claude_account: team-b\n" +
	"stages:\n  review:\n    claude_account: team-b\n"

// accountChoiceFixture is the installation B7 is about: the published node is
// what this machine's config stated BEFORE the keys were set, built by the
// publisher's own builder from that config, so the account members are the only
// difference between the two documents — and the file now carries both keys. A
// node current in every other member is what makes the stage's own comparison
// the only thing that can see the gap: without it, a budget ceiling would carry
// the publish and the test would pass whatever the account members did.
func accountChoiceFixture(t *testing.T) *projectFixture {
	t.Helper()
	f := newProjectFixture(t, "")
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	body, _, _, _, err := policyNodeForPublish(t.Context(), lc, nil, nil, false, true, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	var node map[string]any
	if err := json.Unmarshal(body, &node); err != nil {
		t.Fatal(err)
	}
	f.db.Set(projectpolicy.PathShared(), node)
	rewriteProjectConfig(t, f, accountChoiceConfigYAML)
	return f
}

// accountAliasConfigYAML is accountChoiceConfigYAML with both choice keys naming
// an alias of the account instead of the account itself, which is the shape
// D2091 admits and a repoint moves in one edit.
const accountAliasConfigYAML = "claude_accounts:\n  team-b:\n    allow_data_to: [acme/app]\n" +
	"claude_account_aliases:\n  reviewer: team-b\n" +
	"default_claude_account: reviewer\n" +
	"stages:\n  review:\n    claude_account: reviewer\n"

// TestUpdateReportsNoDriftForAnAlias is the update stage's own comparison — the
// one behind the `will-do` line and the publish it decides — on a file whose
// choice keys name an alias. The comparison states the value that reaches the
// node, which is the account and never the alias (docs/account-aliases, F4,
// D2090), so the node the publish wrote and the file agree and the stage has
// nothing to do.
//
// Red on the comparison alone: the node carries team-b because the publisher
// resolves, while the comparison would read reviewer out of the file, and every
// run of `fugaro update` would report a drift that is permanent and false,
// rewriting the node to no effect (HARD RULE, CLAUDE.md).
func TestUpdateReportsNoDriftForAnAlias(t *testing.T) {
	f := accountChoiceFixture(t)
	rewriteProjectConfig(t, f, accountAliasConfigYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if account, stages := accountMembersOn(t, f.db); account != "team-b" || stages["review"] != "team-b" {
		t.Fatalf("the publish wrote %q / %v, want the account the alias stands for", account, stages)
	}

	h := newMigrationRig(t, f, &initOptions{})
	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Done {
		t.Fatalf("a node carrying the account the file's alias stands for is %s %q, want nothing to do: the comparison reads the alias, not the account it resolves to", st.State, st.Detail)
	}
}

// TestUpdateConvergesANodeThatLacksTheAccountChoiceKeys is B7's own test and
// the owner's rule of 2026-10-30 (HARD RULE, CLAUDE.md) at this state: the node
// at the shared path carries no account member, this machine's file sets both
// keys, and one `fugaro update` has to converge it — the runner reads those
// keys off the node and nothing else (resolveMixedStages, mixedDefaultAccount),
// and a second command is the operator step the rule forbids.
//
// Red before the drift comparison: the stage found nothing to do with a node
// that is current in every other member, so the keys stayed local — a launch
// that admits the mix and a job that mounts the token beside a runner that
// never sees the account and serves the review stage on the gateway.
//
// The confirmation is the class of the widening it is, so the run is at the
// operator's own terminal with the project's name typed, and the second half of
// the test is the convergence itself: the next run reads the node, finds the
// keys and has nothing left to do.
func TestUpdateConvergesANodeThatLacksTheAccountChoiceKeys(t *testing.T) {
	f := accountChoiceFixture(t)
	h := typedRig(t, f)
	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the stage says %s %q, want the publish these keys are the reason for", st.State, st.Detail)
	}
	for _, member := range []string{"default_claude_account", "claude_account_stages.review"} {
		if !strings.Contains(st.Detail, member) {
			t.Errorf("the check line does not name %s, the member that is the whole reason for this publish: %s", member, st.Detail)
		}
	}
	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("the publish at a terminal was refused: %v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if p.DefaultClaudeAccount != "team-b" || p.ClaudeAccountStages["review"] != "team-b" {
		t.Errorf("the published node states default_claude_account %q and review %q, want the config's team-b: the runner reads the mix off nothing else",
			p.DefaultClaudeAccount, p.ClaudeAccountStages["review"])
	}

	// The convergence: a run of the same command afterwards reads a node that
	// carries what the file states and has nothing to do.
	next := newMigrationRig(t, f, &initOptions{})
	nextSt, err := next.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if nextSt.State != initflow.Done {
		t.Errorf("the run after the publish says %s %q, want the stage done: the installation is not converged", nextSt.State, nextSt.Detail)
	}
}

// TestUpdateConvergesWithAnEmptiedAccount: a config whose account lists no
// repository (the 2026-12-08 stall) is published like any other, because an
// account serves every admitted repository and its own list is ignored, and the
// next update has nothing to do.
func TestUpdateConvergesWithAnEmptiedAccount(t *testing.T) {
	f := accountChoiceFixture(t)
	rewriteProjectConfig(t, f, "claude_accounts:\n  team-b:\n    allow_data_to: [acme/app]\n  idle:\n    allow_data_to: []\n"+
		"default_claude_account: team-b\nstages:\n  review:\n    claude_account: team-b\n"+
		"")
	h := typedRig(t, f)
	if out, err := h.apply(t, false); err != nil {
		t.Fatalf("update refused an emptied account: %v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if _, ok := p.Accounts["idle"]; !ok {
		t.Errorf("the emptied account is not published: %v", p.AccountNames())
	}
	next := newMigrationRig(t, f, &initOptions{})
	st, err := next.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Done {
		t.Errorf("the run after the publish says %s %q, want done", st.State, st.Detail)
	}
}

// TestUpdateTakesTheStageOffAnAccountTheFileNoLongerNames is the other
// direction of the same comparison, and it is carried because the publisher
// copies these members from the file rather than keeping the node's: a node that
// names an account this machine's file is silent about is a node no run of the
// project states, and the publish that follows is what takes the stage off it.
// The removal is the tightening direction, so --yes confirms it as it confirms
// any other publish that narrows.
func TestUpdateTakesTheStageOffAnAccountTheFileNoLongerNames(t *testing.T) {
	f := accountChoiceFixture(t)
	h := typedRig(t, f)
	if err := h.check(); err != nil {
		t.Fatal(err)
	}
	if out, err := h.apply(t, false); err != nil {
		t.Fatalf("the publish was refused: %v\n%s", err, out)
	}
	// This machine's file is rewritten without the keys, the way another
	// machine's file that never had them reads: the node is the source the
	// config no longer states, and the publish that follows takes the stage off
	// the account rather than leaving the node and the file disagreeing.
	rewriteProjectConfig(t, f, "")
	back := newMigrationRig(t, f, &initOptions{})
	if err := back.check(); err != nil {
		t.Fatal(err)
	}
	// The removal direction asks for no typed name — it takes a credential
	// away — so --yes carries it, and the node it writes names no account.
	if out, err := back.apply(t, true); err != nil {
		t.Fatalf("--yes did not confirm a publish that drops the account members: %v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if p.DefaultClaudeAccount != "" || len(p.ClaudeAccountStages) != 0 {
		t.Errorf("the published node still names %q / %v and the file names none", p.DefaultClaudeAccount, p.ClaudeAccountStages)
	}
}

// TestUpdatePublishAccountKeysRefuseYesAlone: setting an account for the
// project is a widening of who holds the review credential, so with no
// terminal --yes alone does not publish it: it is left to the owner's own
// update, and the diff names the members it would set.
func TestUpdatePublishAccountKeysRefuseYesAlone(t *testing.T) {
	old := selfCommand
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() { selfCommand = old })

	f := accountChoiceFixture(t)
	h := newMigrationRig(t, f, &initOptions{})
	if err := h.check(); err != nil {
		t.Fatal(err)
	}
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("a widening with no terminal stopped the run: %v\n%s", err, out)
	}
	for _, want := range []string{"default_claude_account", "team-b", "a widening needs a terminal; run fugaro update"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output does not say %q:\n%s", want, out)
		}
	}
	if p := publishedPolicy(t, f); p.DefaultClaudeAccount != "" || len(p.ClaudeAccountStages) != 0 {
		t.Errorf("the refused publish wrote the keys anyway: %q / %v", p.DefaultClaudeAccount, p.ClaudeAccountStages)
	}
}

// TestPolicyLooseningCoversEveryCeiling is the comparison itself, member by
// member. Each kind of ceiling is one member and each way of loosening one is a
// case, so a member dropped from the list and a direction the comparison stops
// seeing fail here rather than in a scenario that only ever raises one number.
//
// The direction is the point in both halves. 0 is the value that sets no cap at
// all, so a ceiling taken to 0 loosens whatever it replaces and a cap put back
// over 0 tightens; a model list is widened by growing and never by the same
// members in another order; and the same node loosens nothing. The whole entry
// is asserted, not just the key, because the removal case is a member whose new
// value the node states nothing for — a spelling nothing else in the node
// carries.
//
// The orchestrator's guardrails are ceilings of the same rule (§4.1 rule 6, "a
// command that would raise a cap is refused, whichever command it is"), so they
// are members here too, with the two differences the block's own semantics
// bring: a node that states no key is held to the shipped guardrail rather than
// to no cap (WithDefaults, so 60 a minute over an unstated rate is a raise), and
// a class's model tightens by moving UP the tier order, which is the one member
// a larger number does not make looser.
func TestPolicyLooseningCoversEveryCeiling(t *testing.T) {
	node := func(mode string, usd float64, tokens int64, models ...string) *projectpolicy.Policy {
		return &projectpolicy.Policy{Budget: projectpolicy.Budget{
			Mode: mode, PerRunUSD: usd, MaxRunTokens: tokens, AllowedModels: models,
		}}
	}
	guardrails := func(o *policy.Orchestrator) *projectpolicy.Policy {
		// A budget block that names nothing but the mode, and no caps of its
		// own (0 is "no cap at all"), so that a case about the orchestrator
		// block is a case about that block and never about the four members
		// beside it: the pair below compares like with like, and the one case
		// whose other side is `node("enforce", 0, 0)` spells them the same way.
		return &projectpolicy.Policy{Budget: projectpolicy.Budget{Mode: "enforce"}, Orchestrator: o}
	}
	for _, tc := range []struct {
		name     string
		old, new *projectpolicy.Policy
		want     []string
	}{
		{"a weaker mode", node("enforce", 5, 100, "m"), node("observe", 5, 100, "m"),
			[]string{"budget.mode enforce -> observe"}},
		{"the mode removed", node("enforce", 5, 100, "m"), node("", 5, 100, "m"),
			[]string{"budget.mode enforce -> (removed)"}},
		{"the mode raised to enforce, which tightens", node("observe", 5, 100, "m"), node("enforce", 5, 100, "m"), nil},
		{"the per-run ceiling raised", node("enforce", 5, 100, "m"), node("enforce", 7, 100, "m"),
			[]string{"budget.per_run_usd 5 -> 7"}},
		{"the per-run ceiling taken to 0, which is no cap at all", node("enforce", 5, 100, "m"), node("enforce", 0, 100, "m"),
			[]string{"budget.per_run_usd 5 -> 0"}},
		{"a cap put back over 0, which tightens", node("enforce", 0, 100, "m"), node("enforce", 3, 100, "m"), nil},
		{"a token ceiling raised", node("enforce", 5, 100, "m"), node("enforce", 5, 200, "m"),
			[]string{"budget.max_run_tokens 100 -> 200"}},
		{"a token ceiling taken to 0", node("enforce", 5, 100, "m"), node("enforce", 5, 0, "m"),
			[]string{"budget.max_run_tokens 100 -> 0"}},
		{"a wider model list", node("enforce", 5, 100, "a"), node("enforce", 5, 100, "a", "b"),
			[]string{"budget.allowed_models a -> a, b"}},
		{"the model list emptied", node("enforce", 5, 100, "a", "b"), node("enforce", 5, 100),
			[]string{"budget.allowed_models a, b -> (removed)"}},
		{"the same models in another order, which is no widening", node("enforce", 5, 100, "a", "b"), node("enforce", 5, 100, "b", "a"), nil},
		{"a narrower model list, which tightens", node("enforce", 5, 100, "a", "b"), node("enforce", 5, 100, "a"), nil},
		{"the node unchanged", node("enforce", 5, 100, "a"), node("enforce", 5, 100, "a"), nil},
		{"every ceiling at once", node("enforce", 5, 100, "a"), node("observe", 0, 0),
			[]string{
				"budget.mode enforce -> observe",
				"budget.per_run_usd 5 -> 0",
				"budget.max_run_tokens 100 -> 0",
				"budget.allowed_models a -> (removed)",
			}},

		{"a spawn rate raised", guardrails(&policy.Orchestrator{SpawnPerMinute: 1}), guardrails(&policy.Orchestrator{SpawnPerMinute: 60}),
			[]string{"orchestrator.spawn_per_minute 1 -> 60"}},
		{"a spawn rate lowered, which tightens", guardrails(&policy.Orchestrator{SpawnPerMinute: 60}), guardrails(&policy.Orchestrator{SpawnPerMinute: 1}), nil},
		{"a spawn rate raised over the shipped guardrail the node stated none of",
			guardrails(&policy.Orchestrator{BatchSize: 10}), guardrails(&policy.Orchestrator{BatchSize: 10, SpawnPerMinute: 60}),
			[]string{"orchestrator.spawn_per_minute 2 -> 60"}},
		{"a spawn rate given back to the shipped guardrail, which tightens",
			guardrails(&policy.Orchestrator{SpawnPerHour: 40}), guardrails(&policy.Orchestrator{SpawnPerMinute: 1}), nil},
		{"the batch size raised over the shipped one", guardrails(&policy.Orchestrator{SpawnPerMinute: 1}), guardrails(&policy.Orchestrator{SpawnPerMinute: 1, BatchSize: 25}),
			[]string{"orchestrator.batch_size 10 -> 25"}},
		{"the running cap raised", guardrails(&policy.Orchestrator{MaxRunning: 4}), guardrails(&policy.Orchestrator{MaxRunning: 8}),
			[]string{"orchestrator.max_running 4 -> 8"}},
		{"the running cap removed, which hands it back to the person's own limit", guardrails(&policy.Orchestrator{MaxRunning: 4}), guardrails(&policy.Orchestrator{SpawnPerMinute: 1}),
			[]string{"orchestrator.max_running 4 -> (removed)"}},
		{"a running cap over none, which the person's own max_parallel still bounds",
			node("enforce", 0, 0), guardrails(&policy.Orchestrator{MaxRunning: 8}), nil},
		{"a class's model moved down the order", guardrails(&policy.Orchestrator{DecisionModelPerClass: map[policy.DecisionClass]string{policy.DecisionRoutine: "opus"}}),
			guardrails(&policy.Orchestrator{DecisionModelPerClass: map[policy.DecisionClass]string{policy.DecisionRoutine: "sonnet"}}),
			[]string{"orchestrator.decision_model_per_class.routine opus -> sonnet"}},
		{"a class's model raised, which tightens", guardrails(&policy.Orchestrator{DecisionModelPerClass: map[policy.DecisionClass]string{policy.DecisionRoutine: "haiku"}}),
			guardrails(&policy.Orchestrator{DecisionModelPerClass: map[policy.DecisionClass]string{policy.DecisionRoutine: "opus"}}), nil},
		{"a class's model given back to its floor", guardrails(&policy.Orchestrator{DecisionModelPerClass: map[policy.DecisionClass]string{policy.DecisionRoutine: "sonnet"}}),
			guardrails(&policy.Orchestrator{SpawnPerMinute: 1}),
			[]string{"orchestrator.decision_model_per_class.routine sonnet -> haiku"}},
		{"the guardrails unchanged, state them or not",
			guardrails(&policy.Orchestrator{SpawnPerMinute: 1}), guardrails(&policy.Orchestrator{SpawnPerMinute: 1}), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, c := range policyLoosening(tc.old, tc.new) {
				got = append(got, c.Member+" "+c.Was+" -> "+c.Now)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("the publish loosens %v, want %v", got, tc.want)
			}
		})
	}
}

// TestUpdatePolicyLooseningAsksNothingAtATerminal: a publish that raises a
// ceiling or a guardrail is written at a terminal with nothing typed, and the
// line naming the widening is still printed.
func TestUpdatePolicyLooseningAsksNothingAtATerminal(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fixture func(*testing.T) *projectFixture
		check   func(*testing.T, *projectFixture)
	}{
		{"a raised ceiling", looserPublishFixture, func(t *testing.T, f *projectFixture) {
			if got := nodeCeiling(t, f); got != 7 {
				t.Errorf("the node's ceiling is %v, want the file's 7", got)
			}
		}},
		{"a raised guardrail", raisedGuardrailFixture, func(t *testing.T, f *projectFixture) {
			if p := publishedPolicy(t, f); p.Orchestrator == nil || p.Orchestrator.SpawnPerMinute != 60 {
				t.Errorf("the node carries %+v, want the file's 60", p.Orchestrator)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			typed(t)
			f := tc.fixture(t)
			h := newMigrationRig(t, f, &initOptions{})
			out, err := h.apply(t, false)
			if err != nil {
				t.Fatalf("a loosening at a terminal was refused: %v\n%s", err, out)
			}
			if strings.Contains(out, "CONFIRM") {
				t.Errorf("the publish asked for a typed name:\n%s", out)
			}
			if !strings.Contains(out, "loosens") && !strings.Contains(out, "rais") && !strings.Contains(out, "widen") {
				t.Errorf("no line names the widening:\n%s", out)
			}
			tc.check(t, f)
		})
	}
}

// raisedGuardrailFixture is the review of O4's world on this door: the node
// carries the guardrail this machine published — one spawn a minute — and the
// file now states sixty. Nothing else differs, so the publish is the raise and
// nothing but the raise.
func raisedGuardrailFixture(t *testing.T) *projectFixture {
	t.Helper()
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), map[string]any{
		"version":      projectpolicy.Version,
		"budget":       map[string]any{"mode": "enforce", "per_run_usd": 5},
		"allow_repos":  []string{"bitbucket/acme/other", "github/acme/app"},
		"orchestrator": map[string]any{"spawn_per_minute": 1},
	})
	rewriteProjectConfig(t, f, "orchestrator: {spawn_per_minute: 60}\n")
	return f
}

// TestUpdatePolicyLooseningWithNoTerminalStillMigrates: with no terminal and
// no marker (cron), a loosening is left for the owner's own update and the
// release's migration lands alone; a node with no migration pending is left as
// it is. Neither stops the run, and each says so in one line.
func TestUpdatePolicyLooseningWithNoTerminalStillMigrates(t *testing.T) {
	old := selfCommand
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() { selfCommand = old })
	noTerminal(t)
	t.Setenv("CLAUDECODE", "")

	f := looserPublishFixture(t)
	f.db.Set(projectpolicy.PathShared(), v3Node(map[string]any{"budget": map[string]any{"mode": "enforce", "per_run_usd": 5}}))
	out, err := newMigrationRig(t, f, &initOptions{}).apply(t, false)
	if err != nil {
		t.Fatalf("a loosening with no terminal stopped the update: %v\n%s", err, out)
	}
	if !strings.Contains(out, "the policy node is migrated without your local edits: a widening needs a terminal; run fugaro update at a terminal to publish them") {
		t.Errorf("no line names the owner's own update:\n%s", out)
	}
	if strings.Contains(out, "this publish loosens") {
		t.Errorf("a banner naming the loosening printed:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "warning: ") && len(line) > 140 {
			t.Errorf("the warning is %d characters, over 140: %s", len(line), line)
		}
	}
	if got := nodeCeiling(t, f); got != 5 {
		t.Errorf("the node's ceiling is %v, want the published 5", got)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Errorf("the node is at version %d, want the migration to %d", got, projectpolicy.Version)
	}

	f = raisedGuardrailFixture(t)
	out, err = newMigrationRig(t, f, &initOptions{}).apply(t, false)
	if err != nil {
		t.Fatalf("a raised guardrail with no terminal stopped the update: %v\n%s", err, out)
	}
	if !strings.Contains(out, "the policy node is left as it is: a widening needs a terminal; run fugaro update at a terminal") {
		t.Errorf("no line names the owner's own update:\n%s", out)
	}
	if p := publishedPolicy(t, f); p.Orchestrator == nil || p.Orchestrator.SpawnPerMinute != 1 {
		t.Errorf("the node carries %+v, want the published 1", p.Orchestrator)
	}
	if gen := recordedGeneration(t, f); gen != "" {
		t.Errorf("policy_generation = %q for a node this run did not write", gen)
	}
}

// TestUpdatePolicyPublishWithNobodyAtTheSession: the owner's ruling of
// 2026-12-18. With no terminal and no coding agent's marker (cron, a pipe,
// Check 980), a publish from the local config that loosens nothing is written
// with one line and reads no stdin; a coding agent's session is still refused.
func TestUpdatePolicyPublishWithNobodyAtTheSession(t *testing.T) {
	noTerminal(t)
	for _, tc := range []struct {
		name, marker string
		published    bool
	}{
		{"cron", "", true},
		{"a coding agent's session", "1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CLAUDECODE", tc.marker)
			f := newProjectFixture(t, "")
			setConfig(t, f, func(s string) string { return strings.Replace(s, "per_run_usd: 5", "per_run_usd: 3", 1) })
			f.db.Set(projectpolicy.PathShared(), staleBudgetNodeAt(5))
			h := newMigrationRig(t, f, &initOptions{})
			h.cmd.SetIn(iotest.ErrReader(errors.New("stdin was read")))

			out, err := h.apply(t, false)
			if !tc.published {
				if err == nil {
					t.Fatalf("a coding agent's session published the node:\n%s", out)
				}
				if got := nodeCeiling(t, f); got != 5 {
					t.Errorf("the node's ceiling is %v after a refusal, want 5", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("a tightening with nobody at the session was refused: %v\n%s", err, out)
			}
			if got := nodeCeiling(t, f); got != 3 {
				t.Errorf("the node's ceiling is %v, want the file's 3", got)
			}
			if strings.Contains(out, "CONFIRM") || strings.Contains(out, "warning: ") || !strings.Contains(out, "note: ") {
				t.Errorf("the publish is not one plain line:\n%s", out)
			}
		})
	}
}

// TestUpdatePublishOfAReplacedBlockAsksForTheMemberItDrops: the publish copies
// the file's block whole (buildProjectPolicy), so a file that states one member
// takes the node's other members away — and where the node's figure was the
// tighter one, that is a raise of a cap like any other: the daemon goes from one
// spawn a minute to the shipped two. The gate reads the block it is about to
// write against the block the node holds (policyCeilingValues fills both sides
// with the shipped guardrails), so the member the file leaves out is compared at
// the default it falls back to, and with no terminal it waits for the owner.
//
// Without that the replace-not-merge call would be silent: a file stating a
// lower running cap would publish a raised spawn rate on the ordinary class, and
// an agent's session on a managed project would write it with nothing asked.
func TestUpdatePublishOfAReplacedBlockAsksForTheMemberItDrops(t *testing.T) {
	old := selfCommand
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() { selfCommand = old })

	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), map[string]any{
		"version":      projectpolicy.Version,
		"budget":       map[string]any{"mode": "enforce", "per_run_usd": 5},
		"allow_repos":  []string{"bitbucket/acme/other", "github/acme/app"},
		"orchestrator": map[string]any{"max_running": 4, "spawn_per_minute": 1},
	})
	rewriteProjectConfig(t, f, "orchestrator: {max_running: 2}\n")
	h := newMigrationRig(t, f, &initOptions{})
	if err := h.check(); err != nil {
		t.Fatal(err)
	}
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("a widening with no terminal stopped the run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "a widening needs a terminal") {
		t.Errorf("--yes alone published a block that drops spawn_per_minute 1 back to the shipped 2:\n%s", out)
	}
	if p := publishedPolicy(t, f); p.Orchestrator == nil || p.Orchestrator.SpawnPerMinute != 1 || p.Orchestrator.MaxRunning != 4 {
		t.Errorf("the node carries %+v, want the published block untouched behind the refusal", p.Orchestrator)
	}

	// At a terminal it is written, and what reaches the node is the file's block
	// whole — the member it does not state is not carried over from the node's.
	h = typedRig(t, f)
	if out, err := h.apply(t, false); err != nil {
		t.Fatalf("the publish at a terminal was refused: %v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if p.Orchestrator == nil || p.Orchestrator.MaxRunning != 2 || p.Orchestrator.SpawnPerMinute != 0 {
		t.Errorf("the node carries %+v, want the file's own block", p.Orchestrator)
	}
}

// TestUpdatePublishLooserNodeRefusesYesAlone: an operator running the one
// upgrade command from a script reads, instead of the loosening, the diff naming
// the member and the command that publishes it at a terminal.
func TestUpdatePublishLooserNodeRefusesYesAlone(t *testing.T) {
	old := selfCommand
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() { selfCommand = old })

	f := looserPublishFixture(t)
	h := newMigrationRig(t, f, &initOptions{})
	if err := h.check(); err != nil {
		t.Fatal(err)
	}
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("a widening with no terminal stopped the run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "a widening needs a terminal; run fugaro update at a terminal") {
		t.Errorf("no line names the owner's own update:\n%s", out)
	}
	if !strings.Contains(out, "budget.per_run_usd") {
		t.Errorf("the diff the refusal stands on does not name the member that loosens:\n%s", out)
	}
	if v := f.db.Value(projectpolicy.PathShared()); v == nil {
		t.Fatal("the node is gone")
	} else if got := nodeCeiling(t, f); got != 5 {
		t.Errorf("the node's ceiling is %v, want the published 5: the loosening was written", got)
	}
}

// TestUpdatePublishTighterNodeKeepsYes: the safe direction keeps the
// confirmation it has. The node is published at 9 and the local config states 5,
// so the publish lowers a ceiling every run of the project is admitted by — the
// ordinary case this stage exists for, and one --yes confirms as it always did.
func TestUpdatePublishTighterNodeKeepsYes(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	h := newMigrationRig(t, f, &initOptions{})
	if err := h.check(); err != nil {
		t.Fatal(err)
	}
	if out, err := h.apply(t, true); err != nil {
		t.Fatalf("--yes no longer confirms a publish that lowers a ceiling: %v\n%s", err, out)
	}
	if got := nodeCeiling(t, f); got != 5 {
		t.Errorf("the node's ceiling is %v, want the config's 5", got)
	}
}

// TestUpdatePublishUnchangedNodeAsksNothingNew: a node that already carries what
// the local config states raises nothing and removes nothing, so the run that
// only records its generation asks for no confirmation at all — and the member
// the typed gate reads is not reached, because there is no publish to read it
// from.
func TestUpdatePublishUnchangedNodeAsksNothingNew(t *testing.T) {
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	// The record is made stale, so this run has the one write it can make — the
	// generation record in this machine's file — and no publish at all.
	gen := recordedGeneration(t, f)
	if gen == "" {
		t.Fatal("the door recorded no generation, so this test is not about an unchanged node meeting the stage")
	}
	setConfigJoined(t, f.path, func(s string) string {
		return strings.Replace(s, "policy_generation: "+gen, "policy_generation: etag-from-an-earlier-publish", 1)
	})
	h := newMigrationRig(t, f, &initOptions{})
	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo || !strings.Contains(st.Detail, "carries what the local config states") {
		t.Fatalf("an unchanged node with a stale record is %s %q, want the record-only run", st.State, st.Detail)
	}
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the record-only run was refused: %v\n%s", err, out)
	}
	if strings.Contains(out, "CONFIRM") {
		t.Errorf("a run with nothing to publish asked for a confirmation:\n%s", out)
	}
	if got := nodeCeiling(t, f); got != 5 {
		t.Errorf("the node's ceiling is %v, want the untouched 5", got)
	}
}

// TestPolicyConfigDriftSeesTheDerivedAccounts: the accounts block and each
// profile's list of the accounts it serves are members the publish derives from
// the local config (D3), and a config edit that only declares an account is a
// config the node has to learn. Comparing the members the file states and
// leaving the derived ones out is what made `fugaro accounts add` write the
// secret, clear the mark and report "nothing else to run" while the node the
// run is admitted by named no account at all (A2's red step).
//
// The comparison is the derivation and never the profiles block: a profile's
// other members are the node's own (`fugaro project repos add` writes its
// allow_repos), so a node whose profile differs only there is not a reason to
// rewrite what every run of the project is admitted by.
//
// The profile's own list is compared only while the node carries it. It is a
// retired key (P2), so the node this release leaves behind carries none, and a
// drift that fired on the missing side would republish the node on every update
// — the publish writing it back for a release N−1 reader and the tail taking it
// out again — without ever converging.
func TestPolicyConfigDriftSeesTheDerivedAccounts(t *testing.T) {
	lc := func() *localcfg.Config {
		return &localcfg.Config{
			Budget:         &localcfg.Budget{Mode: "enforce", PerRunUSD: 5},
			ClaudeAccounts: map[string]config.ClaudeAccount{"team-a": {AllowDataTo: []string{"owner/repo-a"}}},
			JobShapes:      map[string]config.JobShape{"standard": {}},
			// The enrollment is what makes the account's own list publishable: a
			// repository's repos entry is the only place the local config names its
			// provider, and an account whose allow_data_to names a repository the
			// config does not enroll reaches nothing (canonicalReach), so the block
			// a publish derives from this file is empty without it.
			Repos: map[string]localcfg.Repo{"owner/repo-a": {Provider: "github"}},
		}
	}
	profile := func(mut func(*projectpolicy.JobShape)) map[string]projectpolicy.JobShape {
		pr := projectpolicy.JobShape{JobShape: config.JobShape{}}
		if mut != nil {
			mut(&pr)
		}
		return map[string]projectpolicy.JobShape{"standard": pr}
	}
	// The node is the one a publish of this config writes: the accounts the cases
	// hand in, plus the axis's two non-account values, each reaching every
	// repository the config enrolls (D3804).
	node := func(accounts map[string]projectpolicy.Account, profiles map[string]projectpolicy.JobShape) *projectpolicy.Policy {
		all := map[string]projectpolicy.Account{}
		for name, acct := range accounts {
			all[name] = acct
		}
		both := []string{"github/owner/repo-a"}
		all[config.AnthropicKeyAccount] = projectpolicy.NewAccount(both)
		all[config.ProviderKeyAccount] = projectpolicy.NewAccount(both)
		return &projectpolicy.Policy{
			Version:            projectpolicy.Version,
			Budget:             projectpolicy.Budget{Mode: "enforce", PerRunUSD: 5},
			Accounts:           all,
			JobShapes:          profiles,
			Mobile:             projectpolicy.DefaultMobile(),
			MobileCrashReports: projectpolicy.MobileCrashReportsForPublish(nil),
		}
	}
	cases := []struct {
		name string
		node *projectpolicy.Policy
		want []string
	}{
		{
			name: "the node names no account the config declares",
			node: node(nil, profile(nil)),
			want: []string{"accounts"},
		},
		{
			name: "the node's account list is what the config derives",
			node: node(map[string]projectpolicy.Account{"team-a": projectpolicy.NewAccount([]string{"github/owner/repo-a"})}, profile(nil)),
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, d := range policyConfigDrift(lc(), tc.node, nil) {
				got = append(got, d.Member)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("policyConfigDrift = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestPolicyConfigDriftSeesTheAccountChoiceKeys is the comparison itself, both
// keys and both directions. The file is the only store of these members and the
// publish is what carries them (§11): a config that sets one while the node
// carries none is the gap `fugaro update` has to close, and a node that names
// one the file does not is the same difference from the other side — the
// publisher copies these keys and keeps none of them, so the publish takes the
// stage off the account.
//
// The members are asserted by name, so a comparison that fires on the wrong
// member (or on the whole block) fails here rather than in a scenario that only
// ever sets the keys the local config states.
func TestPolicyConfigDriftSeesTheAccountChoiceKeys(t *testing.T) {
	config := func(mut func(*localcfg.Config)) *localcfg.Config {
		lc := &localcfg.Config{Budget: &localcfg.Budget{Mode: "enforce", PerRunUSD: 5}}
		if mut != nil {
			mut(lc)
		}
		return lc
	}
	node := func(defaultAccount string, stages map[string]string) *projectpolicy.Policy {
		return &projectpolicy.Policy{
			Version:              projectpolicy.Version,
			Budget:               projectpolicy.Budget{Mode: "enforce", PerRunUSD: 5},
			DefaultClaudeAccount: defaultAccount,
			ClaudeAccountStages:  stages,
			Mobile:               projectpolicy.DefaultMobile(),
			MobileCrashReports:   projectpolicy.MobileCrashReportsForPublish(nil),
		}
	}
	for _, tc := range []struct {
		name string
		lc   *localcfg.Config
		node *projectpolicy.Policy
		want []string
	}{
		{
			name: "the file names a default the node does not carry",
			lc:   config(func(lc *localcfg.Config) { lc.DefaultClaudeAccount = "team-b" }),
			node: node("", nil),
			want: []string{"default_claude_account"},
		},
		{
			name: "the file names a stage account the node does not carry",
			lc:   config(func(lc *localcfg.Config) { lc.ClaudeAccountStages = accountStages("review", "team-b") }),
			node: node("", nil),
			want: []string{"claude_account_stages.review"},
		},
		{
			name: "the node names an account this file's own replaces",
			lc:   config(func(lc *localcfg.Config) { lc.DefaultClaudeAccount = "team-b" }),
			node: node("team-a", map[string]string{"adversarial": "team-a"}),
			want: []string{"default_claude_account", "claude_account_stages.adversarial"},
		},
		{
			name: "both, as this file states them",
			lc: config(func(lc *localcfg.Config) {
				lc.DefaultClaudeAccount = "team-b"
				lc.ClaudeAccountStages = accountStages("review", "team-b")
			}),
			node: node("team-b", map[string]string{"review": "team-b"}),
			want: nil,
		},
		{
			name: "a node that names one this file is silent about",
			lc:   config(nil),
			node: node("team-b", map[string]string{"review": "team-b"}),
			want: []string{"default_claude_account", "claude_account_stages.review"},
		},
		{
			name: "neither side names one",
			lc:   config(nil),
			node: node("", nil),
			want: nil,
		},
		// A stage the release behind cannot read is held back from the node, so
		// the file's own entry for it is not a difference: the publish states
		// nothing for it either (config.AccountStageHeldBack), and reporting it
		// would send the operator to a command that cannot close the gap.
		{
			name: "the file names a stage the release behind cannot read",
			lc:   config(func(lc *localcfg.Config) { lc.ClaudeAccountStages = accountStages("triage", "team-b") }),
			node: node("", nil),
			want: nil,
		},
		// The node's side is compared as it is: an entry the file cannot have
		// published is still one the publish takes off, and the tooling does not
		// say a node is in order when it carries a member no reader here would
		// give it.
		{
			name: "the node names a stage the release behind cannot read",
			lc:   config(nil),
			node: node("", map[string]string{"triage": "team-b"}),
			want: []string{"claude_account_stages.triage"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, d := range policyConfigDrift(tc.lc, tc.node, nil) {
				got = append(got, d.Member)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("policyConfigDrift = %v, want %v", got, tc.want)
			}
		})
	}
}

// accountStages is a local config's stages block with one account named, the way
// the file spells it (`stages.<stage>.claude_account`, localcfg.StageChoice).
func accountStages(stage, account string) map[string]localcfg.StageChoice {
	return map[string]localcfg.StageChoice{stage: {ClaudeAccount: account}}
}

// TestPolicyAccountWideningCoversTheAccountKeys is the classification, member
// by member: naming an account where the node named none or named another is
// the widening the typed name guards — the credential a mixed run's review goes
// out on, chosen for the project — and the removal is the case that is NOT one,
// because a node that stops naming an account takes the credential away.
func TestPolicyAccountWideningCoversTheAccountKeys(t *testing.T) {
	node := func(defaultAccount string, stages map[string]string) *projectpolicy.Policy {
		return &projectpolicy.Policy{DefaultClaudeAccount: defaultAccount, ClaudeAccountStages: stages}
	}
	for _, tc := range []struct {
		name     string
		old, new *projectpolicy.Policy
		want     []string
	}{
		{"the default set where the node named none", node("", nil), node("team-b", nil),
			[]string{"default_claude_account (not set) -> team-b"}},
		{"the default set where the node named another", node("team-a", nil), node("team-b", nil),
			[]string{"default_claude_account team-a -> team-b"}},
		{"the default unchanged", node("team-b", nil), node("team-b", nil), nil},
		{"the default removed, which tightens", node("team-b", nil), node("", nil), nil},
		{"a stage account set", node("", nil), node("", map[string]string{"review": "team-b"}),
			[]string{"claude_account_stages.review (not set) -> team-b"}},
		{"a stage account removed, which tightens", node("", map[string]string{"review": "team-b"}), node("", nil), nil},
		{"both at once, in the order the diff reads", node("", nil), node("team-b", map[string]string{"adversarial": "team-c", "review": "team-b"}),
			[]string{
				"default_claude_account (not set) -> team-b",
				"claude_account_stages.adversarial (not set) -> team-c",
				"claude_account_stages.review (not set) -> team-b",
			}},
		{"the node unchanged", node("team-b", map[string]string{"review": "team-b"}), node("team-b", map[string]string{"review": "team-b"}), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, c := range policyAccountWidening(tc.old, tc.new) {
				got = append(got, c.Member+" "+c.Was+" -> "+c.Now)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("the publish widens %v, want %v", got, tc.want)
			}
		})
	}
}

// TestRecordPublishedGenerationFoldsAnEmptyAllowList is #1658's red step. The
// generation a publish records is checked against the node read back, and the
// Realtime Database keeps no member for an empty list — an RTDB list is an
// object with numeric keys, so `allow_repos: []` is an empty object and is
// pruned. A publish from a config that lists no repository therefore wrote a
// member the read-back can never carry, and the comparison reported a concurrent
// writer that did not exist: no generation was recorded, and the operator was
// sent looking for a re-seed that never came. The read-back here is the node as
// the database stores that document, with the empty allow-list member gone.
func TestRecordPublishedGenerationFoldsAnEmptyAllowList(t *testing.T) {
	f := newProjectFixture(t, "")
	db, err := newBudgetClient(t.Context(), f.db.URL, true)
	if err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	// The document the publish wrote spells allow_repos as an empty list; the
	// database keeps no member for it.
	payload := []byte(fmt.Sprintf(`{"version":%d,"allow_repos":[]}`, projectpolicy.Version))
	f.db.Set(projectpolicy.PathShared(), map[string]any{"version": projectpolicy.Version})

	if err := recordPublishedGeneration(t.Context(), io.Discard, db, lc, f.path, payload, nil); err != nil {
		t.Fatalf("the record was refused for a member the database drops: %v", err)
	}
	if gen, want := recordedGeneration(t, f), nodeETag(t, f); gen != want {
		t.Errorf("policy_generation = %q, want the node's own generation %q", gen, want)
	}
}

// setConfigWithNoRepos rewrites the fixture's config with an empty repos map: a
// project whose local config lists no repository, which is the state a publish
// with an empty allow-list is about.
func setConfigWithNoRepos(t *testing.T, f *projectFixture) {
	t.Helper()
	text := f.configText(t, projectConfigText(f.dir, f.db.URL, projectProvidersYAML, ""))
	text = strings.Replace(text,
		"repos:\n  acme/app: { provider: github, workflows: [web] }\n  acme/other: { provider: bitbucket, workflows: [web] }\n",
		"repos: {}\n", 1)
	if !strings.Contains(text, "repos: {}\n") {
		t.Fatal("the fixture's config does not carry the repositories this helper replaces")
	}
	if err := os.WriteFile(f.path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestConfirmEmptyAllowListRefusesAnAgentSessionBeforeAnyPrompt pins the guard
// directly: no route of the publish reaches it from a coding agent's session
// today (a managed project keeps the published allow-list), so a later route
// that did would otherwise accept a name the session piped into stdin.
//
// The session has a terminal and a name waiting on it, and is still refused:
// the marker is what decides, not the pty an agent can give itself.
func TestConfirmEmptyAllowListRefusesAnAgentSessionBeforeAnyPrompt(t *testing.T) {
	typed(t)
	cmd := &cobra.Command{}
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetIn(strings.NewReader("aurora\n"))
	err := confirmEmptyAllowList(cmd, &localcfg.Config{Name: "aurora"}, initflow.Conditions{Terminal: true, Agent: "CLAUDECODE"})
	if err == nil {
		t.Fatal("an agent session's typed name confirmed an empty allow-list")
	}
	if strings.Contains(out.String(), "Type ") || strings.Contains(out.String(), "[y/N]") {
		t.Errorf("the session was prompted:\n%s", out.String())
	}
}

// TestConfirmEmptyAllowListNeedsSomebodyWhoCanReadIt is the same guard over the
// whole product of what a run says about who is there, which is the matrix the
// two doors pass here (initRun.conditions in the converge, askConditions in the
// explicit door): the warning is answered by a person at the terminal or by
// --ask, and by nothing else. --yes is not a route — the flag stands for the
// ordinary steps, and a node that admits no repository stops every run of the
// project — and --non-interactive and --json are refused because nobody is
// reading, whatever terminal the session has.
func TestConfirmEmptyAllowListNeedsSomebodyWhoCanReadIt(t *testing.T) {
	for _, c := range conditions() {
		t.Run(c.name, func(t *testing.T) {
			r, spy, out := c.run(t, "")
			conds := r.conditions()
			err := confirmEmptyAllowList(r.cmd, &localcfg.Config{Name: "aurora"}, conds)
			if !initflow.PersonAtTheTerminal(conds) {
				if err == nil {
					t.Fatalf("an empty allow-list was written by a session that cannot read the consequence:\n%s", out)
				}
				for _, want := range []string{"needs a real terminal", "every run stops before it starts"} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal does not say %q: %v", want, err)
					}
				}
				if spy.read {
					t.Errorf("the refused session read stdin:\n%s", out)
				}
				return
			}
			if err != nil {
				t.Fatalf("a person at the terminal was refused: %v", err)
			}
			if !strings.Contains(out.String(), "⚠ the published policy admits no repository") {
				t.Errorf("the warning was not shown:\n%s", out)
			}
			if spy.read {
				t.Errorf("the confirmation read stdin, and nothing is typed at one (T7):\n%s", out)
			}
		})
	}
}

// TestProjectPolicyPublishWarnsBeforeAnEmptyAllowList is #1674 under the
// no-prompt policy (T7): a publish from a config that lists no repository
// writes an allow-list that admits nothing, and from that moment every run of
// the project stops before it starts (doctor's allow-list-empty). The diff
// shows only `+ allow_repos: []`, which reads as harmless, so the consequence
// is said before the write — the ⚠ CONFIRM banner — and nothing is typed under
// it: the person at the terminal is the whole of the answer, and a session
// without one is refused with the same sentence, so a script or a cron entry
// cannot write the node on the operator's behalf. A coding agent's session is
// refused too, before the node is even built.
func TestProjectPolicyPublishWarnsBeforeAnEmptyAllowList(t *testing.T) {
	f := newProjectFixture(t, "")
	setConfigWithNoRepos(t, f)

	// With no terminal — and no --ask this door has — nobody can have read the
	// consequence, so the publish is refused: the guard the typed name used to
	// be, and nothing is written.
	noTerminal(t)
	out, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("a publish that admits no repository went through with no terminal:\n%s", out)
	}
	for _, want := range []string{"needs a real terminal", "every run stops before it starts", "fugaro project repos add provider/owner/name"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if f.db.Value(projectpolicy.PathShared()) != nil {
		t.Fatal("the refused publish wrote the node")
	}

	// A person at the terminal answers it with nothing typed: the warning is
	// printed and the publish lands.
	fakeTerminal(t)
	rd := &readSpy{Reader: strings.NewReader("")}
	cmd := NewRootCmd()
	var outBuf, errOut bytes.Buffer
	cmd.SetIn(rd)
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errOut)
	cmd.SetArgs(NormalizeArgs([]string{"project", "policy", "publish"}))
	if err := cmd.Execute(); err != nil {
		t.Fatalf("the publish was refused at a terminal: %v\n%s%s", err, outBuf.String(), errOut.String())
	}
	for _, want := range []string{"⚠ the published policy admits no repository", "every run stops before it starts", "fugaro project repos add provider/owner/name"} {
		if !strings.Contains(outBuf.String(), want) {
			t.Errorf("the publish does not say %q:\n%s", want, outBuf.String())
		}
	}
	if rd.read {
		t.Errorf("the publish read stdin, and nothing is typed at a confirmation:\n%s", outBuf.String())
	}
	if f.db.Value(projectpolicy.PathShared()) == nil {
		t.Fatal("the publish wrote no node")
	}

	// The control: a coding agent's session writes none of it (the door's own
	// guard refuses it before the node is built, and where the read of the
	// project's marks cannot be made at all it fails closed: either way the
	// error comes back and no node is written).
	f2 := newProjectFixture(t, "")
	setConfigWithNoRepos(t, f2)
	t.Setenv(agentMarkers[0], "1")
	out2, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("an agent session's publish went through:\n%s", out2)
	}
	if f2.db.Value(projectpolicy.PathShared()) != nil {
		t.Fatal("an agent session wrote the node")
	}
}

// contextCatalogYAML is the local config's image catalog with one entry whose
// source names a build context: the shape CB1's grammar accepts and this
// release reads, which is the member policyContextRefusal is about. The second
// constant is the same catalog with the member left off, so a test can tell
// the member's refusal — and, at this release, the member's own bytes — from
// what a catalog does without it.
const contextCatalogYAML = "image_catalog:\n" +
	"  entries:\n" +
	"    - name: tools\n" +
	"      tags: [node]\n" +
	"      source: { kind: dockerfile, repo: acme/app, path: ci/Dockerfile, context: ci/ }\n"

const noContextCatalogYAML = "image_catalog:\n" +
	"  entries:\n" +
	"    - name: tools\n" +
	"      tags: [node]\n" +
	"      source: { kind: dockerfile, repo: acme/app, path: ci/Dockerfile }\n"

// contextCatalogPolicy is that catalog as a node: the member is judged on the
// node about to be published and not on the config that states it, so a test
// has to be able to hand one in directly — that is the state a machine whose
// config says nothing about the catalog meets when the published node carries
// it.
func contextCatalogPolicy(context string) *projectpolicy.Policy {
	return &projectpolicy.Policy{ImageCatalog: &config.Catalog{Entries: []config.Entry{{
		Name: "tools",
		Tags: []string{"node"},
		Source: config.Source{
			Kind: config.SourceDockerfile, Repo: "acme/app", Path: "ci/Dockerfile", Context: context,
		},
	}}}}
}

// TestPolicyContextRefusalHoldsTheGateBothWays asks the guard directly, the way
// the skew gates' tests ask theirs: with the gate off an entry naming a context
// is refused with the member and the entry named, an entry naming none is not
// (the gate is the member, not catalogs), and with the gate on — which is where
// it ships, from 0.26.0 — the same node publishes.
//
// A guard that only refused, or only admitted, would pass half of this and lose
// the other: the refusal is what keeps D1403's failure out of a published node,
// and the two admissions are what keep this from becoming a gate on the
// catalog. The shipped constant is pinned too, because the gate is now on: a
// `false` in the code that ships would refuse the publish of every project
// whose catalog names a context.
func TestPolicyContextRefusalHoldsTheGateBothWays(t *testing.T) {
	if !imageContextShipped {
		t.Fatal("imageContextShipped is false although 0.26.0 is the release that writes and reads the member: the publish of every project whose catalog names a context is refused")
	}
	withContext := contextCatalogPolicy("ci/")
	withoutContext := contextCatalogPolicy("")
	if err := policyContextRefusal(nil, false); err != nil {
		t.Errorf("a project with no catalog at all: %v, want no refusal", err)
	}
	if err := policyContextRefusal(withoutContext, false); err != nil {
		t.Errorf("an entry naming no context: %v, want no refusal (the member is what the gate is about)", err)
	}
	err := policyContextRefusal(withContext, false)
	if err == nil {
		t.Fatal("an entry naming a context was published while no release reads the member: every run of the project would fail on the older runner's strict decode of the node")
	}
	for _, want := range []string{"tools", "context", "no fugaro release reads that key yet", "Leave context: off the entry"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if err := policyContextRefusal(withContext, true); err != nil {
		t.Errorf("the release that reads the member still refuses it: %v", err)
	}
	if err := policyContextRefusal(withContext, imageContextShipped); err != nil {
		t.Errorf("the shipped gate refuses a node 0.26.0 reads: %v", err)
	}
}

// TestPolicyPublishCarriesACatalogContextMember is the door's own half at the
// release that reads the member: the node both publish doors build carries it,
// from either side — the config where the member came from, and the node it
// replaces, because a config silent about the catalog keeps the node's. While
// the gate was off this test's subject was the door's refusal instead
// (policyContextRefusal is asked both ways above); what the door itself must
// now do is what the fix for the member turned on: publish the bytes the
// entry's own runner reads, with nothing stripped.
func TestPolicyPublishCarriesACatalogContextMember(t *testing.T) {
	load := func(t *testing.T, yaml string) *localcfg.Config {
		t.Helper()
		f := newProjectFixture(t, yaml)
		lc, err := localcfg.Load(f.path)
		if err != nil {
			t.Fatal(err)
		}
		return lc
	}
	published := func(t *testing.T, lc *localcfg.Config, old *projectpolicy.Policy) []config.Entry {
		t.Helper()
		body, _, _, _, err := policyNodeForPublish(t.Context(), lc, old, nil, false, false, false, nil)
		if err != nil {
			t.Fatalf("the publish refused a node 0.26.0 reads: %v", err)
		}
		var node struct {
			ImageCatalog *config.Catalog `json:"image_catalog"`
		}
		if err := json.Unmarshal(body, &node); err != nil {
			t.Fatalf("the published node does not decode: %v\n%s", err, body)
		}
		if node.ImageCatalog == nil {
			t.Fatalf("the published node carries no catalog: %s", body)
		}
		return node.ImageCatalog.Entries
	}
	oneContext := func(t *testing.T, got []config.Entry, want string, what string) {
		t.Helper()
		if len(got) != 1 || got[0].Source.Context != want {
			t.Errorf("%s: the published node's entries carry %+v, want the one entry and its context %q", what, got, want)
		}
	}

	oneContext(t, published(t, load(t, contextCatalogYAML), &projectpolicy.Policy{}), "ci/", "the config where the member came from")

	// The same member reaching the node from the other side: this machine's
	// config states no catalog, so the node about to be published is the one it
	// replaces.
	oneContext(t, published(t, load(t, ""), contextCatalogPolicy("ci/")), "ci/", "the node the member is carried on")

	// The control: the same catalog without the member publishes the same entry
	// with no context, so what this reads is the member and not the catalog.
	oneContext(t, published(t, load(t, noContextCatalogYAML), &projectpolicy.Policy{}), "", "the catalog with no member")
}

// TestPolicyConfigDriftSeesTheImageMapAndTheSwitches is the comparison the
// new members get (D1854, D1901, D1906): a config that states a mapping or an
// answer the node does not carry is exactly the gap `fugaro update` exists to
// close, and a config silent about either keeps the node's.
//
// The member's switch for the personal half of a workspace's credentials is the
// newest of the switches beside triage (R9 of docs/workspace-credentials/, WC6,
// D2972), and it takes the same two directions here because it is the same row:
// a written true against a node that says nothing is the difference the stage
// republishes for, a silent config against a node that says true reports
// nothing, and a written true the node already carries reports nothing either —
// the row must not republish the node on every run of the one command.
//
// The map's equal case is the one worth stating: what is compared is the JSON
// the node is written with, and the node's own spelling of a repository key is
// the escaped one (ImageMap), so a comparison done in the config's spelling
// would report a difference the operator cannot act on and republish the whole
// node on every run. The map rows are the escaping member's (RepoImages); the
// node's old member keeps one row of its own while a file still states it.
func TestPolicyConfigDriftSeesTheImageMapAndTheSwitches(t *testing.T) {
	file := func(mut func(*localcfg.Config)) *localcfg.Config {
		lc := &localcfg.Config{Budget: &localcfg.Budget{Mode: "enforce", PerRunUSD: 5}}
		if mut != nil {
			mut(lc)
		}
		return lc
	}
	node := func(mut func(*projectpolicy.Policy)) *projectpolicy.Policy {
		p := &projectpolicy.Policy{Version: projectpolicy.Version, Budget: projectpolicy.Budget{Mode: "enforce", PerRunUSD: 5}, Mobile: projectpolicy.DefaultMobile(), MobileCrashReports: projectpolicy.MobileCrashReportsForPublish(nil)}
		if mut != nil {
			mut(p)
		}
		return p
	}
	yes, no := true, false
	cases := []struct {
		name string
		file *localcfg.Config
		node *projectpolicy.Policy
		want []string
	}{
		{
			"the config maps a repository the node does not",
			file(func(lc *localcfg.Config) { lc.RepoImages = map[string]string{"github/acme/app": "tools"} }),
			node(nil),
			[]string{"repo_images"},
		},
		{
			"the config's map is the node's",
			file(func(lc *localcfg.Config) { lc.RepoImages = map[string]string{"github/acme/app": "tools"} }),
			node(func(p *projectpolicy.Policy) { p.RepoImages = projectpolicy.RepoImages{"github/acme/app": "tools"} }),
			nil,
		},
		{
			"the config maps a repository onto another entry",
			file(func(lc *localcfg.Config) { lc.RepoImages = map[string]string{"github/acme/app": "tools"} }),
			node(func(p *projectpolicy.Policy) { p.RepoImages = projectpolicy.RepoImages{"github/acme/app": "base"} }),
			[]string{"repo_images"},
		},
		{
			"the config is silent about the map and the node carries one",
			file(nil),
			node(func(p *projectpolicy.Policy) { p.RepoImages = projectpolicy.RepoImages{"github/acme/app": "tools"} }),
			nil,
		},
		{
			"the config unmaps what the node maps",
			file(func(lc *localcfg.Config) { lc.RepoImages = map[string]string{} }),
			node(func(p *projectpolicy.Policy) { p.RepoImages = projectpolicy.RepoImages{"github/acme/app": "tools"} }),
			[]string{"repo_images"},
		},
		{
			"the legacy map in the file is a difference of its own",
			file(func(lc *localcfg.Config) { lc.ImageMap = map[string]string{"acme/app": "tools"} }),
			node(nil),
			[]string{"image_map"},
		},
		{
			"the config answers no where the node answers nothing",
			file(func(lc *localcfg.Config) { lc.BakeRepos = &no }),
			node(nil),
			[]string{"bake_repos"},
		},
		{
			"the config answers no where the node answers yes",
			file(func(lc *localcfg.Config) { lc.BakeRepos = &no }),
			node(func(p *projectpolicy.Policy) { p.BakeRepos = &yes }),
			[]string{"bake_repos"},
		},
		{
			"the config's answer is the node's",
			file(func(lc *localcfg.Config) { lc.BakeRepos = &no }),
			node(func(p *projectpolicy.Policy) { p.BakeRepos = &no }),
			nil,
		},
		{
			"the config answers yes where the node answers no",
			file(func(lc *localcfg.Config) { lc.BakeRepos = &yes }),
			node(func(p *projectpolicy.Policy) { p.BakeRepos = &no }),
			[]string{"bake_repos"},
		},
		{
			"the config is silent about the switch and the node answers no",
			file(nil),
			node(func(p *projectpolicy.Policy) { p.BakeRepos = &no }),
			nil,
		},
		{
			"the config turns triage off where the node says nothing",
			file(func(lc *localcfg.Config) { lc.Triage = &no }),
			node(nil),
			[]string{"triage"},
		},
		{
			"the config's triage answer is the node's",
			file(func(lc *localcfg.Config) { lc.Triage = &no }),
			node(func(p *projectpolicy.Policy) { p.Triage = &no }),
			nil,
		},
		{
			"the config turns triage off where the node turns it on",
			file(func(lc *localcfg.Config) { lc.Triage = &no }),
			node(func(p *projectpolicy.Policy) { p.Triage = &yes }),
			[]string{"triage"},
		},
		{
			"the config is silent about triage and the node turns it off",
			file(nil),
			node(func(p *projectpolicy.Policy) { p.Triage = &no }),
			nil,
		},
		{
			"the config turns the personal half on where the node says nothing",
			file(func(lc *localcfg.Config) { lc.PersonalWorkspaceTokens = &yes }),
			node(nil),
			[]string{"personal_workspace_tokens"},
		},
		{
			"the config's personal-half answer is the node's",
			file(func(lc *localcfg.Config) { lc.PersonalWorkspaceTokens = &yes }),
			node(func(p *projectpolicy.Policy) { p.PersonalWorkspaceTokens = &yes }),
			nil,
		},
		{
			"the config is silent about the personal half and the node turns it on",
			file(nil),
			node(func(p *projectpolicy.Policy) { p.PersonalWorkspaceTokens = &yes }),
			nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, d := range policyConfigDrift(tc.file, tc.node, nil) {
				got = append(got, d.Member)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("policyConfigDrift = %v, want %v", got, tc.want)
			}
		})
	}
}

// localCloneURLBlock is the clone_urls block of the fixture's own config file,
// read back through the strict loader so a test asserts the file a publish
// reads rather than the bytes a run happened to write.
func localCloneURLBlock(t *testing.T, f *projectFixture) map[string]string {
	t.Helper()
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	return lc.CloneURLs
}

// nodeWithCloneURLs is the state the import is about: an installation whose
// published node carries the clone_urls block and whose config file states none,
// because the block had no other writer than the Firebase console until this
// release (G3, SD5, D842). The node is published first, so the file records its
// generation, and the block is then put on the node with the file's record moved
// with it — the block is the only thing the two sides disagree about, which is
// what makes the import the only work the run has.
//
// The block's keys are the escaped ones this package writes (escKey), and the
// canonical name is what every reader in Go sees.
func nodeWithCloneURLs(t *testing.T, f *projectFixture) {
	t.Helper()
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if block := localCloneURLBlock(t, f); block != nil {
		t.Fatalf("the fixture's config states a clone_urls block already: %v", block)
	}
	node, ok := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	if !ok {
		t.Fatalf("the node at %s is not an object", projectpolicy.PathShared())
	}
	node["clone_urls"] = map[string]any{
		"github%2Facme%2Fapp": "https://github.com/acme/app",
	}
	f.db.Set(projectpolicy.PathShared(), node)
	// The block was put on the node by another writer, so the generation this
	// machine's file records is the node's own again: without the move, this
	// run meets D854's three-way state (the node has moved past the one the
	// file was written from) and answers a re-seed instead of the import.
	recorded := recordedGeneration(t, f)
	setConfigJoined(t, f.path, func(s string) string {
		out := strings.Replace(s, "policy_generation: "+recorded, "policy_generation: "+nodeETag(t, f), 1)
		if out == s {
			t.Fatalf("the fixture's config does not record %q:\n%s", recorded, s)
		}
		return out
	})
}

// TestUpdateImportsTheNodesCloneURLsIntoTheLocalFile: the clone_urls block moved
// out of the node and into the local config (SD5, D842), and an installation
// whose node already carries one has it imported on the first `fugaro update`
// after that release (§6.4, D844). The block is printed, the file is written
// with the backup-and-atomic triple, and the run says the file is the block's
// source from then on — because that is the half of the move the operator has
// to know to change a clone URL again, and the node is not rewritten: an import
// moves where the block is written, it does not publish anything.
func TestUpdateImportsTheNodesCloneURLsIntoTheLocalFile(t *testing.T) {
	const (
		canonical = "github/acme/app"
		url       = "https://github.com/acme/app"
	)
	f := newProjectFixture(t, "")
	nodeWithCloneURLs(t, f)
	nodeBefore := nodeJSON(t, f, projectpolicy.PathShared())
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo || !strings.Contains(st.Detail, "clone_urls") {
		t.Fatalf("the check says %s %q, want the import this run makes", st.State, st.Detail)
	}
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the import was refused: %v\n%s", err, out)
	}
	if got := localCloneURLBlock(t, f)[canonical]; got != url {
		t.Errorf("the local config's clone_urls[%s] = %q, want the node's own entry", canonical, got)
	}
	if after := nodeJSON(t, f, projectpolicy.PathShared()); after != nodeBefore {
		t.Errorf("the import rewrote the node:\nbefore %s\nafter  %s", nodeBefore, after)
	}
	if !strings.Contains(out, "clone_urls "+canonical+": "+url) {
		t.Errorf("the import does not print the entry it wrote:\n%s", out)
	}
	// The sentence the operator has to read is that the file is the source from
	// now on: the block has lived in the published node since before this
	// release, and a run that moved it silently would leave them editing the
	// node's copy for ever (and `fugaro project clone-url` editing another).
	if !strings.Contains(out, "imported into "+f.path) || !strings.Contains(out, "the file is the block's source from now on") {
		t.Errorf("the import does not say what it wrote and that the file is the source from now on:\n%s", out)
	}
	if backups, err := filepath.Glob(f.path + ".bak-*"); err != nil {
		t.Fatal(err)
	} else if len(backups) == 0 {
		t.Errorf("the import wrote %s with no backup of what it replaced", f.path)
	}
	// The file every other writer of this installation reads is still whole:
	// the import is one edit through the shared editor, not a rewrite of the
	// document (D790).
	if text := readFileString(t, f.path); !strings.Contains(text, "name: aurora") || !strings.Contains(text, "repos:") {
		t.Errorf("the import dropped what it does not touch:\n%s", text)
	}
}

// TestUpdateImportsTheBlockOnlyOnce: the import is the first update's business.
// The second run meets a file that states the block, so it is the block's source
// and there is nothing left to import — a run that imported again would rewrite
// the file on every update, which is the same as never letting an operator's own
// edit stand.
func TestUpdateImportsTheBlockOnlyOnce(t *testing.T) {
	f := newProjectFixture(t, "")
	nodeWithCloneURLs(t, f)
	if _, err := newMigrationRig(t, f, &initOptions{}).apply(t, true); err != nil {
		t.Fatal(err)
	}
	after := readFileString(t, f.path)
	out, err := newMigrationRig(t, f, &initOptions{}).apply(t, true)
	if err != nil {
		t.Fatalf("the second update was refused: %v\n%s", err, out)
	}
	if got := readFileString(t, f.path); got != after {
		t.Errorf("the second update rewrote the file:\nbefore %s\nafter  %s", after, got)
	}
}

// TestUpdateImportDeclinedLeavesBothSidesUntouched: a person who answers no to
// the import gets what they declined and nothing else — the file it would have
// rewritten and the node it was read from are exactly as they were (D844,
// §6.4). The block is the node's own until the import is accepted, so the runs
// of the project keep cloning from the URLs they clone from today.
func TestUpdateImportDeclinedLeavesBothSidesUntouched(t *testing.T) {
	f := newProjectFixture(t, "")
	nodeWithCloneURLs(t, f)
	nodeBefore := nodeJSON(t, f, projectpolicy.PathShared())
	fileBefore := readFileString(t, f.path)
	// --ask on a managed project is the flag that puts a confirmation back, and
	// the import takes the stage's own write confirmation (confirmStageWrite):
	// the run is refused where nobody can answer, and answered here with "no".
	h := newMigrationRig(t, f, &initOptions{ask: true})
	h.managedGate()
	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader("n\n"))
	h.cmd.Flags().Bool("ask", true, "")

	_, err := h.apply(t, false)
	if err == nil {
		t.Fatal("the import was written although the answer was no")
	}
	if !strings.Contains(err.Error(), "not confirmed") {
		t.Fatalf("the refusal is not the declined confirmation: %v", err)
	}
	if got := localCloneURLBlock(t, f); got != nil {
		t.Errorf("the declined import wrote the block anyway: %v", got)
	}
	if got := readFileString(t, f.path); got != fileBefore {
		t.Errorf("the declined import wrote the file:\nbefore %s\nafter  %s", fileBefore, got)
	}
	if got := nodeJSON(t, f, projectpolicy.PathShared()); got != nodeBefore {
		t.Errorf("the declined import wrote the node:\nbefore %s\nafter  %s", nodeBefore, got)
	}
}

// TestUpdateSeedsNothingWhenTheNodeCarriesNeitherBlock: an installation whose
// node carries no clone_urls block is not given one in its file. A block seeded
// empty would be the file *stating* that the project gives no repository a URL —
// which is what takes a published block away (localcfg.Config.CloneURLsEffective)
// — so a default written into a file nobody wrote is not a harmless nicety but
// the thing that stops every node-carrying installation from cloning (D843).
func TestUpdateSeedsNothingWhenTheNodeCarriesNeitherBlock(t *testing.T) {
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if block := localCloneURLBlock(t, f); block != nil {
		t.Fatalf("the publish wrote a clone_urls block this test is about the absence of: %v", block)
	}
	h := newMigrationRig(t, f, &initOptions{})
	if _, err := h.apply(t, true); err != nil {
		t.Fatal(err)
	}
	if block := localCloneURLBlock(t, f); block != nil {
		t.Errorf("a run seeded a clone_urls block into a file nobody wrote: %v", block)
	}
	if text := readFileString(t, f.path); strings.Contains(text, "clone_urls") {
		t.Errorf("the file carries a clone_urls key the operator never wrote:\n%s", text)
	}
}

// TestUpdatePublishesTheCloneURLsTheConfigStates: the file is the block's source
// (SD5, D842), and `fugaro project clone-url set` names `fugaro update` as the
// one command that publishes it. The comparison the publish is planned from has
// to see the block, or the command would name a step that quietly does nothing:
// the node would keep the URL it has and the operator's edit would never reach a
// run.
func TestUpdatePublishesTheCloneURLsTheConfigStates(t *testing.T) {
	fakeTerminal(t) // a changed or newly derived member needs a terminal (D4845)
	f := newProjectFixture(t, "clone_urls:\n  github/acme/app: https://github.com/acme/app\n")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	node, ok := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	if !ok {
		t.Fatalf("the node at %s is not an object", projectpolicy.PathShared())
	}
	// The node's copy is the source the file has just replaced (§6.4's state,
	// one release later): another URL for the same repository, and one member
	// beside it that this binary reads as no canonical name at all.
	node["clone_urls"] = map[string]any{
		"github%2Facme%2Fapp":   "https://github.com/acme/app.git",
		"github%2Facme%2Fother": "https://github.com/acme/other.git",
	}
	f.db.Set(projectpolicy.PathShared(), node)
	setConfigJoined(t, f.path, func(s string) string {
		// An edit of the file is what a run records a generation for: the
		// record is what refuses a publish over a newer node (D854), and this
		// run is about the block alone.
		out, err := yamledit.SetScalar([]byte(s), []string{"policy_generation"}, nodeETag(t, f))
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	})
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo || !strings.Contains(st.Detail, "clone_urls") {
		t.Fatalf("the check says %s %q, want the block the config states", st.State, st.Detail)
	}
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the publish was refused: %v\n%s", err, out)
	}
	pol := publishedPolicy(t, f)
	if got := pol.CloneURL("github/acme/app"); got != "https://github.com/acme/app" {
		t.Errorf("CloneURL(github/acme/app) = %q, want the URL this machine's config states", got)
	}
	if got := pol.CloneURL("github/acme/other"); got != "" {
		t.Errorf("CloneURL(github/acme/other) = %q, want none: the config states no entry for it and the node's copy is the source the file replaced", got)
	}
	// The stage's own diff is a diff of members, one line per member the two
	// sides disagree on — the entries are the explicit door's
	// (TestBuildProjectPolicyPublishesTheLocalBlocksAndNotTheNodesCopy) — and
	// the check names the block, so the operator knows what the update is
	// about before they confirm it.
	if !strings.Contains(out, "clone_urls") {
		t.Errorf("the plan does not name the block it publishes:\n%s", out)
	}
}

// TestUpdateTakesThePublishedBlockAwayWhenTheConfigWritesAnEmptyOne: the other
// half of the keep rule (SD5, D842) — a written block with no entry is the
// file's own statement that the project gives no repository a URL, and the
// publish is what acts on it: the member the node carries is dropped and a run
// clones from its provider's own URL again.
//
// It is pinned here because it is the door `project clone-url rm`'s refusal
// points the operator at. That command cannot write the statement (the shared
// editor writes no empty mapping yet), so the file is written by hand here,
// exactly as the refusal tells them to; a refusal that named a door this
// publish did not honour would be the same silent no-op the review found, one
// step further on.
func TestUpdateTakesThePublishedBlockAwayWhenTheConfigWritesAnEmptyOne(t *testing.T) {
	fakeTerminal(t) // a changed or newly derived member needs a terminal (D4845)
	f := newProjectFixture(t, "")
	nodeWithCloneURLs(t, f)
	setConfig(t, f, func(s string) string { return s + "clone_urls: {}\n" })
	block := localCloneURLBlock(t, f)
	if block == nil || len(block) != 0 {
		t.Fatalf("the config states %v, want the written block with no entry", block)
	}
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo || !strings.Contains(st.Detail, "clone_urls") {
		t.Fatalf("the check says %s %q, want the block the config takes away", st.State, st.Detail)
	}
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the publish was refused: %v\n%s", err, out)
	}
	node, ok := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	if !ok {
		t.Fatalf("the node at %s is not an object", projectpolicy.PathShared())
	}
	if _, carried := node["clone_urls"]; carried {
		t.Errorf("the published node still carries clone_urls %v, want the member gone: the file states there are none", node["clone_urls"])
	}
	if got := publishedPolicy(t, f).CloneURL("github/acme/app"); got != "" {
		t.Errorf("CloneURL(github/acme/app) = %q, want none: the file states the project gives no repository a URL", got)
	}
	// The node is not the only side: the file the operator wrote stays exactly
	// as they wrote it, empty block and all — the run publishes it, it does not
	// rewrite it (D790, §9).
	if block := localCloneURLBlock(t, f); block == nil || len(block) != 0 {
		t.Errorf("the file reads back as %v, want the written block with no entry", block)
	}
}

// imageTokensPrices is the local config's model_prices block with one entry
// carrying the per-image token ceiling V2 added (D2001): the member
// policyImageTokensRefusal is about. The model is one the built-in table
// knows, so the block is the shape a publish accepts everywhere else.
const imageTokensPrices = "model_prices:\n  claude-sonnet-5-5: { input_per_m: 2, output_per_m: 10, image_tokens: 2000 }\n"

// imageTokensPolicy is that block as a node: the member is judged on the node
// about to be published and not on the config that states it, so a test has to
// be able to hand one in directly — that is the state a machine whose config
// says nothing about model_prices meets when the published node carries it.
func imageTokensPolicy() *projectpolicy.Policy {
	rate, tokens := 2.0, int64(2000)
	return &projectpolicy.Policy{Prices: projectpolicy.Prices{
		"claude-sonnet-5-5": {InputPerM: &rate, OutputPerM: &rate, ImageTokens: &tokens},
	}}
}

// TestImageTokensInAPolicyIsRefusedForAnOlderImage asks the guard directly and
// through the door both publish paths take. While the installation's base image
// predates visionSince the member is refused, naming the models that carry it,
// the release and the image to move — an older runner decodes the published
// node strictly and refuses the whole node, so every run of the project would
// fail until someone removed the member. The release itself, one above it, an
// installation with no base image and one whose base image is not a release all
// publish: the gate is the member's and the release's, not model_prices.
//
// The door's own half is the second fixture: without the call
// policyNodeForPublish makes, the publish builds the node and returns it, and
// nothing else in the package asks about the member.

// craftMembersYAML is the operator's three craft blocks in the local config's
// own spelling (localcfg's `credentials`, `pools` and `crafts`): a named
// credential, a pool of it with an owner, and the crafts that choose among
// them. MC18 makes the publish their writer, so every test below that is about
// the config's own blocks publishes this file.
const craftMembersYAML = "credentials:\n" +
	"  - { name: acme-main, type: openrouter }\n" +
	"pools:\n" +
	"  - { name: acme-pool, strategy: failover, members: [acme-main, vertex], owner: owner@example.com }\n" +
	"crafts:\n" +
	"  coder: { model: claude-opus-5-5, access: acme-pool }\n" +
	"  security-review: { access: acme-main }\n"

// craftLoosePoolYAML is that file with a second pool that names no owner, which
// is what `fugaro accounts pool add` writes today (its --owner flag is the
// config-ownership plan's, N4): a pool that is saved in the file, is never
// published, and is named in one line (D2608).
const craftLoosePoolYAML = "credentials:\n" +
	"  - { name: acme-main, type: openrouter }\n" +
	"pools:\n" +
	"  - { name: acme-pool, strategy: failover, members: [acme-main, vertex], owner: owner@example.com }\n" +
	"  - { name: acme-loose, members: [acme-main] }\n" +
	"crafts:\n" +
	"  coder: { model: claude-opus-5-5, access: acme-pool }\n" +
	"  security-review: { access: acme-main }\n"

// craftMemberKeys is the three members of a node a craft family writes: the
// crafts, their credentials and their pools.
var craftMemberKeys = []string{"crafts", "craft_credentials", "craft_pools"}

// craftMembersOf is the three members of a node as the document they are, for a
// comparison that is about them and nothing else. A test that wants "the
// publish left them alone" compares two of these rather than two whole nodes:
// every other member of the node is the publish's own business.
func craftMembersOf(t *testing.T, f *projectFixture) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(nodeJSON(t, f, projectpolicy.PathShared())), &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	for _, k := range craftMemberKeys {
		if v, ok := doc[k]; ok {
			out[k] = v
		}
	}
	return out
}

// nodeMembersExcept is the whole node without the members named, which is the
// other half of "these members and nothing else moved": craftMembersOf returns
// those three and nothing else, so a comparison that deleted them from its
// answer would compare {} with {} whatever the publish did.
func nodeMembersExcept(t *testing.T, f *projectFixture, except ...string) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(nodeJSON(t, f, projectpolicy.PathShared())), &doc); err != nil {
		t.Fatal(err)
	}
	for _, k := range except {
		delete(doc, k)
	}
	return doc
}

// membersText is a map of node members as one comparable string: encoding/json
// sorts the keys of every map it writes, so two documents that carry the same
// members print the same line whatever order they were built in.
func membersText(t *testing.T, m map[string]any) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestPublishWritesTheCraftsFromTheConfig is MC18's red step: the node's
// crafts, their credentials and their pools are the operator's own config, so a
// publish that carried the node's copies over left the file's credential, pool
// and crafts reaching no run at all.
//
// The entry the file states under a name the node already holds is the sharpest
// half of it — the file's type and the file's members win the node's — and the
// other half is the entry it does not state: a definition this file says
// nothing about is the node's own and stays, because a publish never drops a
// definition (D2608's plan keeps the removal for the explicit unset, and
// `fugaro update` must converge over a node another machine wrote).
func TestPublishWritesTheCraftsFromTheConfig(t *testing.T) {
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	node := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	node["craft_credentials"] = []any{
		map[string]any{"name": "acme-main", "type": "anthropic"},
		map[string]any{"name": "other-main", "type": "anthropic"},
	}
	node["craft_pools"] = []any{
		map[string]any{"name": "acme-pool", "members": []any{"other-main"}, "owner": "other@example.com"},
		map[string]any{"name": "other-pool", "members": []any{"other-main"}, "owner": "other@example.com"},
	}
	node["crafts"] = map[string]any{"coder": map[string]any{"model": "claude-sonnet-5", "access": "other-pool"}}
	f.db.Set(projectpolicy.PathShared(), node)

	rewriteProjectConfig(t, f, craftMembersYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	p := publishedPolicy(t, f)
	if len(p.CraftCredentials) != 2 {
		t.Fatalf("craft_credentials = %+v, want the config's credential beside the node's own", p.CraftCredentials)
	}
	if got := p.CraftCredentials[0]; got.Name != "acme-main" || got.Type != config.CredentialTypeOpenRouter {
		t.Errorf("craft_credentials[0] = %+v, want acme-main of type %s: the file's entry is what the node is written with", got, config.CredentialTypeOpenRouter)
	}
	if got := p.CraftCredentials[1]; got.Name != "other-main" || got.Type != config.CredentialTypeAnthropic {
		t.Errorf("craft_credentials[1] = %+v, want the node's own other-main: the file states nothing about it", got)
	}
	if len(p.CraftPools) != 2 {
		t.Fatalf("craft_pools = %+v, want the config's pool beside the node's own", p.CraftPools)
	}
	if got := p.CraftPools[0]; got.Name != "acme-pool" || !slices.Equal(got.Members, []string{"acme-main", "vertex"}) ||
		got.StrategyOrDefault() != config.PoolStrategyFailover || got.Owner != "owner@example.com" {
		t.Errorf("craft_pools[0] = %+v, want the file's pool: its members, its strategy and its owner", got)
	}
	if got := p.CraftPools[1]; got.Name != "other-pool" {
		t.Errorf("craft_pools[1] = %+v, want the node's own other-pool", got)
	}
	if p.Crafts == nil {
		t.Fatal("crafts = nil, want the block the file states")
	}
	if got := p.Crafts.Coder; got.Model != "claude-opus-5-5" || got.Access != "acme-pool" {
		t.Errorf("crafts.coder = %+v, want the file's model and access", got)
	}
	if got := p.Crafts.SecurityReview; got.Model != "" || got.Access != "acme-main" {
		t.Errorf("crafts.security-review = %+v, want the access the file states and no model", got)
	}
}

// TestPublishIsTheNodeTheOperatorWrote: a project that has never published a
// node gets exactly the three blocks its config states, member by member. It is
// the first-publish half of the rule above — there is no node to carry anything
// over from — and it is what makes the pair of them a publish that is the
// operator's document rather than a merge in one direction.
func TestPublishIsTheNodeTheOperatorWrote(t *testing.T) {
	f := newProjectFixture(t, craftMembersYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	p := publishedPolicy(t, f)
	if want := []config.Credential{{Name: "acme-main", Type: config.CredentialTypeOpenRouter}}; !slices.Equal(p.CraftCredentials, want) {
		t.Errorf("craft_credentials = %+v, want %+v", p.CraftCredentials, want)
	}
	want := []config.Pool{{Name: "acme-pool", Strategy: config.PoolStrategyFailover,
		Members: []string{"acme-main", "vertex"}, Owner: "owner@example.com"}}
	if len(p.CraftPools) != 1 || p.CraftPools[0].Name != want[0].Name ||
		!slices.Equal(p.CraftPools[0].Members, want[0].Members) ||
		p.CraftPools[0].Strategy != want[0].Strategy || p.CraftPools[0].Owner != want[0].Owner {
		t.Errorf("craft_pools = %+v, want %+v", p.CraftPools, want)
	}
	if p.Crafts == nil {
		t.Fatal("crafts = nil, want the block the config states")
	}
	wantCrafts := config.Crafts{
		Coder:          config.Craft{Model: "claude-opus-5-5", Access: "acme-pool"},
		SecurityReview: config.Craft{Access: "acme-main"},
	}
	if *p.Crafts != wantCrafts {
		t.Errorf("crafts = %+v, want %+v", *p.Crafts, wantCrafts)
	}
}

// TestPublishOfAConfigWithNoCraftsKeepsTheNodes: a machine whose file states
// none of the three keeps the node's blocks, byte for byte. It is the rule that
// leaves a config predating the keys, and an owner who never wrote one, with
// the node exactly as it was — the alternative is not a refusal but a deletion,
// silently, since this release reads the blocks that would go.
//
// The two spellings of "no crafts" are one answer, which is the node's own rule
// (an empty crafts block is no block): a file that writes `crafts: {}` keeps
// the node's block exactly as one that writes nothing does.
func TestPublishOfAConfigWithNoCraftsKeepsTheNodes(t *testing.T) {
	// The blocks as the publisher itself writes them, from a config that states
	// all three: what a later release, another machine or the hand that wrote
	// them by hand leaves on a node.
	writer := newProjectFixture(t, craftMembersYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	held := craftMembersOf(t, writer)

	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	node := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	for k, v := range held {
		node[k] = v
	}
	f.db.Set(projectpolicy.PathShared(), node)

	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatal(err)
	}
	if got := membersText(t, craftMembersOf(t, f)); got != membersText(t, held) {
		t.Errorf("the publish of a config that states none changed the node's members:\n got %s\nwant %s", got, membersText(t, held))
	}
	// A kept member that printed nothing is the diff an operator who deleted the
	// key reads as "it is gone": the value is unchanged, so no +/- line of the
	// diff mentions it.
	for _, want := range []string{"craft_credentials kept:", "craft_pools kept:", "crafts kept:"} {
		if !strings.Contains(out, want) {
			t.Errorf("the diff does not say the member is kept (%q):\n%s", want, out)
		}
	}
	// The empty block is the absent one, so it keeps them too.
	rewriteProjectConfig(t, f, "crafts: {}\n")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if got := membersText(t, craftMembersOf(t, f)); got != membersText(t, held) {
		t.Errorf("a file that writes an empty crafts block changed the node's members:\n got %s\nwant %s", got, membersText(t, held))
	}
}

// TestPublishDiffNamesTheCraftLines: the three members are a spending and an
// egress grant (F12, D1628), so a publish that wrote them prints the line every
// other operator-written block prints. A credential is one line per name, a
// pool one line per name carrying its members, its strategy and the people it
// is served to, and a craft one line per craft with the model and the access it
// sets — a line that said only "craft_pools acme-pool" would hide a member
// added to the pool, which is the whole of what the operator is reading for.
//
// And a pool the node cannot carry — the ownerless one `accounts pool add`
// writes — is named in one line rather than written: the node would be one this
// Fugaro refuses to read back (config.ValidatePublishedPools), so a publish
// that wrote it would stop both doors, and one that dropped it silently would
// leave the operator with a pool in the file and nothing anywhere saying why no
// run serves it (D2608).
func TestPublishDiffNamesTheCraftLines(t *testing.T) {
	f := newProjectFixture(t, craftMembersYAML)
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"+ craft_credentials acme-main: openrouter",
		"+ craft_pools acme-pool: members acme-main, vertex, strategy failover, owner owner@example.com",
		"+ crafts coder: model claude-opus-5-5, access acme-pool",
		"+ crafts security-review: access acme-main",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the diff does not name the member (%q):\n%s", want, out)
		}
	}
	rewriteProjectConfig(t, f, craftLoosePoolYAML)
	out, _, err = execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("a config holding an ownerless pool failed the publish: %v", err)
	}
	if !strings.Contains(out, "craft_pools acme-loose not published: owner is required") {
		t.Errorf("the diff does not name the pool the node cannot carry:\n%s", out)
	}
	p := publishedPolicy(t, f)
	for _, pool := range p.CraftPools {
		if pool.Name == "acme-loose" {
			t.Errorf("the publish wrote the ownerless pool: %+v", pool)
		}
	}
}

// TestUpdateNamesThePoolTheNodeCannotCarry: D2608's answer is one line at both
// doors — an ownerless local pool is saved, is not published, and is named, and
// neither door fails on it — and the update door's diff is not the explicit
// door's: it is built from the drift, and a pool that can never reach the node
// is deliberately no drift row (a row reporting it would fire on every run and
// never converge, the HARD RULE's own loss). So the line is printed beside that
// diff from the publisher's own function, and an operator whose update carries
// such a pool reads what happened to it instead of finding a pool in the file
// and nothing anywhere saying why no run serves it.
//
// The pool is the only craft member the file states, and its member is the
// built-in vertex, so the publish adds no grant the gate would ask a name for:
// what this test is about is the line, not the widening.
func TestUpdateNamesThePoolTheNodeCannotCarry(t *testing.T) {
	f := newProjectFixture(t, "pools:\n  - { name: acme-loose, members: [vertex] }\n")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	h := newMigrationRig(t, f, &initOptions{})

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("a config holding an ownerless pool failed the update: %v\n%s", err, out)
	}
	if !strings.Contains(out, "craft_pools acme-loose not published: owner is required") {
		t.Errorf("the update's diff does not name the pool the node cannot carry:\n%s", out)
	}
	if got := publishedPolicy(t, f).CraftPools; len(got) != 0 {
		t.Errorf("the update wrote the ownerless pool: %+v", got)
	}
}

// TestPolicyCraftWideningNamesTheGrants: the craft members are the node's
// spending and egress grant (F12/D1628), so a publish that adds or rewrites one
// is the class the typed name guards — and which members those are is read here,
// one by one, because the gate's decision is this comparison and nothing else
// (update_managed.go's gateStep). A pool is compared whole: a member added to it,
// a strategy, an owner or a roster that moves is one grant another run is served
// by, so it is as much a widening as the pool itself.
//
// Two things are NOT widenings and are pinned beside them: a craft's model, which
// decides what a stage runs and not whose credential it spends, and the member
// MC4's conversion derives on an installation whose config predates the craft
// keys (init_craft_migrate.go) — a credential under an account's own name, and a
// craft key that is the account THAT craft's stages run on. Counting that one
// would make the first `fugaro update` after this release a step the owner has to
// answer for by name, and the HARD RULE's own migration is not the operator's
// decision to confirm. The account's own NAME is not the exemption: a craft moved
// onto ANOTHER account the config declares is a widening, and the two cases below
// pin one craft each: the review craft's derived key exempt, the coder craft's
// key naming the account its stages do not run on reported.
func TestPolicyCraftWideningNamesTheGrants(t *testing.T) {
	const acmeCoder = "claude-opus-5-5"
	policyOf := func(creds []config.Credential, pools []config.Pool, crafts *config.Crafts) *projectpolicy.Policy {
		return &projectpolicy.Policy{CraftCredentials: creds, CraftPools: pools, Crafts: crafts}
	}
	crafts := func(coder config.Craft) *config.Crafts { return &config.Crafts{Coder: coder} }
	creds := func(cs ...config.Credential) []config.Credential { return cs }
	pools := func(ps ...config.Pool) []config.Pool { return ps }
	pool := func(ps ...func(*config.Pool)) config.Pool {
		p := config.Pool{Name: "acme-pool", Strategy: config.PoolStrategyFailover, Members: []string{"acme-main"}, Owner: "owner@example.com"}
		for _, edit := range ps {
			edit(&p)
		}
		return p
	}
	// The migration's own fixture: the installation one release behind, whose
	// account keys are team-a and team-b (init_craft_migrate_test.go).
	lc := parseLocalConfig(t, previousInstallation)

	for _, tc := range []struct {
		name     string
		old, new *projectpolicy.Policy
		want     []string
	}{
		{
			name: "a credential the node does not hold",
			new:  policyOf(creds(config.Credential{Name: "acme-main", Type: config.CredentialTypeOpenRouter}), nil, nil),
			want: []string{"craft_credentials acme-main (not set) -> " + config.CredentialTypeOpenRouter},
		},
		{
			name: "a credential whose type changes",
			old:  policyOf(creds(config.Credential{Name: "acme-main", Type: config.CredentialTypeOpenRouter}), nil, nil),
			new:  policyOf(creds(config.Credential{Name: "acme-main", Type: config.CredentialTypeAnthropic}), nil, nil),
			want: []string{"craft_credentials acme-main " + config.CredentialTypeOpenRouter + " -> " + config.CredentialTypeAnthropic},
		},
		{
			name: "a pool the node does not hold",
			new:  policyOf(nil, pools(pool()), nil),
			want: []string{"craft_pools acme-pool (not set) -> members acme-main, strategy failover, owner owner@example.com"},
		},
		{
			name: "a member added to a pool",
			old:  policyOf(nil, pools(pool()), nil),
			new:  policyOf(nil, pools(pool(func(p *config.Pool) { p.Members = []string{"acme-main", "vertex"} })), nil),
			want: []string{"craft_pools acme-pool members acme-main, strategy failover, owner owner@example.com -> members acme-main, vertex, strategy failover, owner owner@example.com"},
		},
		{
			name: "a pool's strategy",
			old:  policyOf(nil, pools(pool()), nil),
			new:  policyOf(nil, pools(pool(func(p *config.Pool) { p.Strategy = config.PoolStrategyRoundRobin })), nil),
			want: []string{"craft_pools acme-pool members acme-main, strategy failover, owner owner@example.com -> members acme-main, strategy " + config.PoolStrategyRoundRobin + ", owner owner@example.com"},
		},
		{
			name: "a pool's owner",
			old:  policyOf(nil, pools(pool()), nil),
			new:  policyOf(nil, pools(pool(func(p *config.Pool) { p.Owner = "other@example.com" })), nil),
			want: []string{"craft_pools acme-pool members acme-main, strategy failover, owner owner@example.com -> members acme-main, strategy failover, owner other@example.com"},
		},
		{
			name: "a pool's roster",
			old:  policyOf(nil, pools(pool()), nil),
			new:  policyOf(nil, pools(pool(func(p *config.Pool) { p.AllowedUsers = []string{"dev@example.com"} })), nil),
			want: []string{"craft_pools acme-pool members acme-main, strategy failover, owner owner@example.com -> members acme-main, strategy failover, owner owner@example.com, allowed_users dev@example.com"},
		},
		{
			// The access alone: the model beside it is no grant, which the case
			// below pins from the other side.
			name: "a craft's access",
			old:  policyOf(nil, nil, crafts(config.Craft{Model: acmeCoder, Access: "acme-main"})),
			new:  policyOf(nil, nil, crafts(config.Craft{Model: acmeCoder, Access: "acme-pool"})),
			want: []string{"crafts coder.access acme-main -> acme-pool"},
		},
		{
			name: "nothing for a craft's model",
			old:  policyOf(nil, nil, crafts(config.Craft{Model: acmeCoder})),
			new:  policyOf(nil, nil, crafts(config.Craft{Model: "claude-sonnet-5"})),
		},
		{
			name: "nothing for a grant the node already holds and this publish does not change",
			old:  policyOf(creds(config.Credential{Name: "acme-main", Type: config.CredentialTypeOpenRouter}), nil, nil),
			new:  policyOf(creds(config.Credential{Name: "acme-main", Type: config.CredentialTypeOpenRouter}), nil, nil),
		},
		{
			name: "nothing for a grant this publish takes away",
			old:  policyOf(creds(config.Credential{Name: "acme-main", Type: config.CredentialTypeOpenRouter}), nil, nil),
			new:  policyOf(nil, nil, nil),
		},
		{
			name: "nothing for the migration's credential and the craft key naming it",
			new: policyOf(
				creds(config.Credential{Name: "team-a", Type: config.CredentialTypeClaudeOAuth}),
				nil,
				crafts(config.Craft{Model: acmeCoder, Access: "team-a"}),
			),
		},
		{
			// The exemption is read per craft: the review craft's stages run on
			// team-b (stages.review_first), which is the account the conversion
			// writes for IT — so the account that is not the coder's derived key
			// is this craft's own, and its key is no widening.
			name: "nothing for the migration's craft key on the account that craft runs on",
			new: policyOf(
				creds(config.Credential{Name: "team-b", Type: config.CredentialTypeClaudeOAuth}),
				nil,
				&config.Crafts{Review: config.Craft{Model: acmeCoder, Access: "team-b"}},
			),
		},
		{
			// And it is the derived VALUE and not the account's name: the
			// coder's stages run on team-a, so this access is one the conversion
			// does not write, and it moves the craft's calls onto an account with
			// its own allow_data_to. A session that edits the config alone
			// publishes it nowhere.
			name: "a craft's access moved onto another account the config declares",
			new: policyOf(
				creds(config.Credential{Name: "team-b", Type: config.CredentialTypeClaudeOAuth}),
				nil,
				crafts(config.Craft{Model: acmeCoder, Access: "team-b"}),
			),
			want: []string{"crafts coder.access (not set) -> team-b"},
		},
		{
			// The name is the account's and the type is not: a key credential of
			// the operator's own under an account's name is not what the
			// conversion writes, and it spends a different secret.
			name: "a credential under an account's name of another type",
			new: policyOf(
				creds(config.Credential{Name: "team-a", Type: config.CredentialTypeOpenRouter}),
				nil,
				crafts(config.Craft{Model: acmeCoder, Access: "team-a"}),
			),
			want: []string{"craft_credentials team-a (not set) -> " + config.CredentialTypeOpenRouter},
		},
		{
			// The whole of the member and not its name: a value the node holds
			// and this publish repoints is the operator's own, whoever writes it.
			name: "a craft's access repointed onto an account the config declares",
			old:  policyOf(nil, nil, crafts(config.Craft{Model: acmeCoder, Access: "acme-main"})),
			new:  policyOf(nil, nil, crafts(config.Craft{Model: acmeCoder, Access: "team-a"})),
			want: []string{"crafts coder.access acme-main -> team-a"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := tc.old
			if old == nil {
				old = &projectpolicy.Policy{}
			}
			got := policyCraftWidening(old, tc.new, lc)
			if len(got) != len(tc.want) {
				t.Fatalf("policyCraftWidening = %+v, want each of %v", got, tc.want)
			}
			for i, c := range got {
				if line := c.Member + " " + c.Was + " -> " + c.Now; line != tc.want[i] {
					t.Errorf("widening %d = %q, want %q", i, line, tc.want[i])
				}
			}
			// The same comparison spells a member the same way the diff does:
			// this is what the operator reads, in both places.
			for _, c := range got {
				if _, ok := policyCraftGrantValues(tc.new)[c.Member]; !ok {
					t.Errorf("the widening names %q, which is no member of the diff's own lines", c.Member)
				}
			}
		})
	}
}

// TestPolicyVersionUnchangedByTheCraftMembers: the three members have existed
// since 0.24.0 with the types they have, and what this release changes is which
// VALUES are in them (D1667). A value is not a shape, so the node's version
// does not move — and a release that bumped it here would refuse every older
// CLI the project's own node for a change no runner has to enforce.
//
// The version this test holds the publish to is read from the constant rather
// than typed: what it is about is that the craft members write no version of
// their own, and a number spelled here would fail for every later bump instead
// (the craft members' own premise is pinned where it belongs, in
// projectpolicy's tests of the members).
func TestPolicyVersionUnchangedByTheCraftMembers(t *testing.T) {
	f := newProjectFixture(t, craftMembersYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if got, _ := nodeAt(f.db.Value(projectpolicy.PathShared()), "version"); fmt.Sprintf("%v", got) != fmt.Sprint(projectpolicy.Version) {
		t.Errorf("the published version = %v (%T), want %d: the craft members move no version", got, got, projectpolicy.Version)
	}
	if p := publishedPolicy(t, f); p.Version != projectpolicy.Version {
		t.Errorf("the node decodes at version %d, want %d", p.Version, projectpolicy.Version)
	}
	if len(publishedPolicy(t, f).CraftCredentials) == 0 {
		t.Error("the node carries no craft_credentials, so this test says nothing about the version they are written at")
	}
}

// TestNoPublishedCraftTurnsLevelThreeOn: the security-review craft decides the
// model and the access of the adversarial review WHEN it runs, and nothing
// else: the switch that turns level 3 on is the review levels' own (F14,
// internal/rigor and internal/recipe). So a publish of a config that states the
// security-review craft writes the craft and moves nothing else — the two nodes
// here differ in the three craft members and in nothing at all, and the floor
// the operator wrote is the floor the runs read, with no level added to it.
func TestNoPublishedCraftTurnsLevelThreeOn(t *testing.T) {
	const floor = "review_floor:\n  critical: [l2]\n"
	f := newProjectFixture(t, floor+craftMembersYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	g := newProjectFixture(t, floor)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	p := publishedPolicy(t, f)
	if p.Crafts == nil || p.Crafts.SecurityReview.Access == "" {
		t.Fatalf("the node carries no security-review craft: %+v", p.Crafts)
	}
	// Everything but the three members is the same node: the craft key added no
	// member beside itself, and the floor is one of them.
	if got, want := membersText(t, nodeMembersExcept(t, f, craftMemberKeys...)), membersText(t, nodeMembersExcept(t, g, craftMemberKeys...)); got != want {
		t.Errorf("the craft members moved another member of the node:\n got %s\nwant %s", got, want)
	}
	floorNow, ok := nodeAt(f.db.Value(projectpolicy.PathShared()), "review_floor")
	if !ok {
		t.Fatal("the node carries no review_floor, so this test says nothing about level 3")
	}
	if got := fmt.Sprintf("%v", floorNow); got != "map[critical:[l2]]" {
		t.Errorf("review_floor = %s, want map[critical:[l2]]: no craft key turns a level on", got)
	}
}

// TestTheNodeRefusesACraftAccessItCannotServe: the two documents are held to
// their own rules, and neither the config nor the node is written against the
// other's. A craft's access is a credential's or a pool's name (ValidateCrafts)
// and a published pool names its owner (ValidatePublishedPools), so an access
// no name could be is refused where the file is read — before the node is built
// — and a node carrying a pool the reader cannot serve is refused where the node
// is read, before it is replaced. Both are the write path's own gates rather
// than a second copy of the rules in this package.
func TestTheNodeRefusesACraftAccessItCannotServe(t *testing.T) {
	// The config's half: a craft's access is held to the name rule wherever the
	// layer that writes it is, so the publish refuses the file and writes no
	// node at all.
	f := newProjectFixture(t, "crafts:\n  coder: { access: \"Not A Name\" }\n")
	out, _, err := execute(t, "project", "policy", "publish")
	if err == nil || !strings.Contains(err.Error(), "must match") {
		t.Fatalf("a config whose craft access is no name was published: %v\n%s", err, out)
	}
	if f.db.Value(projectpolicy.PathShared()) != nil {
		t.Error("the refused publish wrote the node anyway")
	}
	// The node's half: the published node is read before it is replaced, so a
	// pool that names no owner is refused there rather than read as a pool
	// nobody answers for.
	g := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	node := g.db.Value(projectpolicy.PathShared()).(map[string]any)
	node["craft_credentials"] = []any{map[string]any{"name": "acme-main", "type": "openrouter"}}
	node["craft_pools"] = []any{map[string]any{"name": "acme-loose", "members": []any{"acme-main"}}}
	g.db.Set(projectpolicy.PathShared(), node)
	held := nodeJSON(t, g, projectpolicy.PathShared())
	if _, _, err := execute(t, "project", "policy", "publish"); err == nil || !strings.Contains(err.Error(), "owner is required") {
		t.Fatalf("a node whose pool names no owner was replaced: %v", err)
	}
	if got := nodeJSON(t, g, projectpolicy.PathShared()); got != held {
		t.Errorf("the refused publish changed the node:\n got %s\nwant %s", got, held)
	}
}

// TestPublishRefusesANameThatMeansTwoThings: a credential and a pool share one
// namespace in a published block (config.ValidatePools), because a craft's
// access names either of them and does not say which — so one name may mean
// only one of the two. Neither document breaks it alone: since MC18 the two
// halves of the node a publish writes come from two sources (the blocks the
// file states, the node's own for every name it does not), and the clash exists
// only in the one document those sources make together.
//
// The two directions are answered differently, and deliberately. A credential
// of the file under a name the node publishes a pool of is refused by the build
// itself, naming the two and the fix: nothing else would catch it, and a node
// written anyway is one no reader decodes — the NEXT door would fail instead
// (checkPolicyBytes' sentence about a document it cannot read back, which names
// neither the name nor the two blocks it came from). The other way round — a
// pool of the file under a name the node defines a credential of — is the
// pool's own not-published path, which every unpublished pool takes: the
// credential is the one a run resolves, so the pool is named in one line and
// left out, and the publish succeeds (D2608's shape).
func TestPublishRefusesANameThatMeansTwoThings(t *testing.T) {
	// The node both halves read: a credential of the name one case writes a pool
	// of, and a pool of the name the other writes a credential of.
	seed := func(t *testing.T) (*projectFixture, string) {
		t.Helper()
		f := newProjectFixture(t, "")
		if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
			t.Fatal(err)
		}
		node := f.db.Value(projectpolicy.PathShared()).(map[string]any)
		node["craft_credentials"] = []any{map[string]any{"name": "acme-main", "type": "openrouter"}}
		node["craft_pools"] = []any{map[string]any{
			"name": "other-pool", "strategy": "failover", "members": []any{"acme-main"}, "owner": "owner@example.com"}}
		f.db.Set(projectpolicy.PathShared(), node)
		return f, nodeJSON(t, f, projectpolicy.PathShared())
	}

	t.Run("a credential of the file against a pool of the node", func(t *testing.T) {
		f, held := seed(t)
		rewriteProjectConfig(t, f, "credentials:\n  - { name: other-pool, type: openrouter }\n")
		out, _, err := execute(t, "project", "policy", "publish")
		if err == nil ||
			!strings.Contains(err.Error(), "defines the credential other-pool and the published node holds a pool of that name") ||
			!strings.Contains(err.Error(), "Rename one of the two") {
			t.Fatalf("a name that means a credential and a pool was published: %v\n%s", err, out)
		}
		if got := nodeJSON(t, f, projectpolicy.PathShared()); got != held {
			t.Errorf("the refused publish changed the node:\n got %s\nwant %s", got, held)
		}
	})

	t.Run("a pool of the file against a credential of the node", func(t *testing.T) {
		f, _ := seed(t)
		rewriteProjectConfig(t, f, "pools:\n  - { name: acme-main, strategy: failover, members: [vertex], owner: owner@example.com }\n")
		out, _, err := execute(t, "project", "policy", "publish")
		if err != nil {
			t.Fatalf("the pool the node's credential names was a failed publish: %v\n%s", err, out)
		}
		if !strings.Contains(out, "craft_pools acme-main not published: a credential of this name is defined in the same block") {
			t.Errorf("the diff does not name the pool it left out:\n%s", out)
		}
		p := publishedPolicy(t, f)
		if want := []config.Credential{{Name: "acme-main", Type: config.CredentialTypeOpenRouter}}; !slices.Equal(p.CraftCredentials, want) {
			t.Errorf("craft_credentials = %+v, want the node's own %+v", p.CraftCredentials, want)
		}
		if len(p.CraftPools) != 1 || p.CraftPools[0].Name != "other-pool" {
			t.Errorf("craft_pools = %+v, want the node's own pool alone", p.CraftPools)
		}
	})
}

// TestPublishAdmitsAPoolOfOneNamedAfterItsCredential: the one name a credential
// and a pool may share (D3176, config.PoolMayTakeItsOnlyMembersName) is shared
// by the published node too. The node the migration writes holds both blocks —
// a pool of one for every lone account, beside the credential it walks — so a
// publish that refused the pair would refuse the migrated installation, which is
// the state `fugaro update` leaves behind.
func TestPublishAdmitsAPoolOfOneNamedAfterItsCredential(t *testing.T) {
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	node := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	node["craft_credentials"] = []any{map[string]any{"name": "team-a", "type": "openrouter"}}
	node["craft_pools"] = []any{map[string]any{
		"name": "team-a", "strategy": "failover", "members": []any{"team-a"}, "owner": "owner@example.com",
		"allowed_users": []any{"owner@example.com"}}}
	f.db.Set(projectpolicy.PathShared(), node)
	rewriteProjectConfig(t, f, "credentials:\n  - { name: team-a, type: openrouter }\n")

	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("a node holding the pool of one its credential names was a failed publish: %v\n%s", err, out)
	}
	if strings.Contains(out, "craft_pools team-a not published") {
		t.Errorf("the pool of one named after its own credential was left out:\n%s", out)
	}
	p := publishedPolicy(t, f)
	if want := []config.Credential{{Name: "team-a", Type: config.CredentialTypeOpenRouter}}; !slices.Equal(p.CraftCredentials, want) {
		t.Errorf("craft_credentials = %+v, want %+v", p.CraftCredentials, want)
	}
	if len(p.CraftPools) != 1 || p.CraftPools[0].Name != "team-a" || !slices.Equal(p.CraftPools[0].Members, []string{"team-a"}) {
		t.Errorf("craft_pools = %+v, want the pool of one", p.CraftPools)
	}
}

// TestUpdateDriftNamesFollowup: `fugaro update` is the one command that brings
// an installation forward, so the node learns the owner's block from this stage
// and nowhere else — a config that states it where the node does not carry it is
// the gap the stage exists to close (R12, R13). A config silent about the key is
// no difference (the node's value is kept), and a node that already carries the
// file's block is no difference either.
func TestUpdateDriftNamesFollowup(t *testing.T) {
	lc := &localcfg.Config{
		Budget:   &localcfg.Budget{Mode: "enforce", PerRunUSD: 5},
		Followup: &config.Followup{Trusted: []string{followupLocalTrusted}},
	}
	node := &projectpolicy.Policy{Budget: projectpolicy.Budget{Mode: "enforce", PerRunUSD: 5}}
	names := func() []string {
		var got []string
		for _, d := range policyConfigDrift(lc, node, nil) {
			got = append(got, d.Member)
		}
		return got
	}
	if got := names(); !slices.Contains(got, "followup") {
		t.Errorf("policyConfigDrift = %v, want a followup row: the file states what the node does not carry", got)
	}
	node.Followup = &config.Followup{Trusted: []string{followupLocalTrusted}}
	if got := names(); slices.Contains(got, "followup") {
		t.Errorf("policyConfigDrift = %v, want no followup row: the node carries what the file states", got)
	}
	lc.Followup = nil
	if got := names(); slices.Contains(got, "followup") {
		t.Errorf("policyConfigDrift = %v, want no followup row: a config silent about the key keeps the node's", got)
	}
}

// TestUpdateDriftIgnoresAnEmptyFollowupList: an empty list is not a member of
// the node. A file stating `followup: {trusted: []}` writes the list into the
// block, the Realtime Database keeps no member for an empty one (binaries.go's
// rule), and the node reads back with `trusted` null — so a comparison of the
// two spellings reported the publish's own write as a difference, and the check
// after the write refused that update and every later one with a member the
// operator had stated correctly (init_policy_migrate.go). The two rows below
// are the fold's own guard: a trust that genuinely differs, and the public
// switch, are still differences this stage has to carry.
func TestUpdateDriftIgnoresAnEmptyFollowupList(t *testing.T) {
	// The file's own spelling, so the empty list is the one a YAML load hands
	// the stage and not one written for the test.
	var stated config.Followup
	if err := yaml.Unmarshal([]byte("trusted: []\n"), &stated); err != nil {
		t.Fatal(err)
	}
	if stated.Trusted == nil {
		t.Fatalf("`trusted: []` loaded as a nil list, which is the one spelling that never had this bug")
	}
	lc := &localcfg.Config{
		Budget:   &localcfg.Budget{Mode: "enforce", PerRunUSD: 5},
		Followup: &stated,
	}
	budget := projectpolicy.Budget{Mode: "enforce", PerRunUSD: 5}
	names := func(node *projectpolicy.Policy) []string {
		var got []string
		for _, d := range policyConfigDrift(lc, node, nil) {
			got = append(got, d.Member)
		}
		return got
	}
	// What the database hands back for the block that write left: the member is
	// there, its list is not.
	node := &projectpolicy.Policy{Budget: budget, Followup: &config.Followup{}}
	if got := names(node); slices.Contains(got, "followup") {
		t.Errorf("policyConfigDrift = %v, want no followup row: the node carries the block the file's empty list wrote", got)
	}
	node.Followup = &config.Followup{Trusted: []string{followupLocalTrusted}}
	if got := names(node); !slices.Contains(got, "followup") {
		t.Errorf("policyConfigDrift = %v, want a followup row: the node's trust is not the file's", got)
	}
	node.Followup = &config.Followup{AllowPublic: true}
	if got := names(node); !slices.Contains(got, "followup") {
		t.Errorf("policyConfigDrift = %v, want a followup row: the node's public switch is not the file's", got)
	}
}

// TestUpdateInAnAgentSessionRefusesAWidenedFollowup is R12: `fugaro update` is a
// path around D4031 unless its policy stage refuses the widening too. The gate
// is admitted here — the reading of a managed project whose gate judged the
// document and admitted it — and the refusal is still the session's own, asked
// beside the gate rather than by it, exactly as the grant case is
// (TestReconcileRefusesInAnAgentSession). The publish a session queues in the
// local file is the owner's own next `fugaro update`, never the session's.
//
// It is a loosening and not a grant, so the door that waives the typed name for
// a grant does not waive this: the widening must not be the one the owner never
// answers for.
func TestUpdateInAnAgentSessionRefusesAWidenedFollowup(t *testing.T) {
	f := newProjectFixture(t, "")
	reconciledNode(t, f)
	before := reconciledMembers(t, f)
	rewriteProjectConfig(t, f, "followup:\n  trusted: [\""+followupLocalTrusted+"\"]\n")
	h := newMigrationRig(t, f, &initOptions{}).managedGate()
	t.Setenv("CLAUDECODE", "1")
	m, _, err := h.s.plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	err = policyMigrationConfirm(context.Background(), h.cmd, m, false, h.out, true, true, false, h.s.e.r.conditions(), inflightQuiet)
	var refused *initflow.AgentError
	if !errors.As(err, &refused) {
		t.Fatalf("a coding agent's session was not refused the followup it queued (err=%v):\n%s", err, h.out)
	}
	if refused.Marker != "CLAUDECODE" {
		t.Errorf("the refusal names the marker %q, want CLAUDECODE", refused.Marker)
	}
	if got := reconciledMembers(t, f); got != before {
		t.Errorf("the refused session moved the node:\n got %s\nwant %s", got, before)
	}
}

// TestReseedPolicyKeysFollowup: a machine whose file is behind adopts the
// node's follow-up trust, both members of it — the list item by item and the
// public switch as the scalar it is (R13's remedy, D854). The config it learns
// from is the node's too, so a stage re-planned later in the same run reads the
// trust the node carries rather than the file's older list it was just told to
// abandon.
func TestReseedPolicyKeysFollowup(t *testing.T) {
	old := []byte("followup:\n  trusted:\n    - \"100000002\"\n  allow_public: false\n")
	lc := &localcfg.Config{Followup: &config.Followup{Trusted: []string{"100000002"}}}
	p := &projectpolicy.Policy{Followup: &config.Followup{Trusted: []string{followupLocalTrusted}, AllowPublic: true}}
	out, written, hand := reseedPolicyKeys(old, lc, p, []string{"followup"}, reseedOwnEdit{})
	if len(hand) != 0 {
		t.Fatalf("the re-seed could not write followup: %v", hand)
	}
	if !slices.Equal(written, []string{"followup"}) {
		t.Errorf("written = %v, want the one followup row", written)
	}
	var doc struct {
		Followup config.Followup `yaml:"followup"`
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("the re-seeded file does not parse: %v\n%s", err, out)
	}
	if !slices.Equal(doc.Followup.Trusted, []string{followupLocalTrusted}) || !doc.Followup.AllowPublic {
		t.Errorf("the file's followup = %+v, want the node's list and switch", doc.Followup)
	}
	if !slices.Equal(lc.Followup.Trusted, []string{followupLocalTrusted}) || !lc.Followup.AllowPublic {
		t.Errorf("the config learned %+v, want the node's block", lc.Followup)
	}
}

// TestReseedPolicyKeysModelPrices: a machine whose file is behind adopts the
// node's model_prices whole — every rate the node states is written, the
// spellings of the rates it dropped are taken out, and a model the node does
// not price leaves the file, so the generation the caller records after this is
// the truth about the file (#6950, D854). The member had no case before, so a
// price edit on such a machine ended in "cannot be re-seeded ... by one edit"
// and wrote nothing.
func TestReseedPolicyKeysModelPrices(t *testing.T) {
	old := []byte(`version: 1
name: aurora
gcp_project: aurora-gcp
region: us-central1
runs_bucket: my-runs
model_prices:
  claude-sonnet-5-5:
    input_per_m: 1
    output_per_m: 2
    cache_read_mult: 0.5
  vendor/gone:
    input_per_m: 9
    output_per_m: 9
`)
	f := reseedF64
	lc := &localcfg.Config{ModelPrices: map[string]localcfg.ModelPrice{
		"claude-sonnet-5-5": {InputPerM: f(1), OutputPerM: f(2), CacheReadMult: f(0.5)},
		"vendor/gone":       {InputPerM: f(9), OutputPerM: f(9)},
	}}
	p := &projectpolicy.Policy{Prices: projectpolicy.Prices{
		"claude-sonnet-5-5": {
			InputPerM: f(3), OutputPerM: f(15),
			LongContext: &projectpolicy.PriceTier{AboveInputTokens: 200000, InputPerM: f(6), OutputPerM: f(22)},
		},
		"vendor/new": {InputPerM: f(4), OutputPerM: f(8)},
	}}
	out, written, hand := reseedPolicyKeys(old, lc, p, []string{"model_prices"}, reseedOwnEdit{})
	if len(hand) != 0 {
		t.Fatalf("the re-seed could not write model_prices: %v", hand)
	}
	if !slices.Equal(written, []string{"model_prices"}) {
		t.Errorf("written = %v, want the one model_prices row", written)
	}
	if _, err := localcfg.Parse(out); err != nil {
		t.Fatalf("the re-seeded file does not parse: %v\n%s", err, out)
	}
	var doc struct {
		ModelPrices map[string]struct {
			InputPerM   *float64 `yaml:"input_per_m"`
			OutputPerM  *float64 `yaml:"output_per_m"`
			CacheRead   *float64 `yaml:"cache_read"`
			CacheReadMu *float64 `yaml:"cache_read_mult"`
			LongContext *struct {
				AboveInputTokens int64    `yaml:"above_input_tokens"`
				InputPerM        *float64 `yaml:"input_per_m"`
				OutputPerM       *float64 `yaml:"output_per_m"`
			} `yaml:"long_context"`
		} `yaml:"model_prices"`
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("the re-seeded file does not read: %v", err)
	}
	if len(doc.ModelPrices) != 2 {
		t.Fatalf("the file prices %d models, want the node's 2:\n%s", len(doc.ModelPrices), out)
	}
	if _, gone := doc.ModelPrices["vendor/gone"]; gone {
		t.Errorf("a model the node does not price stayed in the file:\n%s", out)
	}
	if e, ok := doc.ModelPrices["vendor/new"]; !ok || e.InputPerM == nil || *e.InputPerM != 4 || e.OutputPerM == nil || *e.OutputPerM != 8 {
		t.Errorf("vendor/new = %+v, want the node's 4/8", e)
	}
	e, ok := doc.ModelPrices["claude-sonnet-5-5"]
	if !ok || e.InputPerM == nil || *e.InputPerM != 3 || e.OutputPerM == nil || *e.OutputPerM != 15 {
		t.Fatalf("claude-sonnet-5-5 = %+v, want the node's 3/15", e)
	}
	if e.CacheRead != nil || e.CacheReadMu != nil {
		t.Errorf("a rate the node dropped survived as %v/%v", e.CacheRead, e.CacheReadMu)
	}
	if e.LongContext == nil || e.LongContext.AboveInputTokens != 200000 || e.LongContext.InputPerM == nil || *e.LongContext.InputPerM != 6 || e.LongContext.OutputPerM == nil || *e.LongContext.OutputPerM != 22 {
		t.Errorf("the long-context tier = %+v, want the node's 200000/6/22", e.LongContext)
	}
	if lc.ModelPrices["claude-sonnet-5-5"].InputPerM == nil || *lc.ModelPrices["claude-sonnet-5-5"].InputPerM != 3 {
		t.Errorf("the config learned %+v, want the node's prices", lc.ModelPrices)
	}
	if _, gone := lc.ModelPrices["vendor/gone"]; gone {
		t.Errorf("the config kept a model the node does not price: %v", lc.ModelPrices)
	}
	if _, ok := lc.ModelPrices["vendor/new"]; !ok {
		t.Errorf("the config did not learn the node's new model: %v", lc.ModelPrices)
	}
}

// reseedF64 is a float64 for the pointer fields a price states.
func reseedF64(v float64) *float64 { return &v }

// TestReseedPolicyKeysKeepsTheWritesOwnPriceEdit: a re-seed reached from a price
// write keeps the entry that write made and leaves out the one it removed,
// while the node's own value stands for every other entry. The write's change is
// the reason the command ran, and the re-seed would otherwise write the node's
// block over it and lose the edit the command had just saved (#6950).
func TestReseedPolicyKeysKeepsTheWritesOwnPriceEdit(t *testing.T) {
	// The document the re-seed reads is the one the write left: the entry it
	// added is there and the one it removed is not.
	old := []byte(`version: 1
name: aurora
gcp_project: aurora-gcp
region: us-central1
runs_bucket: my-runs
model_prices:
  claude-sonnet-5-5:
    input_per_m: 1
    output_per_m: 2
  vendor/new:
    input_per_m: 4
    output_per_m: 8
`)
	f := reseedF64
	lc := &localcfg.Config{ModelPrices: map[string]localcfg.ModelPrice{
		"claude-sonnet-5-5": {InputPerM: f(1), OutputPerM: f(2)},
		"vendor/new":        {InputPerM: f(4), OutputPerM: f(8)},
	}}
	p := &projectpolicy.Policy{Prices: projectpolicy.Prices{
		"claude-sonnet-5-5": {InputPerM: f(3), OutputPerM: f(15)},
		"vendor/old":        {InputPerM: f(9), OutputPerM: f(9)},
	}}
	own := reseedOwnEdit{
		prices:     map[string]localcfg.ModelPrice{"vendor/new": {InputPerM: f(4), OutputPerM: f(8)}},
		dropPrices: map[string]bool{"vendor/old": true},
	}

	out, written, hand := reseedPolicyKeys(old, lc, p, []string{"model_prices"}, own)
	if len(hand) != 0 {
		t.Fatalf("the re-seed could not write model_prices: %v", hand)
	}
	if !slices.Equal(written, []string{"model_prices"}) {
		t.Errorf("written = %v, want the one model_prices row", written)
	}
	var doc struct {
		ModelPrices map[string]struct {
			InputPerM  *float64 `yaml:"input_per_m"`
			OutputPerM *float64 `yaml:"output_per_m"`
		} `yaml:"model_prices"`
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("the re-seeded file does not read: %v\n%s", err, out)
	}
	if e, ok := doc.ModelPrices["vendor/new"]; !ok || e.InputPerM == nil || *e.InputPerM != 4 || e.OutputPerM == nil || *e.OutputPerM != 8 {
		t.Errorf("the entry the write made is %+v, want its own 4/8:\n%s", e, out)
	}
	if _, gone := doc.ModelPrices["vendor/old"]; gone {
		t.Errorf("the node priced a model the write removed, and the file took it back:\n%s", out)
	}
	if e, ok := doc.ModelPrices["claude-sonnet-5-5"]; !ok || e.InputPerM == nil || *e.InputPerM != 3 {
		t.Errorf("claude-sonnet-5-5 = %+v, want the node's own 3", e)
	}
	if len(doc.ModelPrices) != 2 {
		t.Errorf("the file prices %d models, want the write's own and the node's one:\n%s", len(doc.ModelPrices), out)
	}
	if e := lc.ModelPrices["vendor/new"]; e.InputPerM == nil || *e.InputPerM != 4 {
		t.Errorf("the config learned %+v, want the entry the write made", lc.ModelPrices)
	}
	if _, gone := lc.ModelPrices["vendor/old"]; gone {
		t.Errorf("the config took back a price the write removed: %v", lc.ModelPrices)
	}
	if e := lc.ModelPrices["claude-sonnet-5-5"]; e.InputPerM == nil || *e.InputPerM != 3 {
		t.Errorf("the config's claude-sonnet-5-5 is %+v, want the node's 3", e)
	}
}

// TestReseedPolicyKeysKeepsTheWritesOwnRouteEdit: the same for the routing
// table — the entry a routing write made stays, the one it removed stays out,
// and the node's own entries are the rest of the table.
func TestReseedPolicyKeysKeepsTheWritesOwnRouteEdit(t *testing.T) {
	old := []byte(`version: 1
name: aurora
gcp_project: aurora-gcp
base_branch: main
model_routing:
  - match: claude-*
    chain:
      - {kind: anthropic}
  - match: "` + routingSetPending + `"
    chain:
      - {kind: provider, provider: openrouter-main}
`)
	lc := &localcfg.Config{ModelRouting: routing.Table{
		{Match: "claude-*", Chain: []routing.Source{{Kind: routing.KindAnthropic}}},
		{Match: "vendor/new", Chain: []routing.Source{{Kind: routing.KindProvider, Provider: "openrouter-main"}}},
	}}
	p := &projectpolicy.Policy{ModelRouting: &projectpolicy.ModelRouting{Entries: routing.Table{
		{Match: "claude-*", Chain: []routing.Source{{Kind: routing.KindAnthropic}}},
		{Match: routingSetPending, Chain: []routing.Source{{Kind: routing.KindProvider, Provider: "openrouter-main"}}},
	}}}
	own := reseedOwnEdit{
		routes:     routing.Table{{Match: "vendor/new", Chain: []routing.Source{{Kind: routing.KindProvider, Provider: "openrouter-main"}}}},
		dropRoutes: map[string]bool{routingSetPending: true},
	}

	out, written, hand := reseedPolicyKeys(old, lc, p, []string{"model_routing"}, own)
	if len(hand) != 0 {
		t.Fatalf("the re-seed could not write model_routing: %v", hand)
	}
	if !slices.Equal(written, []string{"model_routing"}) {
		t.Errorf("written = %v, want the one model_routing row", written)
	}
	var doc struct {
		ModelRouting routing.Table `yaml:"model_routing"`
	}
	if err := yaml.Unmarshal(out, &doc); err != nil {
		t.Fatalf("the re-seeded file does not read: %v\n%s", err, out)
	}
	if len(doc.ModelRouting) != 2 {
		t.Fatalf("the table holds %d entries, want the node's own and the write's:\n%s", len(doc.ModelRouting), out)
	}
	if _, ok := routeEntry(doc.ModelRouting, "vendor/new"); !ok {
		t.Errorf("the entry the write made left the file:\n%s", out)
	}
	if _, ok := routeEntry(doc.ModelRouting, routingSetPending); ok {
		t.Errorf("a route the write removed came back:\n%s", out)
	}
	if _, ok := routeEntry(doc.ModelRouting, "claude-*"); !ok {
		t.Errorf("the node's own entry left the file:\n%s", out)
	}
	if len(lc.ModelRouting) != 2 {
		t.Errorf("the config learned %+v, want the two entries the file now holds", lc.ModelRouting)
	}
}

// TestReseedPolicyKeysRefusesAPriceOrRouteTheNodeStatesNothing: a node that
// prices nothing, or routes nothing, is a member it leaves out whole — the
// file's block would have to be dropped, which one splice cannot state — so the
// member is refused by name instead of claimed as written, and the file is left
// as it was. Without the two guards the member would be reported written with
// nothing in the file, and the caller would record the node's generation over a
// file that still holds its own block: the next publish would then carry it
// back over the node the re-seed was for.
func TestReseedPolicyKeysRefusesAPriceOrRouteTheNodeStatesNothing(t *testing.T) {
	const priced = "model_prices:\n  vendor/old:\n    input_per_m: 9\n    output_per_m: 9\n"
	const routed = "model_routing:\n  - match: \"" + routingSetPending + "\"\n    chain:\n      - {kind: provider, provider: openrouter-main}\n"
	for name, tc := range map[string]struct {
		doc  string
		node *projectpolicy.Policy
	}{
		"model_prices, no prices at all":    {priced, &projectpolicy.Policy{}},
		"model_prices, an empty map":        {priced, &projectpolicy.Policy{Prices: projectpolicy.Prices{}}},
		"model_routing, no table at all":    {routed, &projectpolicy.Policy{}},
		"model_routing, an empty entry set": {routed, &projectpolicy.Policy{ModelRouting: &projectpolicy.ModelRouting{}}},
	} {
		t.Run(name, func(t *testing.T) {
			member := strings.SplitN(name, ",", 2)[0]
			out, written, hand := reseedPolicyKeys([]byte(tc.doc), &localcfg.Config{}, tc.node, []string{member}, reseedOwnEdit{})
			if !slices.Equal(hand, []string{member}) || len(written) != 0 {
				t.Errorf("hand=%v written=%v, want the member refused by name and nothing written", hand, written)
			}
			if string(out) != tc.doc {
				t.Errorf("a refused member wrote the file anyway:\n%s", out)
			}
		})
	}
}

// TestPolicyPublishRefusalNamesTheDroppedPool: a routing refusal caused by a
// pool the publish left out names that pool and its fix, so the operator is
// not left with a "no pool" sentence about a pool the file holds.
func TestPolicyPublishRefusalNamesTheDroppedPool(t *testing.T) {
	newProjectFixture(t, rktShape+"      - {kind: pool, pool: rkt}\n")
	out, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatalf("the publish of a dropped pool's routing table was not refused:\n%s", out)
	}
	if !strings.Contains(err.Error(), `the pool "rkt"`) || !strings.Contains(err.Error(), "craft_pools rkt not published: run "+selfCommand()+" update, or give it principal: {kind: project}") {
		t.Errorf("the refusal does not name the dropped pool and its fix: %v", err)
	}
}

// looseningTail drives policyMigrationConfirm on the raised-ceiling fixture,
// not admitted, under the flags the run was given; it returns the output and
// the ceiling the node carries afterwards.
func looseningTail(t *testing.T, managed, terminal bool, o initOptions, typedFlags []string, stdin string) (string, error, any) {
	t.Helper()
	f := looserPublishFixture(t)
	// A node one release behind, so a cut leaves the migration to write.
	f.db.Set(projectpolicy.PathShared(), v3Node(map[string]any{"budget": map[string]any{"mode": "enforce", "per_run_usd": 5}}))
	h := newMigrationRig(t, f, &o)
	for _, name := range typedFlags {
		if h.cmd.Flags().Lookup(name) == nil {
			h.cmd.Flags().Bool(name, false, "")
		}
		if err := h.cmd.Flags().Set(name, "true"); err != nil {
			t.Fatal(err)
		}
	}
	if terminal {
		fakeTerminal(t)
	} else {
		noTerminal(t)
	}
	t.Setenv("CLAUDECODE", "")
	h.cmd.SetIn(strings.NewReader(stdin))
	m, _, err := h.s.plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	err = policyMigrationConfirm(context.Background(), h.cmd, m, false, h.out, false, managed, false, h.s.e.r.conditions(), inflightAsk)
	return h.out.String(), err, nodeCeiling(t, f)
}

func TestPolicyLooseningAskAsksOnAManagedProject(t *testing.T) {
	out, err, got := looseningTail(t, true, true, initOptions{ask: true}, []string{"ask"}, "n\n")
	if err == nil || got != float64(5) || !strings.Contains(out, "[y/N]") {
		t.Fatalf("--ask on a managed project must ask and keep the node on a no: err=%v ceiling=%v\n%s", err, got, out)
	}
	out, err, got = looseningTail(t, true, true, initOptions{ask: true}, []string{"ask"}, "y\n")
	if err != nil || got != float64(7) {
		t.Fatalf("a yes must publish: err=%v ceiling=%v\n%s", err, got, out)
	}
	out, err, got = looseningTail(t, false, true, initOptions{ask: true}, []string{"ask"}, "")
	if err != nil || got != float64(7) || strings.Contains(out, "[y/N]") {
		t.Fatalf("--ask on an unmanaged project behaves as before: err=%v ceiling=%v\n%s", err, got, out)
	}
}

func TestPolicyLooseningTypedJSONCuts(t *testing.T) {
	out, err, got := looseningTail(t, true, true, initOptions{asJSON: true}, []string{"json"}, "")
	if err != nil || got != float64(5) {
		t.Fatalf("a typed --json at a terminal must cut the loosening: err=%v ceiling=%v\n%s", err, got, out)
	}
	if !strings.Contains(out, "warning: the policy node is") {
		t.Errorf("no warning names the cut:\n%s", out)
	}
	// --ask beside a typed --json is still no person: it cuts, never asks.
	out, err, got = looseningTail(t, true, true, initOptions{ask: true, asJSON: true}, []string{"ask", "json"}, "y\n")
	if err != nil || got != float64(5) || strings.Contains(out, "[y/N]") {
		t.Fatalf("--ask with a typed --json must cut without asking: err=%v ceiling=%v\n%s", err, got, out)
	}
}

func TestPolicyLooseningFromSettingsSetStillPublishes(t *testing.T) {
	out, err, got := looseningTail(t, true, true, initOptions{asJSON: true}, nil, "")
	if err != nil || got != float64(7) {
		t.Fatalf("an internal --json run at a terminal must publish: err=%v ceiling=%v\n%s", err, got, out)
	}
}

func TestPolicyLooseningWithNoTerminalAndNoYesIsNotPublished(t *testing.T) {
	out, err, got := looseningTail(t, true, false, initOptions{}, nil, "")
	if err != nil || got != float64(5) {
		t.Fatalf("no terminal must not publish a loosening: err=%v ceiling=%v\n%s", err, got, out)
	}
}

func TestPolicyLooseningPrintsTheLoosensLine(t *testing.T) {
	out, err, got := looseningTail(t, false, true, initOptions{}, nil, "")
	if err != nil || got != float64(7) || !strings.Contains(out, "loosens") {
		t.Fatalf("a person at a terminal publishes after the loosens line: err=%v ceiling=%v\n%s", err, got, out)
	}
}

func TestPolicyLooseningInAMarkedSessionIsRefused(t *testing.T) {
	f := looserPublishFixture(t)
	fakeTerminal(t)
	h := newMigrationRig(t, f, &initOptions{})
	t.Setenv("CLAUDECODE", "1")
	if _, err := h.apply(t, false); err == nil {
		t.Fatalf("a marked session published a loosening:\n%s", h.out)
	}
	if got := nodeCeiling(t, f); got != float64(5) {
		t.Errorf("the node's ceiling is %v, want the published 5", got)
	}
}

func TestCutForRefusalWarningIsShort(t *testing.T) {
	old := selfCommand
	selfCommand = func() string { return "/Users/someone/go/bin/fugaro" }
	t.Cleanup(func() { selfCommand = old })
	// The gate's own refusals, so a rewording that drops what cutForRefusal
	// reads ("needs admin") fails here.
	for cause, refusal := range map[string]error{
		"you are not a project admin":  settingsAccessRefused(accesslib.ActionManageProject, "", "fugaro update", "operator at project"),
		"the caller could not be read": settingsAccessUnreadable(errors.New("boom")),
	} {
		for _, node := range []any{nil, v3Node(map[string]any{"budget": map[string]any{"mode": "enforce", "per_run_usd": 5}})} {
			f := looserPublishFixture(t)
			if node != nil {
				f.db.Set(projectpolicy.PathShared(), node)
			}
			h := newMigrationRig(t, f, &initOptions{})
			m, _, err := h.s.plan(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			m.cutForRefusal(h.out, refusal)
			for _, line := range strings.Split(h.out.String(), "\n") {
				if strings.HasPrefix(line, "warning: ") && len(line) > 140 {
					t.Errorf("the warning is %d characters: %s", len(line), line)
				}
			}
			if !strings.Contains(h.out.String(), "warning: ") || !strings.Contains(h.out.String(), cause) {
				t.Errorf("the warning does not name %q:\n%s", cause, h.out)
			}
		}
	}
}

// A re-seeded project base_branch reaches an entry that only held the old one
// by the fill: a bare assignment would leave it on the old branch, and the next
// write of the file would pin that branch into the entry.
func TestReseedMovesAFilledEntryToTheNodesBaseBranch(t *testing.T) {
	lc, err := localcfg.Parse([]byte("version: 1\nname: aurora\ngcp_project: my-project\nregion: us-central1\nruns_bucket: my-runs\nregistry: us-central1-docker.pkg.dev/my-project/fugaro\nbase_branch: develop\nrepos:\n  acme/web: { provider: github, base_branch: develop, workflows: [web] }\n  acme/api: { provider: github, base_branch: release, workflows: [web] }\n"))
	if err != nil {
		t.Fatal(err)
	}
	lc.FillRepoDefaults("")
	old, _ := lc.Marshal()
	reseedPolicyKeys(old, lc, &projectpolicy.Policy{BaseBranch: "trunk"}, []string{"base_branch"}, reseedOwnEdit{})
	if got := lc.Repos["acme/web"].BaseBranch; got != "trunk" {
		t.Errorf("filled entry base_branch = %q, want trunk", got)
	}
	if got := lc.Repos["acme/api"].BaseBranch; got != "release" {
		t.Errorf("an entry's own base_branch moved to %q", got)
	}
}

func driftOfMode(local, node string) []policyDrift {
	lc := &localcfg.Config{Budget: &localcfg.Budget{Mode: local}}
	p := &projectpolicy.Policy{Version: projectpolicy.Version, Budget: projectpolicy.Budget{Mode: node}}
	var out []policyDrift
	for _, d := range policyConfigDrift(lc, p, nil) {
		if d.Member == "budget.mode" {
			out = append(out, d)
		}
	}
	return out
}

func TestPolicyDriftEmptyModeIsObserve(t *testing.T) {
	if d := driftOfMode("", "observe"); len(d) != 0 {
		t.Fatalf("empty local mode against observe drifts: %v", d)
	}
}

func TestPolicyDriftStillSeesEnforce(t *testing.T) {
	if d := driftOfMode("enforce", "observe"); len(d) != 1 {
		t.Fatalf("enforce against observe: %v", d)
	}
}

func TestPolicyDriftNoBudgetBlock(t *testing.T) {
	if d := driftOfMode("", ""); len(d) != 1 {
		t.Fatalf("a node with no mode must still drift: %v", d)
	}
}

// fillValue sets v to some non-zero value.
func fillValue(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fillValue(v.Elem())
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Field(i).CanSet() {
				fillValue(v.Field(i))
			}
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fillValue(v.Index(0))
	case reflect.Map:
		k, e := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fillValue(k)
		fillValue(e)
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(k, e)
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(1)
	case reflect.Float64:
		v.SetFloat(1)
	}
}

// TestPolicyLooseningFailsClosedOnAnUnknownMember: every member of the node is
// either read by a classifier, exempt (the image members, D4850), or a
// loosening when it differs, so a new member fails closed.
func TestPolicyLooseningFailsClosedOnAnUnknownMember(t *testing.T) {
	classified := []string{"budget", "orchestrator", "image_egress", "pause", "followup", "default_claude_account",
		"claude_account_stages", "crafts", "craft_credentials", "craft_pools", "credentials", "bitbucket_project_pins",
		"image_catalog", "image_map", "repo_images", "workflow_images", "local_runs",
		"landing_policy", "orchestrator_runs_per_task"}
	fields := map[string]int{}
	typ := reflect.TypeFor[projectpolicy.Policy]()
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		fields[name] = i
	}
	for key := range projectpolicy.KnownTopLevelKeys {
		i, ok := fields[key]
		if !ok || slices.Contains(classified, key) {
			continue // model_grades is retired and has no field
		}
		set := &projectpolicy.Policy{}
		fillValue(reflect.ValueOf(set).Elem().Field(i))
		for _, pair := range [][2]*projectpolicy.Policy{{{}, set}, {set, {}}} {
			// An engine that only leaves is no widening (owner, 2026-12-26).
			if key == "engines" && pair[1].Engines == nil {
				continue
			}
			got := policyLooseningBetween(pair[0], pair[1], nil)
			if !slices.ContainsFunc(got, func(c policyCeiling) bool { return c.Member == key }) {
				t.Errorf("%s differs and is no loosening: %+v", key, got)
			}
		}
	}
	// The part of a classified member its classifier does not read.
	old := &projectpolicy.Policy{Crafts: &config.Crafts{Coder: config.Craft{Model: "a"}}, CraftPools: []config.Pool{{Name: "p"}}}
	now := &projectpolicy.Policy{Crafts: &config.Crafts{Coder: config.Craft{Model: "b"}}, CraftPools: []config.Pool{{Name: "p", Rule: "ordered"}}}
	if got := policyCeilingNames(policyLooseningBetween(old, now, nil)); got != "craft_pools, crafts" {
		t.Errorf("unread parts = %q, want craft_pools, crafts", got)
	}
}

func TestPolicyLooseningExemptsTheImageMembers(t *testing.T) {
	now := &projectpolicy.Policy{
		ImageCatalog: &projectpolicy.ImageCatalog{},
		ImageMap:     projectpolicy.ImageMap{"a": "b"}, RepoImages: projectpolicy.RepoImages{"a": "b"},
		WorkflowImages: projectpolicy.WorkflowImages{"a": "b"},
	}
	if got := policyLooseningBetween(&projectpolicy.Policy{}, now, nil); len(got) != 0 {
		t.Errorf("an image member counted: %+v", got)
	}
}

func TestGrantOnlyIsFalseForAnUnknownMember(t *testing.T) {
	m := &policyMigration{node: &projectpolicy.Policy{}, pub: &policyPublish{pol: &projectpolicy.Policy{
		CraftCredentials: []config.Credential{{Name: "c", Type: "t"}}, VerifierAccounts: []string{"v"},
	}}}
	loosening := m.loosening()
	if m.grantOnly(loosening) || m.accountChoiceOnly(loosening) {
		t.Errorf("an unknown member was waived: %+v", loosening)
	}
}

func noTerminalCron(t *testing.T) {
	t.Helper()
	old := selfCommand
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() { selfCommand = old })
	noTerminal(t)
	t.Setenv("CLAUDECODE", "")
}

func TestPolicyLooseningModelPricesWithNoTerminalIsCut(t *testing.T) {
	noTerminalCron(t)
	f := newProjectFixture(t, "")
	rewriteProjectConfig(t, f, "model_prices: {some/model: {input_per_m: 1, output_per_m: 2}}\n")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNodeAt(5))
	out, err := newMigrationRig(t, f, &initOptions{}).apply(t, false)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "a widening needs a terminal") || len(publishedPolicy(t, f).Prices) != 0 {
		t.Errorf("the price was published with nobody present:\n%s", out)
	}
}

// TestPolicyLooseningCountsADerivedVerifierAccount: a migration-only update
// publishes no member derived from this machine's config with nobody present.
func TestPolicyLooseningCountsADerivedVerifierAccount(t *testing.T) {
	noTerminalCron(t)
	f := newProjectFixture(t, "")
	rewriteProjectConfig(t, f, "verifier_accounts: [verifier@acme.iam.gserviceaccount.com]\n")
	node := v3Node(map[string]any{"budget": map[string]any{"mode": "enforce", "per_run_usd": 5},
		"allow_repos": []string{"github/acme/app"}})
	f.db.Set(projectpolicy.PathShared(), node)
	out, err := newMigrationRig(t, f, &initOptions{}).apply(t, false)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p := publishedPolicy(t, f); len(p.VerifierAccounts) != 0 {
		t.Errorf("the derived verifier was published:\n%s", out)
	}
	if !strings.Contains(out, "a widening needs a terminal") {
		t.Errorf("no line says why:\n%s", out)
	}
}

func TestUnattendedMigrationOnlyUpdateStillPublishes(t *testing.T) {
	noTerminalCron(t)
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), derivedV3Node(map[string]any{"budget": map[string]any{"mode": "enforce", "per_run_usd": 5},
		"allow_repos": []string{"github/acme/app"}}))
	out, err := newMigrationRig(t, f, &initOptions{}).apply(t, false)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if v := nodeVersionOn(t, f.db); v != projectpolicy.Version || strings.Contains(out, "warning: ") {
		t.Errorf("version %d, want a clean migration:\n%s", v, out)
	}
}

func TestUnattendedGradeMigrationStillPublishes(t *testing.T) {
	noTerminalCron(t)
	f := newProjectFixture(t, "")
	node := staleBudgetNodeAt(5)
	node["model_grades"] = map[string]any{"strong": map[string]any{"model": "claude-sonnet-4-6"}}
	f.db.Set(projectpolicy.PathShared(), node)
	out, err := newMigrationRig(t, f, &initOptions{}).apply(t, false)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p := publishedPolicy(t, f); len(p.Engines) != 1 || strings.Contains(out, "warning: ") {
		t.Errorf("engines %v, want the grade migrated:\n%s", p.Engines, out)
	}
}

// TestNeedsDerivedMigrationWithNoTerminalIsCut: F24c, a node that needs its
// Bitbucket block from the local config is left for the owner's own update.
func TestNeedsDerivedMigrationWithNoTerminalIsCut(t *testing.T) {
	noTerminalCron(t)
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(map[string]any{"budget": map[string]any{"mode": "enforce", "per_run_usd": 5},
		"allow_repos": []string{"*"}}))
	rewriteProjectConfig(t, f, "bitbucket_api_roots: [https://api.bitbucket.org/2.0]\n")
	out, err := newMigrationRig(t, f, &initOptions{}).apply(t, false)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if v := nodeVersionOn(t, f.db); v != 3 || !strings.Contains(out, "run fugaro update at a terminal") {
		t.Errorf("version %d, want the node left and the command named:\n%s", v, out)
	}
}

// TestManagedAgentUpdateRefusedForADerivedMember pins F24d.
func TestManagedAgentUpdateRefusedForADerivedMember(t *testing.T) {
	m := &policyMigration{raw: []byte(`{"version":3,"budget":{"mode":"enforce"},"allow_repos":[]}`)}
	var err error
	if m.moved, _, err = projectpolicy.Migrate([]byte(`{"version":3,"budget":{"mode":"enforce"},"allow_repos":[],"verifier_accounts":["v@a.iam.gserviceaccount.com"]}`)); err != nil {
		t.Fatal(err)
	}
	var agent *initflow.AgentError
	if err := m.refuseGrantsInAnAgentSession(initflow.Conditions{Agent: "CLAUDECODE"}); !errors.As(err, &agent) {
		t.Errorf("err = %v, want the agent refusal", err)
	}
}

// localRunsNodeOf is a policy that carries only a local_runs block.
func localRunsNodeOf(mode projectpolicy.LocalRunsMode, repos projectpolicy.LocalRunsRepos) *projectpolicy.Policy {
	p := &projectpolicy.Policy{}
	if mode != "" || repos != nil {
		p.LocalRuns = &projectpolicy.LocalRuns{Mode: mode, Repos: repos}
	}
	return p
}

// TestRaisingLocalRunsModeIsLoosening: absent is off, so every step up takes
// the loosening fence and every step down, removal included, does not.
func TestRaisingLocalRunsModeIsLoosening(t *testing.T) {
	steps := []projectpolicy.LocalRunsMode{"", projectpolicy.LocalRunsNoSecrets, projectpolicy.LocalRunsAll}
	for i, was := range steps {
		for j, now := range steps {
			got := policyLoosening(localRunsNodeOf(was, nil), localRunsNodeOf(now, nil))
			var members []string
			for _, c := range got {
				if strings.HasPrefix(c.Member, "local_runs") {
					members = append(members, c.Member)
				}
			}
			if (j > i) != (len(members) == 1) {
				t.Errorf("%q -> %q: %v", was, now, members)
			}
		}
	}
}

// TestLocalRunsModeRepoTightensOnly: lifting a repository's tightening is a
// loosening, and a file silent about a repository keeps the node's entry.
func TestLocalRunsModeRepoTightensOnly(t *testing.T) {
	const repo = "github/acme/my.app"
	old := localRunsNodeOf(projectpolicy.LocalRunsAll, projectpolicy.LocalRunsRepos{repo: projectpolicy.LocalRunsOff})
	for _, now := range []*projectpolicy.Policy{
		localRunsNodeOf(projectpolicy.LocalRunsAll, nil),
		localRunsNodeOf(projectpolicy.LocalRunsAll, projectpolicy.LocalRunsRepos{repo: projectpolicy.LocalRunsAll}),
	} {
		if got := policyLoosening(old, now); len(got) != 1 || got[0].Member != "local_runs.repos."+repo {
			t.Errorf("lifting the entry: %v", got)
		}
	}
	lc := &localcfg.Config{LocalRuns: localcfg.LocalRuns{Repos: map[string]projectpolicy.LocalRunsMode{"github/acme/other": projectpolicy.LocalRunsOff}}}
	got := localRunsForPublish(lc, old.LocalRuns)
	if got.Mode != projectpolicy.LocalRunsAll || got.Repos[repo] != projectpolicy.LocalRunsOff || got.Repos["github/acme/other"] != projectpolicy.LocalRunsOff {
		t.Errorf("a file silent about a repository dropped its entry: %+v", got)
	}
}

// TestLocalRunsModeOperatorOnly: a coding agent's session may tighten the mode
// and never raise it (from off included), and may set this machine's cap.
func TestLocalRunsModeOperatorOnly(t *testing.T) {
	_, path := settingsWriteHome(t)
	agentSession(t)
	before := readFileString(t, path)
	out, _, err := execute(t, "settings", "set", "local_runs.mode", "no-secrets")
	settingsKeptWriteIsRefused(t, err, out, "local_runs.mode", "what a laptop may hold")
	if readFileString(t, path) != before {
		t.Error("the refused write changed the config")
	}
	for _, args := range [][]string{
		{"local_runs.max_jobs", "8"},
		{"local_runs.repos.github/acme/my.app", "off"},
	} {
		if out, _, err := execute(t, "settings", "set", args[0], args[1]); err != nil {
			t.Fatalf("settings set %v: %v\n%s", args, err, out)
		}
	}
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if lc.LocalRuns.MaxJobs != 8 || lc.LocalRuns.Repos["github/acme/my.app"] != projectpolicy.LocalRunsOff {
		t.Errorf("local_runs = %+v", lc.LocalRuns)
	}
}

// TestLocalRunsModeShownPerRepository: the repository's row is what the node
// holds that repository to.
func TestLocalRunsModeShownPerRepository(t *testing.T) {
	r := &settingsRead{node: localRunsNodeOf(projectpolicy.LocalRunsAll, projectpolicy.LocalRunsRepos{"github/acme/app": projectpolicy.LocalRunsOff})}
	row, _ := settings.Lookup("local_runs.mode")
	for name, want := range map[string]string{"Acme/App": "off", "acme/other": "all"} {
		if got := r.localRunsRepoRow(setting{}, row, repoRead{name: name}); got.Value != want {
			t.Errorf("%s: %q, want %q", name, got.Value, want)
		}
	}
}

// TestLocalRunsModeAgentPublishRefused: an explicit publish is no way around
// the session's refusal, a first publish included.
func TestLocalRunsModeAgentPublishRefused(t *testing.T) {
	const repo = "github/acme/app"
	node := func(mode projectpolicy.LocalRunsMode, own projectpolicy.LocalRunsMode) *projectpolicy.Policy {
		return localRunsNodeOf(mode, projectpolicy.LocalRunsRepos{repo: own})
	}
	for name, tc := range map[string]struct{ old, new *projectpolicy.Policy }{
		"mode raised":   {localRunsNodeOf("", nil), localRunsNodeOf(projectpolicy.LocalRunsNoSecrets, nil)},
		"entry lifted":  {node(projectpolicy.LocalRunsAll, projectpolicy.LocalRunsOff), node(projectpolicy.LocalRunsAll, projectpolicy.LocalRunsAll)},
		"first publish": {nil, localRunsNodeOf(projectpolicy.LocalRunsAll, nil)},
	} {
		if err := refuseLocalRunsInAnAgentSession("CLAUDECODE", tc.old, tc.new); err == nil {
			t.Errorf("%s: not refused", name)
		}
		if err := refuseLocalRunsInAnAgentSession("", tc.old, tc.new); err != nil {
			t.Errorf("%s: the owner was refused: %v", name, err)
		}
	}
	if err := refuseLocalRunsInAnAgentSession("CLAUDECODE", nil, localRunsNodeOf(projectpolicy.LocalRunsOff, nil)); err != nil {
		t.Errorf("publishing off was refused: %v", err)
	}
	lines := policyLines(node(projectpolicy.LocalRunsAll, projectpolicy.LocalRunsOff))
	if lines["local_runs.mode"] != "all" || lines["local_runs.repos."+repo] != "off" {
		t.Errorf("the diff leaves local_runs out: %v", lines)
	}
}

// TestLocalRunsModeExplicitPublishInAgentSession: the fence is on the command.
func TestLocalRunsModeExplicitPublishInAgentSession(t *testing.T) {
	f := newProjectFixture(t, "")
	withStorageEndpoint(t, f)
	rewriteProjectConfig(t, f, "local_runs:\n  mode: all\n")
	t.Setenv("CLAUDECODE", "1")
	if _, _, err := executeStdin(t, "", "project", "policy", "publish"); err == nil || !strings.Contains(err.Error(), "what a laptop may hold") {
		t.Fatalf("an agent session's first publish of local_runs was not refused: %v", err)
	}
}

// TestLocalRunsModeRepoEntryStepsAndFence: a repository's entry owes the
// publish however its name is spelled, and a session may state "off" only.
func TestLocalRunsModeRepoEntryStepsAndFence(t *testing.T) {
	_, path := settingsWriteHome(t)
	agentSession(t)
	for _, repo := range []string{"github/acme/app", "github/acme/my.app"} {
		key := "local_runs.repos." + repo
		steps := apply.WriteSteps(apply.Change{Kind: apply.Setting, Key: key}, writersTableStore(settingsLayerLocal))
		if !slices.Equal(steps, []string{initflow.Policy}) {
			t.Errorf("%s owes %v, want the policy step", key, steps)
		}
		before := readFileString(t, path)
		out, _, err := execute(t, "settings", "set", key, "all")
		settingsKeptWriteIsRefused(t, err, out, key, "what a laptop may hold")
		if readFileString(t, path) != before {
			t.Errorf("%s: the refused write changed the config", key)
		}
		if out, _, err := execute(t, "settings", "set", key, "off", "--no-apply"); err != nil {
			t.Errorf("%s off: %v\n%s", key, err, out)
		}
	}
}

// TestLocalRunsModeAgentPublishRaisesExistingNode: the fence reads the node.
func TestLocalRunsModeAgentPublishRaisesExistingNode(t *testing.T) {
	f := newProjectFixture(t, "")
	withStorageEndpoint(t, f)
	rewriteProjectConfig(t, f, "local_runs:\n  mode: no-secrets\n")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("the owner's publish: %v\n%s", err, out)
	}
	before := nodeOf(t, f.db)
	// The publish moved local_runs to the local half, so the owner's own write
	// is what states the raise there.
	if out, _, err := execute(t, "settings", "set", "local_runs.mode", "all", "--no-apply"); err != nil {
		t.Fatalf("the owner's write: %v\n%s", err, out)
	}
	t.Setenv("CLAUDECODE", "1")
	if _, _, err := executeStdin(t, "", "project", "policy", "publish"); err == nil || !strings.Contains(err.Error(), "what a laptop may hold") {
		t.Fatalf("an agent session raised the mode: %v", err)
	}
	if nodeOf(t, f.db) != before {
		t.Error("the refused publish moved the node")
	}
}

// TestPolicyLooseningSkipsAnEnrolledRepository: reach the project's own
// accounts and token gain over a repository the published allow_repos already
// admits is enrolment's widening, not this write's; a named account's is not.
func TestPolicyLooseningSkipsAnEnrolledRepository(t *testing.T) {
	node := func(account string, reach ...string) *projectpolicy.Policy {
		return &projectpolicy.Policy{
			AllowRepos:     []string{"github/acme/*", "bitbucket/acme/*"},
			Accounts:       map[string]projectpolicy.Account{account: projectpolicy.NewAccount(reach)},
			BitbucketToken: &projectpolicy.BitbucketToken{AllowRepos: reach},
		}
	}
	for _, account := range []string{config.ProviderKeyAccount, config.AnthropicKeyAccount} {
		old := node(account, "github/acme/app")
		if got := policyLooseningBetween(old, node(account, "github/acme/app", "github/acme/new"), nil); len(got) != 0 {
			t.Errorf("%s: an admitted repository counted: %+v", account, got)
		}
		if got := policyCeilingNames(policyLooseningBetween(old, node(account, "github/acme/app", "github/other/new"), nil)); got != "accounts, bitbucket_token" {
			t.Errorf("%s: a repository nothing admits = %q", account, got)
		}
	}
	old, now := node("team", "github/acme/app"), node("team", "github/acme/app", "github/acme/new")
	if got := policyCeilingNames(policyLooseningBetween(old, now, nil)); got != "accounts" {
		t.Errorf("a named account = %q, want accounts", got)
	}
}

// TestUpdateReseedWithNoTerminalCutsTheDerivedMembers: a re-seed's migration
// publishes nothing derived from this machine's file with nobody present.
func TestUpdateReseedWithNoTerminalCutsTheDerivedMembers(t *testing.T) {
	noTerminalCron(t)
	f := newProjectFixture(t, "verifier_accounts: [verifier@acme.iam.gserviceaccount.com]\n")
	setConfig(t, f, func(s string) string { return s + "policy_generation: etag-from-an-earlier-publish\n" })
	f.db.Set(projectpolicy.PathShared(), v3Node(map[string]any{"budget": map[string]any{"mode": "enforce", "per_run_usd": 9},
		"allow_repos": []string{"github/acme/app"}}))
	blockBudgetConfig(t, f)
	out, err := newMigrationRig(t, f, &initOptions{}).apply(t, false)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if p := publishedPolicy(t, f); p.Version != projectpolicy.Version || len(p.VerifierAccounts) != 0 {
		t.Errorf("version %d, verifiers %v:\n%s", p.Version, p.VerifierAccounts, out)
	}
	if !strings.Contains(out, "a widening needs a terminal") {
		t.Errorf("no line says why:\n%s", out)
	}
}

const poolCredsYAML = "credentials:\n  - { name: a, type: claude-oauth }\n  - { name: b, type: claude-oauth }\n"

// poolNode is staleBudgetNode with the credentials a, b and gone, and pools.
func poolNode(pools ...map[string]any) map[string]any {
	n := staleBudgetNode()
	var creds, list []any
	for _, name := range []string{"a", "b", "gone"} {
		creds = append(creds, map[string]any{"name": name, "type": "claude-oauth"})
	}
	for _, p := range pools {
		list = append(list, p)
	}
	n["craft_credentials"], n["craft_pools"] = creds, list
	return n
}

func publishedPool(t *testing.T, f *projectFixture, name string) config.Pool {
	t.Helper()
	for _, p := range publishedPolicy(t, f).CraftPools {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("no published pool %s", name)
	return config.Pool{}
}

// Both doors, for an owned pool and one of the project's own (D5121).
func TestPublishKeepsThePublishedStrategy(t *testing.T) {
	const yaml = poolCredsYAML + "pools:\n  - { name: team, owner: o@example.com, members: [a] }\n" +
		"  - { name: own, members: [b], principal: { kind: project, id: aurora } }\n"
	for _, door := range []string{"publish", "update"} {
		t.Run(door, func(t *testing.T) {
			f := newProjectFixture(t, yaml)
			f.db.Set(projectpolicy.PathShared(), poolNode(
				map[string]any{"name": "team", "owner": "o@example.com", "members": []any{"a"}, "strategy": "round-robin"},
				map[string]any{"name": "own", "members": []any{"b"}, "legacy_open": true, "strategy": "round-robin"}))
			if door == "update" {
				if out, err := newMigrationRig(t, f, &initOptions{}).apply(t, true); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
			} else if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			for _, name := range []string{"team", "own"} {
				if got := publishedPool(t, f, name).Strategy; got != "round-robin" {
					t.Errorf("pool %s strategy %q, want the published round-robin", name, got)
				}
			}
		})
	}
}

const heldPoolYAML = poolCredsYAML + "pools:\n  - { name: team, owner: o@example.com }\n"

func heldPoolFixture(t *testing.T, extra string) *projectFixture {
	t.Helper()
	f := newProjectFixture(t, heldPoolYAML+extra)
	f.db.Set(projectpolicy.PathShared(), poolNode(
		map[string]any{"name": "team", "owner": "o@example.com", "members": []any{"a", "gone"}}))
	return f
}

const heldPoolLine = "craft_pools team kept as published: an older release cannot read an empty pool"

func TestPublishKeepsACredentialAHeldPoolLists(t *testing.T) {
	f := heldPoolFixture(t, "node_removals:\n  craft_credentials: [gone]\n")
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !slices.ContainsFunc(publishedPolicy(t, f).CraftCredentials, func(c config.Credential) bool { return c.Name == "gone" }) {
		t.Errorf("the credential the held pool lists left the node:\n%s", out)
	}
	if file := readFileString(t, f.path); !strings.Contains(file, "craft_credentials: [gone]") {
		t.Errorf("the removal is no longer recorded:\n%s", file)
	}
}

func TestPublishHoldsAnEmptyPoolBeforeTheUpdate(t *testing.T) {
	f := heldPoolFixture(t, "")
	out, _, err := execute(t, "project", "policy", "publish")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := publishedPool(t, f, "team").Members; !slices.Equal(got, []string{"a", "gone"}) {
		t.Errorf("members %v, want the published ones", got)
	}
	if strings.Count(out, heldPoolLine+"; run "+selfCommand()+" update") != 1 {
		t.Errorf("want one line:\n%s", out)
	}
}

// A release build has nothing older to wait for, and the update still holds:
// its images move after the policy. The line shows with nothing to publish too.
func TestUpdatesPolicyStageHoldsAnEmptyPool(t *testing.T) {
	releaseBuild(t, "0.50.0")
	f := heldPoolFixture(t, "")
	for _, run := range []string{"publishing", "settled"} {
		h := newMigrationRig(t, f, &initOptions{})
		out, err := h.apply(t, true)
		if err != nil {
			t.Fatalf("%s: %v\n%s", run, err, out)
		}
		if got := publishedPool(t, f, "team").Members; !slices.Equal(got, []string{"a", "gone"}) {
			t.Errorf("%s: members %v, want the published ones", run, got)
		}
		if strings.Count(out, heldPoolLine) != 1 || strings.Contains(out, selfCommand()+" update") {
			t.Errorf("%s: want one line that does not send the update to itself:\n%s", run, out)
		}
	}
}

func TestPublishOfAnEmptyPoolSettles(t *testing.T) {
	releaseBuild(t, "0.50.0")
	f := heldPoolFixture(t, "")
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := publishedPool(t, f, "team").Members; len(got) != 0 {
		t.Fatalf("members %v, want none", got)
	}
	before := nodeETag(t, f)
	st, err := newMigrationRig(t, f, &initOptions{}).s.Check(t.Context())
	if err != nil || st.State != initflow.Done || nodeETag(t, f) != before {
		t.Errorf("the second publish: %s %q %v", st.State, st.Detail, err)
	}
}

// A route to a pool held off the node waits with it: publishing the table would
// name a pool the node does not declare, and stop every update.
func TestUpdatesPolicyStageHoldsARouteToANeverPublishedPool(t *testing.T) {
	releaseBuild(t, "0.50.0")
	const yaml = poolCredsYAML + "pools:\n  - { name: fresh, owner: o@example.com }\n" +
		"model_routing:\n  - match: \"claude-*\"\n    chain: [{ kind: pool, pool: fresh }]\n"
	held := func(t *testing.T, p *projectpolicy.Policy) {
		t.Helper()
		if p.ModelRouting != nil || len(p.CraftPools) != 0 {
			t.Errorf("table %+v, pools %+v, want neither yet", p.ModelRouting, p.CraftPools)
		}
	}
	t.Run("a published node", func(t *testing.T) {
		f := newProjectFixture(t, yaml)
		f.db.Set(projectpolicy.PathShared(), poolNode())
		if out, err := newMigrationRig(t, f, &initOptions{}).apply(t, true); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		held(t, publishedPolicy(t, f))
	})
	// A first publish seeds the allow-list, which takes a terminal to write, so
	// the plan is what is read.
	t.Run("no node", func(t *testing.T) {
		h := newMigrationRig(t, newProjectFixture(t, yaml), &initOptions{})
		m, _, err := h.s.plan(t.Context())
		if err != nil || m == nil || m.pub == nil {
			t.Fatalf("plan: %+v %v", m, err)
		}
		held(t, m.pub.pol)
	})
}

// What a held pool leaves unbuildable waits with it: the update goes on, the
// node keeps its members, and a recorded removal is not spent.
func TestUpdatesPolicyStageWaitsWhereAHeldPoolRefusesThePublish(t *testing.T) {
	releaseBuild(t, "0.50.0")
	pool := func(name string, members ...any) map[string]any {
		return map[string]any{"name": name, "owner": "o@example.com", "members": members}
	}
	entry := func(match, name string) any {
		return map[string]any{"match": match, "chain": []any{map[string]any{"kind": "pool", "pool": name}}}
	}
	node := func(entries []any, pools ...map[string]any) map[string]any {
		n := poolNode(pools...)
		var list []any
		for _, p := range pools {
			list = append(list, p)
		}
		if entries != nil {
			n["model_routing"] = map[string]any{"entries": entries, "pools": list, "migrated_release": 2}
		}
		return n
	}
	const fresh, old = "  - { name: fresh, owner: o@example.com }\n", "  - { name: old, owner: o@example.com, members: [a] }\n"
	for _, tc := range []struct {
		name, yaml, line string
		node             map[string]any
	}{
		{"a replaced pool removed", "pools:\n" + fresh + "node_removals:\n  pools: [old]\n  craft_credentials: [gone]\n" +
			"model_routing:\n  - match: \"claude-*\"\n    chain: [{ kind: pool, pool: fresh }]\n",
			"craft_pools fresh not published", node([]any{entry("claude-*", "old")}, pool("old", "a"))},
		{"a craft model only the new table routes", "pools:\n" + fresh + old + "crafts:\n  coder: { model: claude-opus-4-8 }\n" +
			"model_routing:\n  - match: \"claude-opus-*\"\n    chain: [{ kind: pool, pool: old }]\n" +
			"  - match: \"claude-sonnet-*\"\n    chain: [{ kind: pool, pool: fresh }]\n",
			"craft_pools fresh not published", node([]any{entry("claude-sonnet-*", "old")}, pool("old", "a"))},
		{"a credential takes the held pool's name", "  - { name: team, type: claude-oauth }\npools:\n  - { name: team, owner: o@example.com }\n",
			"craft_pools team kept as published", node(nil, pool("team", "a"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProjectFixture(t, poolCredsYAML+tc.yaml)
			f.db.Set(projectpolicy.PathShared(), tc.node)
			before := publishedPolicy(t, f)
			for _, run := range []string{"first", "again"} {
				out, err := newMigrationRig(t, f, &initOptions{}).apply(t, true)
				if err != nil {
					t.Fatalf("%s: %v\n%s", run, err, out)
				}
				if !strings.Contains(out, tc.line) || !strings.Contains(out, "other policy edits wait") {
					t.Errorf("%s: no line says what waits:\n%s", run, out)
				}
			}
			p := publishedPolicy(t, f)
			if !reflect.DeepEqual(p.CraftPools, before.CraftPools) || !reflect.DeepEqual(p.ModelRouting, before.ModelRouting) ||
				!reflect.DeepEqual(p.CraftCredentials, before.CraftCredentials) {
				t.Errorf("the node's members changed: %+v", p)
			}
			if file := readFileString(t, f.path); strings.Contains(tc.yaml, "node_removals") && !strings.Contains(file, "craft_credentials: [gone]") {
				t.Errorf("a removal that was not published left the file:\n%s", file)
			}
		})
	}
}

// With no pool held, the same refusal still stops the update.
func TestUpdatesPolicyStageStillRefusesWithNoHeldPool(t *testing.T) {
	releaseBuild(t, "0.50.0")
	f := newProjectFixture(t, poolCredsYAML+"pools:\n  - { name: old, owner: o@example.com, members: [a] }\n"+
		"crafts:\n  coder: { model: claude-opus-4-8 }\nmodel_routing:\n  - match: \"claude-sonnet-*\"\n    chain: [{ kind: pool, pool: old }]\n")
	f.db.Set(projectpolicy.PathShared(), poolNode())
	if out, err := newMigrationRig(t, f, &initOptions{}).apply(t, true); err == nil {
		t.Fatalf("published a table that routes no entry for the coder:\n%s", out)
	}
}

// A publish from a config nobody asked the hold of keeps the published pool,
// and takes its routing-table entry whole.
func TestPublishOfAnUndecidedHoldKeepsThePoolWhole(t *testing.T) {
	releaseBuild(t, "0.50.0")
	node := config.Pool{Name: "team", Owner: "o@example.com", Members: []string{"a"}, Rule: config.PoolRules[0]}
	craft := config.Pool{Name: "team", Owner: "o@example.com", Members: []string{"a"}}
	old := &projectpolicy.Policy{CraftPools: []config.Pool{craft}, ModelRouting: &projectpolicy.ModelRouting{
		Entries: routing.Table{{Match: "claude-*", Chain: []routing.Source{{Kind: routing.KindPool, Pool: "team"}}}},
		Pools:   []config.Pool{node},
	}}
	lc := &localcfg.Config{Pools: []config.Pool{{Name: "team", Rule: "stated", Strategy: "round-robin"}}}
	pools, _ := publishedCraftPools(lc, old, nil)
	if !reflect.DeepEqual(pools, []config.Pool{craft}) {
		t.Errorf("craft_pools %+v, want the published one", pools)
	}
	if got := modelRoutingForPublish(lc, old, pools, nil).Pools; !reflect.DeepEqual(got, []config.Pool{node}) {
		t.Errorf("model_routing.pools %+v, want the published entry whole", got)
	}
}

// A file behind the node, with a pool held that the node has members of, is not
// recorded as current: the next publish would put it over the other admin's
// change.
func TestUpdatesPolicyStageLeavesAStaleFileStale(t *testing.T) {
	releaseBuild(t, "0.50.0")
	team := func(n map[string]any) {
		n["craft_pools"] = []any{map[string]any{"name": "team", "owner": "o@example.com", "members": []any{"a", "b"}}}
	}
	const routed = poolCredsYAML + "pools:\n  - { name: fresh, owner: o@example.com }\n  - { name: old, owner: o@example.com, members: [a] }\n" +
		"model_routing:\n  - match: \"claude-*\"\n    chain: [{ kind: pool, pool: fresh }]\n"
	table := func(match string) map[string]any {
		return map[string]any{"migrated_release": 2, "entries": []any{map[string]any{"match": match, "chain": []any{map[string]any{"kind": "pool", "pool": "old"}}}},
			"pools": []any{map[string]any{"name": "old", "owner": "o@example.com", "members": []any{"a"}}}}
	}
	for _, tc := range []struct {
		name, yaml string
		node       map[string]any
		other      func(map[string]any)
		kept       func(*projectpolicy.Policy) bool
	}{
		{"another admin's members", heldPoolYAML,
			poolNode(map[string]any{"name": "team", "owner": "o@example.com", "members": []any{"a"}}), team,
			func(p *projectpolicy.Policy) bool { return slices.Equal(p.CraftPools[0].Members, []string{"a", "b"}) }},
		{"the re-seed", heldPoolYAML,
			poolNode(map[string]any{"name": "team", "owner": "o@example.com", "members": []any{"a"}}),
			func(n map[string]any) { team(n); n["budget"] = map[string]any{"mode": "enforce", "per_run_usd": 3} },
			func(p *projectpolicy.Policy) bool { return slices.Equal(p.CraftPools[0].Members, []string{"a", "b"}) }},
		{"a table behind a held new pool", routed,
			func() map[string]any {
				n := poolNode(map[string]any{"name": "old", "owner": "o@example.com", "members": []any{"a"}})
				n["model_routing"] = table("claude-*")
				return n
			}(),
			func(n map[string]any) { n["model_routing"] = table("claude-opus-*") },
			func(p *projectpolicy.Policy) bool { return p.ModelRouting.Entries[0].Match == "claude-opus-*" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProjectFixture(t, tc.yaml)
			f.db.Set(projectpolicy.PathShared(), tc.node)
			run := func(o *initOptions) string {
				out, err := newMigrationRig(t, f, o).apply(t, true)
				t.Log(err, out)
				return out
			}
			out := run(&initOptions{})
			if tc.yaml == routed && !strings.Contains(out, "the routing table waits too") {
				t.Errorf("no line says the table waits:\n%s", out)
			}
			recorded := recordedGeneration(t, f)
			n := f.db.Value(projectpolicy.PathShared()).(map[string]any)
			tc.other(n)
			f.db.Set(projectpolicy.PathShared(), n)
			run(&initOptions{})
			run(&initOptions{afterWrite: true})
			if got := recordedGeneration(t, f); got != recorded {
				t.Errorf("recorded %q, want it left at %q", got, recorded)
			}
			if p := publishedPolicy(t, f); !tc.kept(p) {
				t.Errorf("the other admin's change is gone: %+v %+v", p.CraftPools, p.ModelRouting)
			}
		})
	}
}

// A node that routes nothing is the common one, and a re-seed reached from a
// local write reads it.
func TestOwnReseedEditOnANodeWithoutRouting(t *testing.T) {
	own := ownReseedEdit([]byte("version: 1\nname: aurora\ngcp_project: aurora-gcp\nregion: us-central1\nruns_bucket: my-runs\n"), &localcfg.Config{}, &projectpolicy.Policy{})
	if own.pending() {
		t.Errorf("own = %+v, want no edit", own)
	}
}

// A behind machine edits one rate after another machine published others: the
// entry it holds is stale, and keeping it would publish the old rates back.
func TestAPriceEditOnAStaleEntryLeavesTheNodesRates(t *testing.T) {
	f := collectionFixture(t)
	if out, errOut, err := execute(t, "models", "price", "set", "vendor/x", "--input-per-m", "1", "--output-per-m", "15"); err != nil {
		t.Fatalf("price set: %v\n%s\n%s", err, out, errOut)
	}
	n := f.db.Value(projectpolicy.PathShared()).(map[string]any)
	n["model_prices"] = map[string]any{"vendor%2Fx": map[string]any{"input_per_m": 1, "output_per_m": 2, "cache_read": 0.1}}
	f.db.Set(projectpolicy.PathShared(), n)
	want := f.member(t, "model_prices")

	out, errOut, err := execute(t, "models", "price", "set", "vendor/x", "--input-per-m", "3")
	if err == nil || !strings.Contains(out+errOut, "model_prices cannot be re-seeded") {
		t.Fatalf("err = %v, want model_prices refused\n%s\n%s", err, out, errOut)
	}
	if got := f.member(t, "model_prices"); got != want {
		t.Errorf("node model_prices = %s, want %s", got, want)
	}
}

func TestReseedRefusesARouteEditOnAStaleEntry(t *testing.T) {
	old := []byte("version: 1\nname: aurora\ngcp_project: aurora-gcp\nregion: us-central1\nruns_bucket: my-runs\nmodel_routing:\n  - match: claude-*\n    chain:\n      - {kind: anthropic}\n")
	now := &localcfg.Config{ModelRouting: routing.Table{
		{Match: "claude-*", Chain: []routing.Source{{Kind: routing.KindProvider, Provider: "mine"}}},
	}}
	p := &projectpolicy.Policy{ModelRouting: &projectpolicy.ModelRouting{Entries: routing.Table{
		{Match: "claude-*", Chain: []routing.Source{{Kind: routing.KindProvider, Provider: "theirs"}}},
	}}}
	_, written, hand := reseedPolicyKeys(old, now, p, []string{"model_routing"}, ownReseedEdit(old, now, p))
	if !slices.Equal(hand, []string{"model_routing"}) || len(written) != 0 {
		t.Errorf("written = %v, hand = %v, want model_routing to the hand", written, hand)
	}
}
