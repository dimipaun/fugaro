package cli

//fugaro:labels init

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// init_policy_migrate_test.go is the policy node's migration in place
// (init_policy_migrate.go): the policy stage `fugaro update` runs, driven here
// directly — the door's own tests are update_test.go's, and what this file is
// about is what the door does to the node.
//
// Every test is hermetic: the gcpfake RTDB of the fixture, the fixture's own
// local config, and no cloud.

// migrationRig is the stage, its engine and the command a run's options were
// taken from.
type migrationRig struct {
	f   *projectFixture
	s   *policyMigrateStage
	cmd *cobra.Command
	out *syncBuf
}

func newMigrationRig(t *testing.T, f *projectFixture, o *initOptions) *migrationRig {
	t.Helper()
	if o.door == "" {
		o.door = updateDoor.name
	}
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	out := &syncBuf{}
	cmd := NewRootCmd()
	cmd.SetOut(out)
	cmd.SetErr(&syncBuf{})
	cmd.SetIn(strings.NewReader(""))
	// The run's own streams are the door's (newInitRun): the stage writes the
	// diff through initRun.w, so a test that gives this run a reporter sees what
	// a person would.
	run := newInitRun(cmd, o)
	run.setProject(lc)
	return &migrationRig{f: f, s: newPolicyMigrateStage(&initEngine{r: run, lc: lc, path: f.path}), cmd: cmd, out: out}
}

func (h *migrationRig) check() error {
	_, err := h.s.Check(context.Background())
	return err
}

func (h *migrationRig) apply(t *testing.T, yes bool) (string, error) {
	t.Helper()
	_, err := h.s.Apply(context.Background(), initflow.Env{Yes: yes, Interactive: !yes})
	return h.out.String(), err
}

// managedGate makes the rig's run one whose project reads as managed: the
// answer initGate.underway gives, which is the reading the rest of init makes
// for "is this project managed" and the one the in-flight guard takes (the
// update door passes it; a caller under no gate passes false).
func (h *migrationRig) managedGate() *migrationRig {
	h.s.e.r.gate = &initGate{managed: true}
	return h
}

// inFlight puts one run of the project in the registry runsInFlight counts.
func (h *migrationRig) inFlight() *migrationRig {
	h.f.db.Set("agents", map[string]any{"proj-1234": map[string]any{"run-1": map[string]any{"repo": "github/acme/app", "updatedAt": time.Now().UnixMilli()}}})
	return h
}

// nodeVersionOn is the version the node at the shared path carries, read as the
// fake database stores it: the assertion every refusal in this file makes is
// that the node did not move.
func nodeVersionOn(t *testing.T, db *gcpfake.RTDB) int {
	t.Helper()
	v := db.Value(projectpolicy.PathShared())
	n, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("the node at %s is %T, not an object: %v", projectpolicy.PathShared(), v, v)
	}
	switch ver := n["version"].(type) {
	case float64:
		return int(ver)
	case int:
		return ver
	case json.Number:
		i, err := ver.Int64()
		if err != nil {
			t.Fatalf("the node's version is not an integer: %v", err)
		}
		return int(i)
	default:
		t.Fatalf("the node's version is %T (%v)", n["version"], n["version"])
		return 0
	}
}

// v3Node is a node a release before the version-4 bump wrote: the model, with
// an allow-list the owner has edited (P4's un-enrolment is a removal) and a
// block no release of this CLI writes.
func v3Node(extra map[string]any) map[string]any {
	n := map[string]any{
		"version":     3,
		"budget":      map[string]any{"mode": "enforce", "per_run_usd": 5},
		"allow_repos": []string{"github/acme/app", "github/acme/hand-added"},
	}
	for k, v := range extra {
		n[k] = v
	}
	return n
}

// refusedOlderVersion is a policy version this binary's strict reader refuses
// (ReadsVersion) while the migration chain still carries it (Migratable): the
// node an installation holds between the binary upgrade and `fugaro update`,
// which is the state every fixture about a carried node has to name.
//
// It is computed from the chain's own tables rather than counted back from
// Version, because the count moved under the fixtures twice: each shape-free
// step (migrate.go) is a version this reader answers with its own node, so
// `Version - 1` and `Version - 2` stop meaning "a node this reader refuses" the
// moment the version before them is shape-free, and a fixture spelling them
// passes through the read it was written to fail — the test then fails
// somewhere else, in the gate that never heard of the node.
func refusedOlderVersion(t *testing.T) int {
	t.Helper()
	for v := projectpolicy.Version - 1; v >= 1; v-- {
		if projectpolicy.ReadsVersion(v) {
			continue
		}
		if !projectpolicy.Migratable(v) {
			t.Fatalf("policy version %d is refused by this reader and no migration step reaches it, so no fixture can be built from it: this binary's Version is %d", v, projectpolicy.Version)
		}
		return v
	}
	t.Fatalf("every policy version below this binary's %d is read as this reader's own, so no older node is refused: check projectpolicy's shape-free steps", projectpolicy.Version)
	return 0
}

// v3NodeMountingTheBitbucketToken is a version-3 node whose only profile
// mounts the project's Bitbucket credential: the node whose migration cannot
// state the block that credential is bounded by, and so the node that needs
// the local config (Migrate's own note says so).
func v3NodeMountingTheBitbucketToken() map[string]any {
	return map[string]any{
		"profiles": map[string]any{
			"standard": map[string]any{
				"provider": "bitbucket", "cpu": 1, "memory": "2Gi", "timeout_class": "6h",
				"allow_repos": []string{"bitbucket/workspace-a/repo-a"},
				"secrets":     []string{"bitbucket-token"},
			},
		},
	}
}

func TestUpdateMigratesAV3PolicyNodeAfterConfirmation(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	h := newMigrationRig(t, f, &initOptions{})
	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader("aurora\n"))

	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("the migration was refused: %v\n%s", err, out)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Fatalf("the node is version %d, want %d", got, projectpolicy.Version)
	}
	if !strings.Contains(out, fmt.Sprintf("published (version 3) and rewritten in place as version %d", projectpolicy.Version)) {
		t.Errorf("the confirmation diff does not say what it rewrote and as what:\n%s", out)
	}
	if !strings.Contains(out, "this publish loosens") {
		t.Errorf("the loosening was not named:\n%s", out)
	}
	if p := publishedPolicy(t, f); !slices.Contains(p.AllowRepos, "github/acme/hand-added") {
		t.Errorf("the migration dropped the owner's own allow-list entry: %v", p.AllowRepos)
	}
}

// TestUpdateMigrationTakesNoTypedName: nothing is typed for the write (T7,
// docs/no-prompt-policy). The person at the terminal confirms it by being
// there — whatever the line they left on the input is, and with the banner
// above the write rather than a prompt under it — and a session nobody is at
// is written with one line and reads nothing (the owner's ruling of
// 2026-12-18: the migration widens nothing).
func TestUpdateMigrationTakesNoTypedName(t *testing.T) {
	t.Run("a person at the terminal", func(t *testing.T) {
		f := newProjectFixture(t, "")
		f.db.Set(projectpolicy.PathShared(), derivedV3Node(nil))
		h := newMigrationRig(t, f, &initOptions{})
		fakeTerminal(t)
		h.cmd.SetIn(strings.NewReader("not-the-project\n"))

		out, err := h.apply(t, false)
		if err != nil {
			t.Fatalf("a person at the terminal was refused: %v\n%s", err, out)
		}
		if strings.Contains(out, "Type ") || strings.Contains(out, "[y/N]") {
			t.Errorf("the person at the terminal was asked to type something:\n%s", out)
		}
		if !strings.Contains(out, "note: this rewrites the published policy node") {
			t.Errorf("the write was not noted:\n%s", out)
		}
		if got := nodeVersionOn(t, f.db); got == 3 {
			t.Errorf("the node was not written (version %d)", got)
		}
	})
	t.Run("nobody at the terminal", func(t *testing.T) {
		f := newProjectFixture(t, "")
		f.db.Set(projectpolicy.PathShared(), derivedV3Node(nil))
		h := newMigrationRig(t, f, &initOptions{})
		noTerminal(t)
		h.cmd.SetIn(iotest.ErrReader(errors.New("stdin was read")))

		out, err := h.apply(t, false)
		if err != nil {
			t.Fatalf("a session nobody is at was refused a migration: %v\n%s", err, out)
		}
		if strings.Contains(out, "CONFIRM") || !strings.Contains(out, "note: ") {
			t.Errorf("the write is not one plain line:\n%s", out)
		}
		if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
			t.Errorf("the node is version %d, want %d", got, projectpolicy.Version)
		}
	})
}

func TestUpdatePolicyMigrationPreservesHandEditedAllowList(t *testing.T) {
	f := newProjectFixture(t, "")
	node := v3Node(nil)
	node["clone_urls"] = map[string]any{"github%2Facme%2Fapp": "https://github.com/acme/app.git"}
	f.db.Set(projectpolicy.PathShared(), node)
	h := newMigrationRig(t, f, &initOptions{})

	if out, err := h.apply(t, true); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Fatalf("the node is version %d, want %d", got, projectpolicy.Version)
	}
	p := publishedPolicy(t, f)
	if !slices.Contains(p.AllowRepos, "github/acme/hand-added") {
		t.Errorf("the owner's allow-list entry is gone: %v", p.AllowRepos)
	}
	if p.CloneURLs["github/acme/app"] != "https://github.com/acme/app.git" {
		t.Errorf("the clone_urls block no release writes is not carried over: %v", p.CloneURLs)
	}
}

func TestUpdatePolicyMigrationRefusesANewerNode(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), map[string]any{
		"version": projectpolicy.Version + 1, "budget": map[string]any{"mode": "enforce", "per_run_usd": 5},
		"allow_repos": []string{"github/acme/app"},
	})
	h := newMigrationRig(t, f, &initOptions{})

	err := h.check()
	if err == nil {
		t.Fatal("a node written by a newer Fugaro was accepted")
	}
	// Migrate answers with the shared sentence alone; the remedy is the
	// caller's to word (projectpolicy.SkewSentence), and a refusal with no
	// move in it leaves the operator with nothing to do.
	for _, want := range []string{fmt.Sprint(projectpolicy.Version + 1), "upgrade Fugaro (brew upgrade dimipaun/tap/fugaro)", "fugaro update"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	assertNamesTheBinaryUpgrade(t, err.Error())
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version+1 {
		t.Errorf("the node moved to version %d", got)
	}
	out, err2 := h.apply(t, true)
	if err2 == nil {
		t.Errorf("the write went ahead over a newer node:\n%s", out)
	}
}

// TestUpdatePolicyMigrationRefusesAVersionNoMigratorReaches: a node below the
// chain's first step is one 0.8.0 or 0.8.5 wrote, and no step reaches it
// (projectpolicy.VersionSince). The migration cannot move it, and Migrate
// refuses it as the same older-than-this-reader skew a publish does — so the
// remedy the operator reads has to be the one that works there, not a bare
// sentence with no move.
func TestUpdatePolicyMigrationRefusesAVersionNoMigratorReaches(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), map[string]any{
		"version": 1, "budget": map[string]any{"mode": "enforce", "per_run_usd": 5},
		"allow_repos": []string{"github/acme/app"},
	})
	h := newMigrationRig(t, f, &initOptions{})

	err := h.check()
	if err == nil {
		t.Fatal("a version-1 node, which no migrator reaches, was accepted")
	}
	for _, want := range []string{"version 1", "fugaro project policy publish --delete"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if got := nodeVersionOn(t, f.db); got != 1 {
		t.Errorf("the node moved to version %d", got)
	}
	out, err2 := h.apply(t, true)
	if err2 == nil {
		t.Errorf("a node no migrator reaches was written over:\n%s", out)
	}
}

// TestUpdatePolicyMigrationSaysWhenNothingIsPublished: a project with a budget
// backend and no node in it is a state of its own, and both doors word it the
// way the delete and show paths do. "the published policy is version 4" would
// send the operator looking for a policy that is not there.
func TestUpdatePolicyMigrationSaysWhenNothingIsPublished(t *testing.T) {
	f := newProjectFixture(t, "")
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Done || !strings.Contains(st.Detail, "no policy is published") {
		t.Fatalf("the check says %s %q, want the no-policy detail", st.State, st.Detail)
	}
	if strings.Contains(st.Detail, fmt.Sprintf("version %d", projectpolicy.Version)) {
		t.Errorf("the check claims a node that is not there: %q", st.Detail)
	}
	plan, err := h.s.Plan(context.Background(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.NothingToDo || !strings.Contains(plan.Detail, "no policy is published") {
		t.Errorf("the plan says %+v, want the no-policy detail", plan)
	}
	if v := f.db.Value(projectpolicy.PathShared()); v != nil {
		t.Errorf("the stage published a node of its own: %v", v)
	}
}

// TestUpdatePublishesTheFirstPolicyNodeForACatalog is #1656's red step. The
// stage returned Done with the no-policy detail for every project that had
// never published a node, so an image_catalog the operator had written into the
// local config reached no run: the catalog lives in the published node and in
// nowhere else — no job's environment carries one — and the operator who had
// just added one was told there was nothing to do, with
// `fugaro project policy publish` as the second command `fugaro update`'s one
// command must not need. Every later catalog edit goes through this stage; only
// the first publish was missing.
func TestUpdatePublishesTheFirstPolicyNodeForACatalog(t *testing.T) {
	f := newProjectFixture(t, catalogConfigYAML)
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the check says %s %q, want the first publish left to do", st.State, st.Detail)
	}
	if !strings.Contains(st.Detail, "no policy is published") {
		t.Errorf("the check does not say the project has no node: %q", st.Detail)
	}
	if !strings.Contains(st.Detail, "the image_catalog") || strings.Contains(st.Detail, "guardrails") {
		t.Errorf("the check names a member this config does not state: %q", st.Detail)
	}
	plan, err := h.s.Plan(context.Background(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.NothingToDo {
		t.Errorf("the plan leaves the first publish out: %+v", plan)
	}
	if v := f.db.Value(projectpolicy.PathShared()); v != nil {
		t.Fatalf("the preview wrote a node of its own: %v", v)
	}

	// At a terminal the first publish is written with nothing typed.
	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader("aurora\n"))
	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("the first publish was refused: %v\n%s", err, out)
	}
	if strings.Contains(out, "⚠ CONFIRM") || !strings.Contains(out, "the project's first policy node") {
		t.Errorf("the first publish asked for a typed name or did not say what it writes:\n%s", out)
	}
	if !strings.Contains(out, "this publish creates the node") || !strings.Contains(out, "image_catalog") {
		t.Errorf("the diff the operator confirmed does not name the catalog it creates the node with:\n%s", out)
	}
	p := publishedPolicy(t, f)
	if p.ImageCatalog == nil {
		t.Fatalf("the published node carries no catalog: %+v", p)
	}
	var names []string
	for _, e := range p.ImageCatalog.Entries {
		names = append(names, e.Name)
	}
	if want := []string{"universal", "rust"}; !slices.Equal(names, want) {
		t.Errorf("the published catalog carries %v, want %v", names, want)
	}
}

// TestUpdatePublishesTheFirstPolicyNodeForTheCrafts is the crafts family's half
// of #1656. A run reads what a craft's calls go out on — the credential or the
// pool its access names, the model it runs, the pool that spreads it across
// subscriptions — off the published node and nowhere else (docs/model-crafts
// §1–3), so a project whose config states them and which has never published a
// node had them in a file no run reads, with `fugaro project policy publish` as
// the second command `fugaro update`'s one command must not need: the stage
// reported there was nothing to do. The three blocks are entries of the list in
// their own right, each naming what this file holds.
func TestUpdatePublishesTheFirstPolicyNodeForTheCrafts(t *testing.T) {
	f := newProjectFixture(t, craftMembersYAML)
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the check says %s %q, want the first publish left to do", st.State, st.Detail)
	}
	for _, want := range []string{"no policy is published", "the crafts", "the craft credentials", "the craft pools"} {
		if !strings.Contains(st.Detail, want) {
			t.Errorf("the check does not say %q: %q", want, st.Detail)
		}
	}
	if strings.Contains(st.Detail, "guardrails") || strings.Contains(st.Detail, "clone URLs") {
		t.Errorf("the check names a member this config does not state: %q", st.Detail)
	}
	plan, err := h.s.Plan(context.Background(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.NothingToDo {
		t.Errorf("the plan leaves the first publish out: %+v", plan)
	}
	if v := f.db.Value(projectpolicy.PathShared()); v != nil {
		t.Fatalf("the preview wrote a node of its own: %v", v)
	}

	// At a terminal the first publish is written with nothing typed.
	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader("aurora\n"))
	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("the first publish was refused: %v\n%s", err, out)
	}
	if strings.Contains(out, "⚠ CONFIRM") || !strings.Contains(out, "the project's first policy node") {
		t.Errorf("the first publish asked for a typed name or did not say what it writes:\n%s", out)
	}
	p := publishedPolicy(t, f)
	if p.Crafts == nil || p.Crafts.Coder.Access != "acme-pool" || p.Crafts.SecurityReview.Access != "acme-main" {
		t.Errorf("the published node carries the crafts %+v, want the file's own", p.Crafts)
	}
	if got := p.CraftCredentials; len(got) != 1 || got[0].Name != "acme-main" {
		t.Errorf("the published node carries the credentials %+v, want the file's one", got)
	}
	if got := p.CraftPools; len(got) != 1 || got[0].Name != "acme-pool" {
		t.Errorf("the published node carries the pools %+v, want the file's one", got)
	}
}

// cascadeGradesYAML is N1's carrier the way an owner writes it: a cascade block
// whose backoff is not the schedule a node without one implies.
const cascadeGradesYAML = "credential_cascade: { backoff: { initial: 1s, cap: 30s } }\n"

// TestUpdatePublishesTheFirstPolicyNodeForTheCascade is N4's half of
// #1656, the crafts' entries one block over (D2607, F5, F6). The credentials
// service reads the cascade off the published node — its backoff and D142's two
// controls — so a project whose config states one and which has
// never published a node had the owner's own statement in a file no run reads,
// with `fugaro project policy publish` as the second command `fugaro update`'s
// one command must not need: the stage reported there was nothing to do. The
// publish's drift rows close that gap for a project that already holds a node;
// this is the door for one that holds none.
func TestUpdatePublishesTheFirstPolicyNodeForTheCascade(t *testing.T) {
	f := newProjectFixture(t, cascadeGradesYAML)
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the check says %s %q, want the first publish left to do", st.State, st.Detail)
	}
	for _, want := range []string{"no policy is published", "the credential cascade"} {
		if !strings.Contains(st.Detail, want) {
			t.Errorf("the check does not say %q: %q", want, st.Detail)
		}
	}
	if strings.Contains(st.Detail, "the crafts") || strings.Contains(st.Detail, "image_catalog") {
		t.Errorf("the check names a member this config does not state: %q", st.Detail)
	}
	plan, err := h.s.Plan(context.Background(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.NothingToDo {
		t.Errorf("the plan leaves the first publish out: %+v", plan)
	}
	if v := f.db.Value(projectpolicy.PathShared()); v != nil {
		t.Fatalf("the preview wrote a node of its own: %v", v)
	}

	// The write is behind the confirmation every first publish takes, and the
	// node it creates carries the two blocks the file states.
	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader(initProjectName + "\n"))
	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("the first publish was refused: %v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if p.Credentials == nil || p.Credentials.Backoff == nil ||
		p.Credentials.Backoff.Initial != "1s" || p.Credentials.Backoff.Cap != "30s" {
		t.Errorf("the published node carries the cascade %+v, want the file's own", p.Credentials)
	}
}

// orchestratorConfigYAML is the guardrail block the way an owner writes it: one
// cap below the person's max_parallel and one spawn rate, so the test can tell
// the block it published from the defaults a node without one implies.
const orchestratorConfigYAML = "orchestrator: {max_running: 1, spawn_per_minute: 1}\n"

// TestUpdatePublishesTheFirstPolicyNodeForAnOrchestratorBlock is #1656's second
// member, and the reason the first-publish question is asked of the block as
// well as of the catalog: the guardrails travel on the node and nowhere else
// (Shared() nils the key, ParseShared refuses it, no job's environment carries
// it), so a project that had never published a node and whose owner had just
// written an orchestrator block was told there was nothing to do — the
// guardrails reached the node only through `fugaro project policy publish`, the
// second command `fugaro update`'s one command must not need. Every later edit
// of the block goes through this stage's drift; only the first publish was
// missing.
func TestUpdatePublishesTheFirstPolicyNodeForAnOrchestratorBlock(t *testing.T) {
	f := newProjectFixture(t, orchestratorConfigYAML)
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the check says %s %q, want the first publish left to do", st.State, st.Detail)
	}
	if !strings.Contains(st.Detail, "no policy is published") {
		t.Errorf("the check does not say the project has no node: %q", st.Detail)
	}
	if !strings.Contains(st.Detail, "the orchestrator's guardrails") || strings.Contains(st.Detail, "image_catalog") {
		t.Errorf("the check names a member this config does not state: %q", st.Detail)
	}
	plan, err := h.s.Plan(context.Background(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.NothingToDo {
		t.Errorf("the plan leaves the first publish out: %+v", plan)
	}
	if v := f.db.Value(projectpolicy.PathShared()); v != nil {
		t.Fatalf("the preview wrote a node of its own: %v", v)
	}

	// At a terminal it is written with nothing typed, as the catalog's first
	// publish is, and the diff it prints names the block it creates the node with.
	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader("aurora\n"))
	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("the first publish was refused: %v\n%s", err, out)
	}
	if strings.Contains(out, "⚠ CONFIRM") || !strings.Contains(out, "the project's first policy node") {
		t.Errorf("the first publish asked for a typed name or did not say what it writes:\n%s", out)
	}
	if !strings.Contains(out, "this publish creates the node") || !strings.Contains(out, "orchestrator") {
		t.Errorf("the diff the operator confirmed does not name the guardrails it creates the node with:\n%s", out)
	}
	p := publishedPolicy(t, f)
	if p.Orchestrator == nil || p.Orchestrator.MaxRunning != 1 || p.Orchestrator.SpawnPerMinute != 1 {
		t.Fatalf("the published node carries %+v, want the block the config writes", p.Orchestrator)
	}

	// A block written but setting no key is not a statement (SetsNothing): it
	// keeps the node's like a silent config does, so it is no reason to create
	// one where none was — the first-publish question is asked again of the same
	// empty node and the stage stays done.
	empty := newProjectFixture(t, "orchestrator: {}\n")
	h2 := newMigrationRig(t, empty, &initOptions{})
	st, err = h2.s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Done {
		t.Errorf("the check says %s %q for a block that sets no key, want nothing to do", st.State, st.Detail)
	}
	if v := empty.db.Value(projectpolicy.PathShared()); v != nil {
		t.Errorf("a block that sets no key published a node: %v", v)
	}
}

// imageMapConfigYAML is the owner's repo-to-image map as the file writes it,
// and the only member of a node this config states: one repository of the
// project mapped to a catalog entry.
const imageMapConfigYAML = "image_map:\n  acme/app: universal\n"

// TestUpdatePublishesTheFirstPolicyNodeForAnImageMap is #1656's member for the
// map (D1906), and the reason the first-publish question is asked of it too: a
// run looks its own repository up in the map on the published node and nowhere
// else — the job's environment carries none, and the shared config refuses the
// key outright — so a project that had never published a node and whose owner
// had just mapped a repository was told there was nothing to do, and every run
// of that repository took the catalog's default image instead of the one they
// mapped it to, with `fugaro project policy publish` as the second command
// `fugaro update`'s one command must not need.
func TestUpdatePublishesTheFirstPolicyNodeForAnImageMap(t *testing.T) {
	f := newProjectFixture(t, imageMapConfigYAML)
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the check says %s %q, want the first publish left to do", st.State, st.Detail)
	}
	if !strings.Contains(st.Detail, "no policy is published") {
		t.Errorf("the check does not say the project has no node: %q", st.Detail)
	}
	if !strings.Contains(st.Detail, "the repo-to-image map") || strings.Contains(st.Detail, "image_catalog") || strings.Contains(st.Detail, "guardrails") {
		t.Errorf("the check names a member this config does not state: %q", st.Detail)
	}
	plan, err := h.s.Plan(context.Background(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.NothingToDo {
		t.Errorf("the plan leaves the first publish out: %+v", plan)
	}
	if v := f.db.Value(projectpolicy.PathShared()); v != nil {
		t.Fatalf("the preview wrote a node of its own: %v", v)
	}

	// At a terminal it is written with nothing typed, as the catalog's first
	// publish is, and the diff it prints names the map it creates the node with.
	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader("aurora\n"))
	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("the first publish was refused: %v\n%s", err, out)
	}
	if strings.Contains(out, "⚠ CONFIRM") || !strings.Contains(out, "the project's first policy node") {
		t.Errorf("the first publish asked for a typed name or did not say what it writes:\n%s", out)
	}
	if !strings.Contains(out, "this publish creates the node") || !strings.Contains(out, "repo_images") {
		t.Errorf("the diff the operator confirmed does not name the map it creates the node with:\n%s", out)
	}
	p := publishedPolicy(t, f)
	if got := p.RepoImages["github/acme/app"]; got != "universal" {
		t.Fatalf("the published node maps github/acme/app to %q, want the entry the config names: %+v", got, p.RepoImages)
	}
}

// policyMapBlockOn is a node's map member as the database holds it: the escaped
// shape, built from the block's own type, so no fixture spells a key the node
// would hold another way (RTDB refuses a key carrying "/").
// withDerivedBitbucketBlock gives a current node the bitbucket_token block a
// publish of the fixture's config derives (D3911), so a row about another
// member does not also owe that publish.
func withDerivedBitbucketBlock(t *testing.T, f *projectFixture, node map[string]any) {
	t.Helper()
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	block, err := projectpolicy.DeriveBitbucketTokenFor(lc.PolicyRepos(), lc.ProjectSecrets)
	if err != nil {
		t.Fatal(err)
	}
	if block != nil {
		node[bitbucketTokenKey] = policyMapBlockOn(t, block)
	}
}

func policyMapBlockOn(t *testing.T, m any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var block map[string]any
	if err := json.Unmarshal(raw, &block); err != nil {
		t.Fatal(err)
	}
	return block
}

// TestPolicyStageImageMapIsDrift is L11's red step (U1b): a node that serves
// the repository-to-image map as the old member alone is drift, because a key
// without a provider in it reaches no repository this release looks up. Before
// this, such a node matched the file read as the file's own map, so the check
// answered done and the map was never rewritten.
//
// The file records the generation of the node above it, which is what the
// red-step assertion needs: without it the check answers todo over the record
// alone (the drift is never consulted), so the test would pass on the code
// before this change for the wrong reason. The file is silent about the map
// itself — the node is the only place it is stated, which is the reading this
// pins: a run that took the map off the file alone would leave this node on the
// old member forever.
func TestPolicyStageImageMapIsDrift(t *testing.T) {
	f := newProjectFixture(t, "")
	node := currentPolicyNode()
	withDerivedBitbucketBlock(t, f, node)
	node["image_map"] = policyMapBlockOn(t, projectpolicy.ImageMap{"acme/app": "universal"})
	f.db.Set(projectpolicy.PathShared(), node)
	gen := nodeETag(t, f)
	setConfig(t, f, func(s string) string { return s + "policy_generation: " + gen + "\n" })
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("a node whose map is the old member reads %s %q, want it left to do: the map has to reach the node as repo_images, with the provider in every key", st.State, st.Detail)
	}
	if !strings.Contains(st.Detail, "repo_images") {
		t.Errorf("the check leaves the map to do without naming the member it has to reach the node as: %q", st.Detail)
	}
}

// TestPolicyStageMigratesImageMap is U1b's write: one `fugaro update` takes a
// file and a node that state the map as image_map and leaves repo_images in
// both, each key naming the provider its repository is at (R1), while the node
// keeps the old member until the step after the credentials service takes it
// away (D3376 as amended, R14).
func TestPolicyStageMigratesImageMap(t *testing.T) {
	f := newProjectFixture(t, imageMapConfigYAML)
	node := currentPolicyNode()
	withDerivedBitbucketBlock(t, f, node)
	node["image_map"] = policyMapBlockOn(t, projectpolicy.ImageMap{"acme/app": "universal"})
	f.db.Set(projectpolicy.PathShared(), node)
	h := newMigrationRig(t, f, &initOptions{})

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the stage refused an installation whose map is the old member: %v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if got := p.RepoImages["github/acme/app"]; got != "universal" {
		t.Errorf("the published repo_images maps github/acme/app to %q, want the entry the file names: %+v", got, p.RepoImages)
	}
	if got := p.ImageMap["acme/app"]; got != "universal" {
		t.Errorf("the node lost the old member in the same write: the step after the credentials service takes it away, so this stage keeps it: %+v", p.ImageMap)
	}
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if lc.ImageMap != nil {
		t.Errorf("the local config still states image_map: %v", lc.ImageMap)
	}
	if got := lc.RepoImages["github/acme/app"]; got != "universal" {
		t.Errorf("the local config's repo_images maps github/acme/app to %q, want universal: %v", got, lc.RepoImages)
	}
}

// TestUpdateConvergesAStaleGenerationWithAnImageMap is the migration beside
// D854: the file's recorded generation is older than the node's — another
// machine or a person published after this file was written — and the map is
// still the old member on both sides. The generation refusal is about an older
// FILE replacing a newer node, and this file carries nothing the node does not:
// the map the run publishes is the node's own, in the member L11 renames, so one
// `update` writes it and the installation is done. Before this, the migration's
// own row was read as a difference like any other, the re-seed was offered for a
// member the node has no value of, and every later update refused the same file.
func TestUpdateConvergesAStaleGenerationWithAnImageMap(t *testing.T) {
	f := newProjectFixture(t, imageMapConfigYAML)
	node := currentPolicyNode()
	withDerivedBitbucketBlock(t, f, node)
	node["image_map"] = policyMapBlockOn(t, projectpolicy.ImageMap{"acme/app": "universal"})
	f.db.Set(projectpolicy.PathShared(), node)
	setConfig(t, f, func(s string) string { return s + "policy_generation: etag-from-an-earlier-publish\n" })
	h := newMigrationRig(t, f, &initOptions{})

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("a file behind the node's generation whose map is the node's own was refused: %v\n%s", err, out)
	}
	if strings.Contains(out, "re-seed") {
		t.Errorf("the run offered to re-seed a file whose only difference is the map's own migration:\n%s", out)
	}
	if got := publishedPolicy(t, f).RepoImages["github/acme/app"]; got != "universal" {
		t.Errorf("the published node maps github/acme/app to %q, want the entry the file names: %+v", got, publishedPolicy(t, f).RepoImages)
	}
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if lc.ImageMap != nil {
		t.Errorf("the local config still states image_map: %v", lc.ImageMap)
	}
	if got := lc.RepoImages["github/acme/app"]; got != "universal" {
		t.Errorf("the local config's repo_images maps github/acme/app to %q, want universal: %v", got, lc.RepoImages)
	}
	if want := nodeETag(t, f); lc.PolicyGeneration != want {
		t.Errorf("policy_generation = %q, want the generation of the node this run wrote (%q)", lc.PolicyGeneration, want)
	}

	// One update is the whole of it: the installation as the next run reads it
	// has nothing left to do.
	again := newMigrationRig(t, f, &initOptions{})
	st, err := again.s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Done {
		t.Fatalf("the installation reads %s %q after one update, want it done", st.State, st.Detail)
	}
}

// TestUpdatePublishesTheFirstPolicyNodeForTheBakeSwitch is the same member
// class for the switch (D1901): what a run does with a repository's clone is
// read off the node, so a project whose owner had written `bake_repos: false`
// and had never published a node was told there was nothing to do, and every
// job of the project went on cloning again.
//
// A written true is a reason to create the node as well, which is the one
// spelling where this question is asked of a value that changes nothing for a
// reader (absent and true are one statement, BakesRepos): the publisher's row
// for the switch is reached by `lc.BakeRepos != nil` and the node it builds
// carries whatever the file writes, so a first publish that left a written
// answer behind would be a node that contradicts the file it was built from
// (the reading `orchestrator: {}` gets is the other one, and it is asked of the
// effective rule rather than of the key).
func TestUpdatePublishesTheFirstPolicyNodeForTheBakeSwitch(t *testing.T) {
	f := newProjectFixture(t, "bake_repos: false\n")
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the check says %s %q, want the first publish left to do", st.State, st.Detail)
	}
	if !strings.Contains(st.Detail, "no policy is published") {
		t.Errorf("the check does not say the project has no node: %q", st.Detail)
	}
	if !strings.Contains(st.Detail, "the bake switch") || strings.Contains(st.Detail, "image_catalog") || strings.Contains(st.Detail, "guardrails") {
		t.Errorf("the check names a member this config does not state: %q", st.Detail)
	}
	plan, err := h.s.Plan(context.Background(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.NothingToDo {
		t.Errorf("the plan leaves the first publish out: %+v", plan)
	}

	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader("aurora\n"))
	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("the first publish was refused: %v\n%s", err, out)
	}
	if !strings.Contains(out, "this publish creates the node") || !strings.Contains(out, "bake_repos") {
		t.Errorf("the diff the operator confirmed does not name the switch it creates the node with:\n%s", out)
	}
	p := publishedPolicy(t, f)
	if p.BakeRepos == nil || p.BakesRepos() {
		t.Fatalf("the published node carries bake_repos %v, want the false the config writes", p.BakeRepos)
	}

	// The other value of the same key is a reason to create the node too: the
	// node is built carrying what the file writes, and a member the file states
	// is one the node has to state for the two to agree.
	on := newProjectFixture(t, "bake_repos: true\n")
	h2 := newMigrationRig(t, on, &initOptions{})
	st, err = h2.s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Errorf("the check says %s %q for a written true, want it published like any other member the file states", st.State, st.Detail)
	}
	if v := on.db.Value(projectpolicy.PathShared()); v != nil {
		t.Errorf("the check wrote a node of its own: %v", v)
	}
}

// TestUpdatePublishesTheFirstPolicyNodeForTheTriageSwitch is the same member
// class for the switch the review finding names (D1854): the stage turns on
// what the node says, so a project whose owner had written `triage: false` and
// had never published a node would go on judging findings the owner turned the
// judge off for — and the first publish is what carries the answer, with no
// second command (the HARD RULE). Only the written false asks the question, the
// bake switch's reason: an absent key and a written true are one statement to
// every reader (config.Agent.TriageOn), so the check is reached by the key's
// presence and not by its value.
func TestUpdatePublishesTheFirstPolicyNodeForTheTriageSwitch(t *testing.T) {
	f := newProjectFixture(t, "triage: false\n")
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the check says %s %q, want the first publish left to do", st.State, st.Detail)
	}
	if !strings.Contains(st.Detail, "the triage switch") || strings.Contains(st.Detail, "the bake switch") {
		t.Errorf("the check names a switch this config does not state: %q", st.Detail)
	}
	plan, err := h.s.Plan(context.Background(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.NothingToDo {
		t.Errorf("the plan leaves the first publish out: %+v", plan)
	}

	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader("aurora\n"))
	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("the first publish was refused: %v\n%s", err, out)
	}
	if !strings.Contains(out, "triage") {
		t.Errorf("the diff the operator confirmed does not name the switch it creates the node with:\n%s", out)
	}
	p := publishedPolicy(t, f)
	if p.Triage == nil || *p.Triage {
		t.Fatalf("the published node carries triage %v, want the false the config writes", p.Triage)
	}
}

// TestUpdatePublishesTheFirstPolicyNodeForTheReviewAgainstTaskSwitch is the same
// member class for the switch RA8b gives the local config (R7, D2935): the
// answer a project's runs read is the node's — a published false is the
// project-wide default a repository's own true turns back on, and a written true
// forces the check on — so a project whose config writes the switch and which
// never published a node had left the owner's own ceiling in a file no run
// reads, with `fugaro project policy publish` as the second command the HARD
// RULE forbids. The check is reached by the key's presence rather than by its
// value, the triage switch's rule one key over: what a first publish must not
// leave behind is a member the node does not carry while the file states it.
func TestUpdatePublishesTheFirstPolicyNodeForTheReviewAgainstTaskSwitch(t *testing.T) {
	f := newProjectFixture(t, "review_against_task: false\n")
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the check says %s %q, want the first publish left to do", st.State, st.Detail)
	}
	if !strings.Contains(st.Detail, "no policy is published") {
		t.Errorf("the check does not say the project has no node: %q", st.Detail)
	}
	if !strings.Contains(st.Detail, "the review-against-task switch") || strings.Contains(st.Detail, "the triage switch") {
		t.Errorf("the check names a switch this config does not state: %q", st.Detail)
	}
	plan, err := h.s.Plan(context.Background(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.NothingToDo {
		t.Errorf("the plan leaves the first publish out: %+v", plan)
	}

	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader("aurora\n"))
	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("the first publish was refused: %v\n%s", err, out)
	}
	if !strings.Contains(out, "review_against_task") {
		t.Errorf("the diff the operator confirmed does not name the switch it creates the node with:\n%s", out)
	}
	p := publishedPolicy(t, f)
	if p.ReviewAgainstTask == nil || *p.ReviewAgainstTask {
		t.Fatalf("the published node carries review_against_task %v, want the false the config writes", p.ReviewAgainstTask)
	}
}

// TestUpdatePublishesTheFirstPolicyNodeForTheSubscriptionSwitch is the same
// member class once more for the pools' subscription switch (F22, D1622,
// D1636): the switch is read off the published node and nowhere else, and
// while it is off a pool of two or more subscriptions serves nothing, so a
// project whose owner had turned it on — `settings set subscription_spread
// true` at their own terminal — and which never published a node would leave
// the owner's own act in a file no run reads. The first publish of the one
// command is what carries it (the HARD RULE), and the value here is the true
// the spread is turned on with.
func TestUpdatePublishesTheFirstPolicyNodeForTheSubscriptionSwitch(t *testing.T) {
	f := newProjectFixture(t, "subscription_spread: true\n")
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the check says %s %q, want the first publish left to do", st.State, st.Detail)
	}
	if !strings.Contains(st.Detail, "the pools' subscription switch") {
		t.Errorf("the check does not name the switch this config states: %q", st.Detail)
	}
	plan, err := h.s.Plan(context.Background(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.NothingToDo {
		t.Errorf("the plan leaves the first publish out: %+v", plan)
	}

	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader("aurora\n"))
	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("the first publish was refused: %v\n%s", err, out)
	}
	if !strings.Contains(out, "subscription_spread") {
		t.Errorf("the diff the operator confirmed does not name the switch it creates the node with:\n%s", out)
	}
	p := publishedPolicy(t, f)
	if p.SubscriptionSpread == nil || !*p.SubscriptionSpread {
		t.Fatalf("the published node carries subscription_spread %v, want the true the config writes", p.SubscriptionSpread)
	}
}

// TestUpdatePublishesTheFirstPolicyNodeForTheCloneURLs is the same member class
// for the block the local config states (SD5, D842): the URL a run clones from
// is read off the published node — no job's environment carries it — so a
// project whose owner had written the block and which had never published a
// node had left where its runs clone from in a file no run reads. The file is
// the block's source from this release on, so a first publish that skipped it
// is the one state where a written block reaches no run at all.
func TestUpdatePublishesTheFirstPolicyNodeForTheCloneURLs(t *testing.T) {
	f := newProjectFixture(t, "clone_urls:\n  github/acme/app: https://github.com/acme/app\n")
	h := newMigrationRig(t, f, &initOptions{})

	st, err := h.s.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.State != initflow.Todo {
		t.Fatalf("the check says %s %q, want the first publish left to do", st.State, st.Detail)
	}
	if !strings.Contains(st.Detail, "the clone URLs") || strings.Contains(st.Detail, "the bake switch") {
		t.Errorf("the check names a member this config does not state: %q", st.Detail)
	}
	plan, err := h.s.Plan(context.Background(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if plan.NothingToDo {
		t.Errorf("the plan leaves the first publish out: %+v", plan)
	}

	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader("aurora\n"))
	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("the first publish was refused: %v\n%s", err, out)
	}
	if !strings.Contains(out, "this publish creates the node") || !strings.Contains(out, "clone_urls") {
		t.Errorf("the diff the operator confirmed does not name the block it creates the node with:\n%s", out)
	}
	if got := publishedPolicy(t, f).CloneURL("github/acme/app"); got != "https://github.com/acme/app" {
		t.Errorf("the published node carries %q for github/acme/app, want the URL the config states", got)
	}
}

// catalogConfigWithNoRepos rewrites the fixture's config so the project lists no
// repository while the catalog the fixture's extra block states stays: a first
// publish from it would write a node whose allow-list admits nothing, which is
// doctor's allow-list-empty state and stops every run of the project before it
// starts.
func setCatalogConfigWithNoRepos(t *testing.T, f *projectFixture) {
	t.Helper()
	raw, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	const repos = "repos:\n  acme/app: { provider: github, workflows: [web] }\n  acme/other: { provider: bitbucket, workflows: [web] }\n"
	text := strings.Replace(string(raw), repos, "repos: {}\n", 1)
	if !strings.Contains(text, "repos: {}\n") || !strings.Contains(text, "image_catalog") {
		t.Fatal("the fixture's config does not carry the repositories this helper replaces")
	}
	if err := os.WriteFile(f.path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestUpdatePolicyFirstPublishIsRefusedWithoutAConfirmation: the node the stage
// writes when nothing is published is the one every run of the project is
// admitted by from here on, so a session with no terminal leaves it to the
// owner's own update, writes nothing and does not stop the run.
//
// A config that lists no repository is the publisher's own warning instead
// (#1674): that node admits nothing, so every run of the project stops before
// it starts, and a session without a terminal is refused with the publisher's
// sentence before the write.
func TestUpdatePolicyFirstPublishIsRefusedWithoutAConfirmation(t *testing.T) {
	f := newProjectFixture(t, catalogConfigYAML)
	h := newMigrationRig(t, f, &initOptions{})
	noTerminal(t)

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("a first publish with no terminal stopped the run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "the policy node is left as it is: a widening needs a terminal") {
		t.Errorf("no line leaves the first publish to the owner's own update:\n%s", out)
	}
	if v := f.db.Value(projectpolicy.PathShared()); v != nil {
		t.Fatalf("a first publish with no terminal wrote a node: %v", v)
	}

	// A config that lists no repository is the other refusal of the same write,
	// and the sentence is the publisher's own (#1674): the node admits nothing,
	// so every run of the project stops before it starts. Nothing is typed
	// under it any more (T7): the person at the terminal is what answers it,
	// and this session — still without one — is refused with that same
	// sentence, before anything is written.
	ger := newProjectFixture(t, catalogConfigYAML)
	setCatalogConfigWithNoRepos(t, ger)
	h2 := newMigrationRig(t, ger, &initOptions{})
	out, err = h2.apply(t, true)
	if err == nil {
		t.Fatalf("--yes published a policy that admits no repository:\n%s", out)
	}
	for _, want := range []string{"needs a real terminal", "every run stops before it starts"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if v := ger.db.Value(projectpolicy.PathShared()); v != nil {
		t.Fatalf("the refused publish wrote a node: %v", v)
	}
}

func TestUpdatePolicyMigrationLeavesAMalformedNodeUntouched(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), map[string]any{"version": 0})
	h := newMigrationRig(t, f, &initOptions{})

	err := h.check()
	if err == nil {
		t.Fatal("a node with no version a release ever wrote was accepted")
	}
	if !strings.Contains(err.Error(), "its version is 0") {
		t.Errorf("the refusal does not say which version it read: %v", err)
	}
	if got := nodeVersionOn(t, f.db); got != 0 {
		t.Errorf("the node moved to version %d", got)
	}
	out, err2 := h.apply(t, true)
	if err2 == nil {
		t.Errorf("a malformed node was written over:\n%s", out)
	}
}

// TestTheRefusingInflightAnswerStopsTheWrite drives the refusal through the
// answer no door passes any more (inflightAsk): `fugaro update` — the one
// command the upgrade is — answers the runs in flight with inflightQuiet and
// never refuses (TestUpdatePolicyMigrationWritesUnderRunsInFlight), and U4 of
// docs/plugin-user-scope/implementation-plan.md deleted the second door that
// passed this one. The answer is kept, and kept first, because it is the enum's
// zero value: a door that forgot to pass one refuses the write rather than
// making it, and of the two that is the safe side. This is what pins that the
// value still refuses.
func TestTheRefusingInflightAnswerStopsTheWrite(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	f.db.Set("agents", map[string]any{"proj-1234": map[string]any{"run-1": map[string]any{"repo": "github/acme/app", "updatedAt": time.Now().UnixMilli()}}})
	h := newMigrationRig(t, f, &initOptions{})
	m, _, err := h.s.plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	// --yes is the flag the in-flight refusal tells the operator to pass
	// once they have read what the migration does, exactly as --delete
	// does with it: without it, a run that read the node stops the write.
	err = policyMigrationConfirm(context.Background(), h.cmd, m, false, h.out, false, false, false, h.s.e.r.conditions(), inflightAsk)
	if err == nil {
		t.Fatalf("a run in flight did not stop the write:\n%s", h.out)
	}
	if !strings.Contains(err.Error(), "run(s) are in flight") || !strings.Contains(err.Error(), "fugaro runs ls") {
		t.Errorf("the refusal is not the in-flight one: %v", err)
	}
	// The refusal is the whole of what the operator gets: the check is before
	// the diff (policyMigrationConfirm), so a diff shown for a write that does
	// not happen — a document the operator cannot act on without a second run
	// — is never printed.
	if strings.Contains(h.out.String(), "rewritten in place as version") {
		t.Errorf("the diff was printed for a write that was refused:\n%s", h.out)
	}
	if got := nodeVersionOn(t, f.db); got != 3 {
		t.Errorf("the node moved to version %d while a run was in flight", got)
	}
}

// TestUpdatePolicyMigrationWritesUnderRunsInFlight is the owner's ruling of
// 2026-11-09 at this stage: `fugaro update` is the whole upgrade and it is safe
// while runs are in flight, so the door answers the same state the test above
// refuses with inflightQuiet — the node is written with no --yes and this stage
// says NOTHING about the runs. No refusal, no request to wait, and no note: the
// door's one line about them is printed once, before the first stage
// (update_in_flight.go's announceRunsInFlight), and a second line here would be
// the same fact read twice.
func TestUpdatePolicyMigrationWritesUnderRunsInFlight(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	f.db.Set("agents", map[string]any{"proj-1234": map[string]any{"run-1": map[string]any{"repo": "github/acme/app", "updatedAt": time.Now().UnixMilli()}}})
	h := newMigrationRig(t, f, &initOptions{})
	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader("aurora\n"))

	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("the update door refused a policy write for the runs in flight: %v\n%s", err, out)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Errorf("the node is version %d, want %d: the update door did not write it", got, projectpolicy.Version)
	}
	if strings.Contains(out, "run(s) are in flight") || strings.Contains(out, "fugaro runs ls") {
		t.Errorf("the update door's own stage said something about the runs in flight, which is the door's line:\n%s", out)
	}
}

// TestUpdatePolicyMigrationTakesYesWhileARunIsInFlight pins that --yes is
// accepted while a run is in flight on this door, which is what a scripted
// update passes. It is the flag the UPGRADE door's refusal tells the operator
// to use (the test above), and the reading `publish --delete` has; on the
// update door it is simply the confirmation, and the runs in flight change
// nothing about it.
func TestUpdatePolicyMigrationTakesYesWhileARunIsInFlight(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	f.db.Set("agents", map[string]any{"proj-1234": map[string]any{"run-1": map[string]any{"repo": "github/acme/app", "updatedAt": time.Now().UnixMilli()}}})
	h := newMigrationRig(t, f, &initOptions{})

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("--yes did not confirm the migration a run in flight stops without it: %v\n%s", err, out)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Errorf("the node is version %d, want %d", got, projectpolicy.Version)
	}
}

// TestUpdatePolicyManagedMigrationWritesUnderRunsInFlight: the owner's ruling
// of 2026-11-06 made a managed project's in-flight guard a note instead of a
// refusal, because with up to twenty cloud runs in flight the refusal fired
// nearly every time and left the owner unable to apply a policy at all. The
// ruling of 2026-11-09 (inflightQuiet) took the note away with the guard: the
// update door prints one line about the runs itself, before the first stage,
// and a stage line about the same runs would be the same fact read twice.
//
// What the managed case keeps is the rest of the 2026-11-06 ruling: the write
// proceeds — with no --yes and no run asked to finish — and the stage's own
// typed confirmation is NOT asked of a person on a managed project (the rig's
// gate admits nothing, so admitted is false here, and the person branch is what
// spares the prompt). The node is written, and the generation the write landed
// is recorded in the file it was built from exactly as a run with nothing in
// flight records it.
func TestUpdatePolicyManagedMigrationWritesUnderRunsInFlight(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	h := newMigrationRig(t, f, &initOptions{}).managedGate().inFlight()
	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader("aurora\n"))

	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("a managed project's migration was refused for the runs in flight: %v\n%s", err, out)
	}
	if strings.Contains(out, "run(s) are in flight") {
		t.Errorf("the stage printed its own line about the runs in flight, which is the door's:\n%s", out)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Errorf("the node is version %d, want %d: the note did not let the write through", got, projectpolicy.Version)
	}
	if strings.Contains(out, "⚠ CONFIRM (project aurora)") {
		t.Errorf("a person on a managed project was asked to type the project's name (the owner's ruling of 2026-11-06):\n%s", out)
	}
	if !strings.Contains(out, "note: this rewrites the published policy node in place") {
		t.Errorf("the write did not say what it does:\n%s", out)
	}
	if gen, want := recordedGeneration(t, f), nodeETag(t, f); gen != want {
		t.Errorf("the generation the write landed is recorded as %q, want %q: the runs in flight changed the record", gen, want)
	}
}

// TestUpdatePolicyManagedMigrationUnderAMarkerKeepsTheRefusal: a coding agent's
// session is not widened by the update door's ruling — every ruling widens the
// person's own session and never a marker's — so a marker keeps the refusal
// even on `fugaro update`'s own step, which passes inflightQuiet for every
// other session. The guard is reached only where the gate admitted the node (a
// session the gate refuses never gets this far), so the tail is driven directly
// with admitted true, which is the answer an admitted managed step carries.
func TestUpdatePolicyManagedMigrationUnderAMarkerKeepsTheRefusal(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	h := newMigrationRig(t, f, &initOptions{}).inFlight()
	t.Setenv("CLAUDECODE", "1")
	m, _, err := h.s.plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	err = policyMigrationConfirm(context.Background(), h.cmd, m, false, h.out, true, true, false, h.s.e.r.conditions(), inflightQuiet)
	if err == nil {
		t.Fatalf("a coding agent's session wrote a managed project's policy with a run in flight:\n%s", h.out)
	}
	if !strings.Contains(err.Error(), "run(s) are in flight") {
		t.Errorf("the refusal is not the in-flight one: %v", err)
	}
	if got := nodeVersionOn(t, f.db); got != 3 {
		t.Errorf("the node moved to version %d under a marker", got)
	}
}

// TestSetupPolicyStepKeepsTheRunsInFlightAnswer: the policy stage is not the
// update door's alone — initStages registers it for `fugaro setup` and for
// `fugaro accounts add` / `accounts rm` too — and the owner's ruling of
// 2026-11-09 (inflightQuiet) is the update door's. A stage that passed that
// answer for every door would publish the node under the runs in flight with no
// refusal, no --yes and no line at all, because the line about them is the
// update door's own (announceRunsInFlight). So the doors that are not the
// update door keep the answer of 2026-11-06 they had before it
// (inflightManaged): a managed project's own session is told the count and
// writes, and every other session is refused without --yes.
func TestSetupPolicyStepKeepsTheRunsInFlightAnswer(t *testing.T) {
	for _, tc := range []struct {
		name    string
		managed bool
		want    string
		writes  bool
	}{
		{
			// The refusal --yes is the way past, unchanged: the update door is
			// the one command the whole upgrade is, so the door that is not it
			// still waits for the runs exactly as it did before.
			name: "an unmanaged project's setup is refused",
			want: "run(s) are in flight: a run that is mid-flight read the policy this migration would rewrite",
		},
		{
			name:    "a managed project's setup writes and is told the count",
			managed: true,
			want:    "1 run(s) are in flight and a run whose model calls go through the credentials service reads the new policy on its next call",
			writes:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProjectFixture(t, "")
			f.db.Set(projectpolicy.PathShared(), v3Node(nil))
			h := newMigrationRig(t, f, &initOptions{door: setupDoor.name}).inFlight()
			if tc.managed {
				h.managedGate()
			}
			fakeTerminal(t)
			h.cmd.SetIn(strings.NewReader("aurora\n"))

			out, err := h.apply(t, false)
			if tc.writes {
				if err != nil {
					t.Fatalf("a managed project's setup was refused for the runs in flight: %v\n%s", err, out)
				}
				if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
					t.Errorf("the node is version %d, want %d: the setup wrote nothing", got, projectpolicy.Version)
				}
				if !strings.Contains(out, tc.want) {
					t.Errorf("the stage did not say %q:\n%s", tc.want, out)
				}
				return
			}
			if err == nil {
				t.Fatalf("an unmanaged project's setup published the node under a run in flight:\n%s", out)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal is not the in-flight one: %v", err)
			}
			if got := nodeVersionOn(t, f.db); got != 3 {
				t.Errorf("the node moved to version %d under the refusal", got)
			}
		})
	}
}

// TestUpgradePolicyReseedAsksAboutRunsInFlightBeforeItWritesTheFile: the
// in-flight refusal is about the node a run rewrites, and D854's re-seed carries
// a pending migration with it — so on the door that keeps the refusal (`fugaro
// upgrade`'s own step) it is asked before the re-seed of this machine's file,
// not after it. A run that re-seeded first would have moved the file under a
// write this refusal exists to stop, and would have taken the operator's typed
// confirmation for a write that then does not happen. The update door re-seeds
// and writes: nothing it changes is held by the run (docs/design/update-in-flight.md).
func TestUpgradePolicyReseedAsksAboutRunsInFlightBeforeItWritesTheFile(t *testing.T) {
	f := newProjectFixture(t, "")
	setConfig(t, f, func(s string) string { return s + "policy_generation: etag-from-an-earlier-publish\n" })
	f.db.Set(projectpolicy.PathShared(), v3Node(map[string]any{
		"budget": map[string]any{"mode": "enforce", "per_run_usd": 9},
	}))
	f.db.Set("agents", map[string]any{"proj-1234": map[string]any{"run-1": map[string]any{"repo": "github/acme/app", "updatedAt": time.Now().UnixMilli()}}})
	h := newMigrationRig(t, f, &initOptions{})
	// The fixture's budget block is the flow style projectConfigText writes, and
	// a member inside a flow collection is one yamledit refuses to splice: the
	// re-seed this test is about is the one that would land.
	blockBudgetConfig(t, f)
	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader("aurora\n"))
	m, _, err := h.s.plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}

	err = policyMigrationConfirm(context.Background(), h.cmd, m, false, h.out, false, false, false, h.s.e.r.conditions(), inflightAsk)
	if err == nil {
		t.Fatalf("a run in flight did not stop the re-seed:\n%s", h.out)
	}
	if !strings.Contains(err.Error(), "run(s) are in flight") {
		t.Errorf("the refusal is not the in-flight one: %v", err)
	}
	after, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("the file was re-seeded while a run was in flight:\nbefore %s\nafter  %s", before, after)
	}
	if got := nodeVersionOn(t, f.db); got != 3 {
		t.Errorf("the node moved to version %d while a run was in flight", got)
	}
}

// TestUpdatePolicyStageDoesNotAdoptAWriterThatLandsBeforeTheRecord: the write is
// conditional on the ETag the run read, and the generation the file is left
// recording is checked against the node before it is recorded — by reading it
// back, because the write's own answer carries no ETag. A writer that lands in
// between holds the node now, and adopting THAT generation is the one state D854
// cannot catch afterwards: this machine's file would claim a node it never wrote,
// so the next edit would look like this machine's own publish and would overwrite
// the newer node.
func TestUpdatePolicyStageDoesNotAdoptAWriterThatLandsBeforeTheRecord(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), staleBudgetNode())
	h := newMigrationRig(t, f, &initOptions{})
	if err := h.check(); err != nil {
		t.Fatal(err)
	}
	published := nodeETag(t, f)

	// The plan is read once per run (policyMigrateStage.plan), so the two
	// requests the write makes are the write itself and the read the record is
	// made from: holding them is what puts another writer between them.
	stampedWrite, releaseWrite := f.db.HoldNext(projectpolicy.PathShared())
	stampedRead, releaseRead := f.db.HoldNext(projectpolicy.PathShared())
	done := make(chan struct{})
	var out string
	var err error
	go func() {
		defer close(done)
		out, err = h.apply(t, true)
	}()
	<-stampedWrite
	releaseWrite()
	<-stampedRead
	f.db.Set(projectpolicy.PathShared(), staleBudgetNodeAt(7))
	releaseRead()
	<-done

	if err == nil {
		t.Fatalf("the run recorded the generation of a node another writer had moved:\n%s", out)
	}
	for _, want := range []string{"was written and then changed again", "fugaro project policy show"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if gen := recordedGeneration(t, f); gen == nodeETag(t, f) || gen == published {
		t.Errorf("policy_generation = %q: a generation was recorded for a node this run does not hold", gen)
	}
	if got := nodeCeiling(t, f); got != 7 {
		t.Errorf("the node's ceiling is %v, want the other writer's 7: this run's write overwrote it", got)
	}
}

// TestUpdatePolicyMigrationVerifiesTheNodeItWrote: Verify is the read-back the
// write ends with, and the version is what it watches: a write that did not
// land, or a node another writer moved back under it, is a policy this Fugaro
// would keep rewriting on every run.
func TestUpdatePolicyMigrationVerifiesTheNodeItWrote(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	h := newMigrationRig(t, f, &initOptions{})

	if out, err := h.apply(t, true); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := h.s.Verify(context.Background()); err != nil {
		t.Fatalf("the node the migration has just written does not verify: %v", err)
	}
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	err := h.s.Verify(context.Background())
	if err == nil {
		t.Fatal("a node back at version 3 verified")
	}
	if !strings.Contains(err.Error(), "still version 3") {
		t.Errorf("the refusal is not the version one: %v", err)
	}
}

// TestUpdatePolicyMigrationVerifyReadsTheNodeBack: the version alone is not the
// verification. Migrate short-circuits on a node already at this version, so a
// run of it over the bytes read back never reaches the reader gate — the gate
// it ran judged the document the walk was about to write, not what the database
// now holds. This node is at this Fugaro's own version and unreadable (the
// budget block is strict), which is the write a version-only check would have
// called verified.
func TestUpdatePolicyMigrationVerifyReadsTheNodeBack(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	h := newMigrationRig(t, f, &initOptions{})

	if out, err := h.apply(t, true); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	f.db.Set(projectpolicy.PathShared(), map[string]any{
		"version": projectpolicy.Version, "budget": map[string]any{"mode": "enforce", "per_run_usd": 5, "no_such_field": 1},
		"allow_repos": []string{"github/acme/app"},
	})
	err := h.s.Verify(context.Background())
	if err == nil {
		t.Fatal("a node at this version that the reader refuses verified")
	}
	for _, want := range []string{"cannot be read back", "no_such_field"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal lacks %q: %v", want, err)
		}
	}
}

// TestUpdatePolicyReseedVerifyReadsTheNodeBack: the re-seed D854 offers writes
// no node of its own, and Verify skipping that one is right. A re-seed that
// carries a migration beside it does write the node, and that write is read
// back like any other: the question is asked of the plan (writesNode), so a
// migration that did not land is caught here rather than by the next run
// rewriting it.
func TestUpdatePolicyReseedVerifyReadsTheNodeBack(t *testing.T) {
	f := newProjectFixture(t, "")
	setConfig(t, f, func(s string) string { return s + "policy_generation: etag-from-an-earlier-publish\n" })
	f.db.Set(projectpolicy.PathShared(), v3Node(map[string]any{
		"budget": map[string]any{"mode": "enforce", "per_run_usd": 9},
	}))
	h := newMigrationRig(t, f, &initOptions{})
	blockBudgetConfig(t, f)

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the re-seed and the migration did not finish: %v\n%s", err, out)
	}
	if err := h.s.Verify(context.Background()); err != nil {
		t.Fatalf("the node the re-seed's migration has just written does not verify: %v", err)
	}
	// The node put back where the run found it: a migration this run did not
	// leave behind is one it would make again on every run.
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	err = h.s.Verify(context.Background())
	if err == nil {
		t.Fatal("a re-seed's migration that left the node at version 3 verified")
	}
	if !strings.Contains(err.Error(), "still version 3") {
		t.Errorf("the refusal is not the version one: %v", err)
	}
}

func TestUpdatePolicyMigrationRefusedInAgentSession(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	h := newMigrationRig(t, f, &initOptions{})
	t.Setenv("CLAUDECODE", "1")

	out, err := h.apply(t, true)
	var ae *initflow.AgentError
	if !errors.As(err, &ae) {
		t.Fatalf("a coding agent's session was allowed to write the policy: %v\n%s", err, out)
	}
	if !strings.Contains(err.Error(), "coding agent") {
		t.Errorf("the refusal does not say why: %v", err)
	}
	if got := nodeVersionOn(t, f.db); got != 3 {
		t.Errorf("the node moved to version %d in an agent session", got)
	}
}

func TestUpdatePolicyMigrationETagConflictWritesNothing(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	h := newMigrationRig(t, f, &initOptions{})
	if err := h.check(); err != nil {
		t.Fatal(err)
	}
	// Another publish lands between the read the diff was made against and
	// the write: the node the operator read is not the node that is there,
	// so the write refuses rather than replacing it.
	f.db.Set(projectpolicy.PathShared(), map[string]any{
		"version": 3, "budget": map[string]any{"mode": "enforce", "per_run_usd": 9},
		"allow_repos": []string{"github/acme/app"},
	})

	out, err := h.apply(t, true)
	if err == nil {
		t.Fatalf("the migration overwrote a node that changed under it:\n%s", out)
	}
	if !strings.Contains(err.Error(), "changed since this migration read it") {
		t.Errorf("the refusal is not the ETag one: %v", err)
	}
	if got := nodeVersionOn(t, f.db); got != 3 {
		t.Errorf("the node moved to version %d", got)
	}
	raw, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "9") {
		t.Errorf("the write landed anyway, and the other writer's node is gone: %s", raw)
	}
}

func TestUpdateMigrationDerivesTheBitbucketBlockFromLocalConfig(t *testing.T) {
	fakeTerminal(t) // a changed or newly derived member needs a terminal (D4845)
	f := newProjectFixture(t, bitbucketTokenConfig)
	f.db.Set(projectpolicy.PathShared(), v3Node(v3NodeMountingTheBitbucketToken()))
	h := newMigrationRig(t, f, &initOptions{})

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("a version-3 node mounting the Bitbucket credential was not migrated: %v\n%s", err, out)
	}
	bt := publishedPolicy(t, f).BitbucketToken
	if bt == nil {
		t.Fatalf("the migrated node carries no bitbucket_token block, so nothing states what the token reaches:\n%s", out)
	}
	if want := []string{"bitbucket/workspace-a/repo-a"}; !slices.Equal(bt.AllowRepos, want) {
		t.Errorf("bitbucket_token.allow_repos = %v, want %v", bt.AllowRepos, want)
	}
	if !strings.Contains(out, "derived from the project's local config, as a publish derives them: bitbucket_token") {
		t.Errorf("the diff does not say what the local config supplied:\n%s", out)
	}
	// The republish Migrate asks for is answered here rather than passed on:
	// the block is in the node now, so a diff telling the operator to
	// republish would be a move that undoes the migration.
	if strings.Contains(out, "republish to derive the Bitbucket block") {
		t.Errorf("the diff asks for a republish the derivation just made unnecessary:\n%s", out)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Errorf("the node is version %d, want %d", got, projectpolicy.Version)
	}
}

// TestUpdateConvergesALocalConfigThatMountsTheBitbucketToken: the owner's
// ruling of 2026-11-14 refuses a profile mounting the Bitbucket credential at
// `fugaro project policy publish`, and it must not reach this stage. The
// installation this test is handed is the one the ruling left in the field: a
// local config that mounts the credential in a profile, which this repository
// published without complaint before the ruling, with a node that has drifted
// from it. The stage builds its node through the same build the publish command
// takes (policyNodeForPublish), so a refusal in that build would stop `fugaro
// update` whole, before the Terraform apply, and leave the operator editing the
// file by hand — the one step an update must never need (the HARD RULE).
//
// What the stage writes is the config's own node, the mount included: taking
// the entry off the file here would delete a credential from per-repository job
// configs the operator may need it on (D473), which is a rewrite of their
// decision and no stage's to make. The publish command and the deployer are
// where the entry is refused.
//
// The budget below is the node's own and the file's is the fixture's 5, which
// is the drift that takes this run through the publish half
// (policyConfigDrift → publishPlanFor) rather than through the migration chain
// alone — the half the reviewer found uncovered.
func TestUpdateConvergesALocalConfigThatMountsTheBitbucketToken(t *testing.T) {
	fakeTerminal(t) // a changed or newly derived member needs a terminal (D4845)
	f := newProjectFixture(t, bitbucketTokenConfig)
	node := v3Node(v3NodeMountingTheBitbucketToken())
	node["budget"] = map[string]any{"mode": "enforce", "per_run_usd": 9}
	f.db.Set(projectpolicy.PathShared(), node)
	h := newMigrationRig(t, f, &initOptions{})

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the update refused a local config whose profile mounts %s, the installation the ruling left in the field: %v\n%s", config.BitbucketSecret, err, out)
	}
	p := publishedPolicy(t, f)
	if p.Budget.PerRunUSD != 5 {
		t.Errorf("the node's budget is %v, want the file's 5: the stage did not reach the publish half, so this test pins nothing about it\n%s", p.Budget.PerRunUSD, out)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Errorf("the node is version %d, want %d", got, projectpolicy.Version)
	}
	if _, ok := p.Profiles[projectpolicy.DefaultProfileName]; !ok {
		t.Fatalf("profiles = %v, want the config's own", p.ProfileNames())
	}
}

// TestUpdateFirstPublishesALocalConfigThatMountsTheBitbucketToken is the same
// convergence at the other door into the publish half: a project that has never
// published a node and whose config states a member only the node can carry
// (firstPolicyPublish). The write there is the node the same build makes, so a
// refusal in the build stops an installation that has nothing published at all
// from ever publishing, with the same hand edit demanded of the operator.
func TestUpdateFirstPublishesALocalConfigThatMountsTheBitbucketToken(t *testing.T) {
	f := newProjectFixture(t, catalogConfigYAML+bitbucketTokenConfig)
	h := newMigrationRig(t, f, &initOptions{})
	fakeTerminal(t)
	h.cmd.SetIn(strings.NewReader("aurora\n"))

	out, err := h.apply(t, false)
	if err != nil {
		t.Fatalf("the first publish refused a local config whose profile mounts %s: %v\n%s", config.BitbucketSecret, err, out)
	}
	p := publishedPolicy(t, f)
	if p.ImageCatalog == nil {
		t.Fatalf("the node carries no catalog, so this run never reached the first publish:\n%s", out)
	}
	if _, ok := p.Profiles[projectpolicy.DefaultProfileName]; !ok {
		t.Fatalf("profiles = %v, want the config's own", p.ProfileNames())
	}
}

// TestUpdateMigrationCarriesBitbucketAPIRoots: the owner's API-root allow-list
// is the other member a publish copies into the node rather than derives, and
// the run reads it there — so a migrated node has to carry it, and the diff has
// to say where it came from. A node that states its own list keeps it: that
// list is the node's, and this machine's config is not its to replace.
func TestUpdateMigrationCarriesBitbucketAPIRoots(t *testing.T) {
	fakeTerminal(t) // a changed or newly derived member needs a terminal (D4845)
	const roots = "bitbucket_api_roots: [https://api.bitbucket.example/2.0]\n"
	f := newProjectFixture(t, roots)
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	h := newMigrationRig(t, f, &initOptions{})

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := []string{"https://api.bitbucket.example/2.0"}
	if got := publishedPolicy(t, f).BitbucketAPIRoots; !slices.Equal(got, want) {
		t.Errorf("bitbucket_api_roots = %v, want %v: the run sends the project's Bitbucket token to these roots, and the node is where it reads them", got, want)
	}
	if !strings.Contains(out, "derived from the project's local config, as a publish derives them: ") || !strings.Contains(out, bitbucketAPIRootsKey) {
		t.Errorf("the diff does not say the local config supplied the allow-list:\n%s", out)
	}

	node := v3Node(nil)
	node[bitbucketAPIRootsKey] = []string{"https://api.bitbucket.other/2.0"}
	f = newProjectFixture(t, roots)
	f.db.Set(projectpolicy.PathShared(), node)
	h = newMigrationRig(t, f, &initOptions{})
	if out, err := h.apply(t, true); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := publishedPolicy(t, f).BitbucketAPIRoots; !slices.Equal(got, []string{"https://api.bitbucket.other/2.0"}) {
		t.Errorf("bitbucket_api_roots = %v: the migration replaced the node's own list with this machine's config", got)
	}
}

func TestUpdateMigrationKeepsHandEditedAllowListWhileDeriving(t *testing.T) {
	fakeTerminal(t) // a changed or newly derived member needs a terminal (D4845)
	f := newProjectFixture(t, bitbucketTokenConfig)
	node := v3Node(v3NodeMountingTheBitbucketToken())
	node["allow_repos"] = []string{"github/acme/app", "github/acme/un-enrolled-on-purpose"}
	f.db.Set(projectpolicy.PathShared(), node)
	h := newMigrationRig(t, f, &initOptions{})

	if out, err := h.apply(t, true); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if p.BitbucketToken == nil {
		t.Fatal("the derived block is not in the migrated node")
	}
	if !slices.Contains(p.AllowRepos, "github/acme/un-enrolled-on-purpose") {
		t.Errorf("deriving the block rewrote the owner's allow-list: %v", p.AllowRepos)
	}
}

// TestUpdateMigrationKeepsAHandEditedCrashReportSwitch: the key the migration
// carries into a node is the owner's opt-out (D731, D738), and a node that
// already states it states the owner's answer. Carrying the publish's default
// over a written `false` would re-enable crash reports the first time the
// migration ran — the same way a derived allow-list must not overwrite the
// owner's list. The key's absence is what the carry fills; its presence,
// whatever the value, is the owner's and is left alone.
func TestUpdateMigrationKeepsAHandEditedCrashReportSwitch(t *testing.T) {
	f := newProjectFixture(t, bitbucketTokenConfig)
	node := v3Node(v3NodeMountingTheBitbucketToken())
	node[projectpolicy.MobileCrashReportsKey] = false
	f.db.Set(projectpolicy.PathShared(), node)
	h := newMigrationRig(t, f, &initOptions{})

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if p.MobileCrashReports == nil {
		t.Fatalf("the migrated node carries no %s key:\n%s", projectpolicy.MobileCrashReportsKey, out)
	}
	if *p.MobileCrashReports {
		t.Errorf("the migration rewrote the owner's %s: false to true, which sends crash reports against D731's opt-out", projectpolicy.MobileCrashReportsKey)
	}
}

// TestUpdateMigrationDerivesTheBlockWhenNoProfileMountsTheToken: the block a
// publish derives is not a statement about a profile mounting the token — a
// proxied per-repository job holds no credential at all and reads the block as
// its whole admission — so a node with no profile mounting it still has to come
// out of the migration carrying it. Without the derivation the node migrates
// cleanly and the project's Bitbucket runs fail closed afterwards.
func TestUpdateMigrationDerivesTheBlockWhenNoProfileMountsTheToken(t *testing.T) {
	fakeTerminal(t) // a changed or newly derived member needs a terminal (D4845)
	f := newProjectFixture(t, bitbucketTokenWithoutAProfile)
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	h := newMigrationRig(t, f, &initOptions{})

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	p := publishedPolicy(t, f)
	if p.BitbucketToken == nil {
		t.Fatalf("the migrated node carries no bitbucket_token block, and this config derives one:\n%s", out)
	}
	if want := []string{"bitbucket/workspace-a/api-*", "bitbucket/workspace-a/repo-a"}; !slices.Equal(p.BitbucketToken.AllowRepos, want) {
		t.Errorf("bitbucket_token.allow_repos = %v, want %v", p.BitbucketToken.AllowRepos, want)
	}
}

// bitbucketTokenTheNodeCannotRead is a local config the loader accepts and the
// policy's own reader does not: config's allow_data_to rules cap neither the
// length of an entry nor a segment of it, while a policy's allow_repos entry is
// held to projectpolicy.MaxPatternLen — and the derivation is where the second
// rule is applied (DeriveBitbucketTokenFor), which is the sentence a publish
// refuses this config with. The migration reads its config through the same
// function, so it is the fixture for "the two doors refuse one config the same
// way".
var bitbucketTokenTheNodeCannotRead = "project_secrets:\n  bitbucket-token: { allow_data_to: [workspace-a/" +
	strings.Repeat("r", projectpolicy.MaxPatternLen) + "] }\n"

// TestUpdateMigrationRefusesWhenBitbucketDerivationFails: the block this stage
// patches into the node is derived from the local config, and a config the
// derivation refuses is one a publish refuses too — the entry would become an
// allow_repos pattern the node's own decoder rejects. A migration that carried
// on would write the node without the block, which is the state a proxied
// run's whole admission is missing from: so the derivation's error is the
// write's refusal, whether or not Migrate had one of its own.
func TestUpdateMigrationRefusesWhenBitbucketDerivationFails(t *testing.T) {
	f := newProjectFixture(t, bitbucketTokenTheNodeCannotRead)
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	h := newMigrationRig(t, f, &initOptions{})

	err := h.check()
	if err == nil {
		t.Fatal("a config whose Bitbucket block cannot be derived was accepted: the node migrates without the block a publish would write")
	}
	for _, want := range []string{"project_secrets.bitbucket-token.allow_data_to", "would publish the policy entry"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if got := nodeVersionOn(t, f.db); got != 3 {
		t.Errorf("the node moved to version %d on a refusal", got)
	}
	if out, err := h.apply(t, true); err == nil {
		t.Errorf("the migration wrote a node the derivation could not complete:\n%s", out)
	}

	// The parity the refusal claims: a publish of the same config is refused
	// with the derivation's own sentence, so the operator reads one answer
	// about one config whichever door they came through.
	f2 := newProjectFixture(t, bitbucketTokenTheNodeCannotRead)
	_, _, perr := execute(t, "project", "policy", "publish")
	if perr == nil {
		t.Fatal("a publish of this config was allowed, so the migration's refusal is not the parity it claims")
	}
	if !strings.Contains(perr.Error(), "would publish the policy entry") {
		t.Errorf("the publish refuses with different words: %v", perr)
	}
	if v := f2.db.Value(projectpolicy.PathShared()); v != nil {
		t.Errorf("the publish wrote a node anyway: %v", v)
	}
}

// TestUpdateMigrationWithoutABitbucketCredentialDerivesNothing: a config that
// states no Bitbucket credential has nothing to derive from, so the migrated
// node carries no API-root list and the diff claims none. The block itself is
// derived from the inventory's Bitbucket repositories whatever the config says
// about a credential (D3911).
func TestUpdateMigrationWithoutABitbucketCredentialDerivesNothing(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	h := newMigrationRig(t, f, &initOptions{})

	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, bitbucketAPIRootsKey) {
		t.Errorf("the diff claims a derivation this config has nothing to derive from:\n%s", out)
	}
	raw, err := json.Marshal(f.db.Value(projectpolicy.PathShared()))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{bitbucketAPIRootsKey} {
		if _, found, _ := jsonMember(raw, key); found {
			t.Errorf("the migrated node carries %s, and this project's local config states none", key)
		}
	}
}

// currentPolicyNode is a node at the version this Fugaro writes: the state of
// every installation that already ran a fugaro update of this release.
func currentPolicyNode() map[string]any {
	return map[string]any{
		"version":                           projectpolicy.Version,
		"budget":                            map[string]any{"mode": "enforce", "per_run_usd": 5},
		"mobile":                            defaultMobileNode(),
		projectpolicy.MobileCrashReportsKey: projectpolicy.DefaultMobileCrashReports,
		"accounts":                          fixtureSentinelAccounts(),
		"providers":                         fixtureProviders(),
		"bitbucket_token":                   map[string]any{"allow_repos": []string{"bitbucket/acme/other"}, "proxy": true},
	}
}

// fixtureProviders is projectProvidersYAML as a publish writes it on the node.
func fixtureProviders() map[string]any {
	return map[string]any{"openrouter": map[string]any{
		"kind": "anthropic-compat", "base_url": "https://openrouter.ai/api/v1", "auth": "bearer",
		"secret": "openrouter-key", "models": []string{"deepseek/*"}, "require_zdr": false, "price_policy": "highest", "allow_data_to": []string{"*"},
	}}
}

// fixtureSentinelAccounts is the accounts block every node this release
// publishes for the fixture's own config: the account axis's two non-account
// values, each reaching every repository the project enrolls (D3804, which
// reads no profile and no repos entry). A hand-built node that states no
// accounts is one no release since this one would publish, and the policy stage
// reads the difference as drift and publishes over it.
func fixtureSentinelAccounts() map[string]any {
	both := []string{"bitbucket/acme/other", "github/acme/app"}
	return map[string]any{
		config.AnthropicKeyAccount: map[string]any{"allow_repos": both},
		config.ProviderKeyAccount:  map[string]any{"allow_repos": both},
	}
}

// currentPolicyNodeServing is currentPolicyNode as a project the credentials
// service really serves: a node whose budget publishes an allow-list, which is
// R12's third condition and, from KS13, a condition of the switch itself
// (credentialsBundleServes). The service pins every accepted call to that list
// and refuses under none (F32), so a project publishing none is served no
// routed call at all and every repository under it keeps its mounts — a world
// the flips' own tests would read no flip in.
func currentPolicyNodeServing() map[string]any {
	node := currentPolicyNode()
	node["budget"] = map[string]any{
		"mode": "enforce", "per_run_usd": 5,
		"allowed_models": []string{"claude-sonnet-5-5"},
	}
	return node
}

// TestUpdateCurrentNodeWithUnderivableBitbucketDoesNotFail: a node already at
// this version is not migrated, so nothing is derived for it either, and the
// config's own refusal (an allow_data_to entry the policy's reader rejects,
// which is what stops a publish) has nothing to refuse here. Before this, the
// derivation ran for every node and its error failed the policy stage of every
// fugaro update of an installation whose node was current.
func TestUpdateCurrentNodeWithUnderivableBitbucketDoesNotFail(t *testing.T) {
	f := newProjectFixture(t, bitbucketTokenTheNodeCannotRead)
	f.db.Set(projectpolicy.PathShared(), currentPolicyNode())
	h := newMigrationRig(t, f, &initOptions{})

	if err := h.check(); err != nil {
		t.Fatalf("a node already at version %d failed the check over a config only a publish would refuse: %v", projectpolicy.Version, err)
	}
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("a node already at version %d was not left alone: %v\n%s", projectpolicy.Version, err, out)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Errorf("the node's version is %d, want %d", got, projectpolicy.Version)
	}
}

// TestUpdateMigrationRefusedOnOldRulesMarker: the write is the publisher's, so
// it holds the publisher's gate — a node written under rules that predate the
// policy model is a policy no run reads, and the migration refuses it with the
// publisher's own sentence rather than writing it. The node is left exactly as
// it was: the refusal is before the diff and the confirmation, so nobody
// confirms a document they do not get.
func TestUpdateMigrationRefusedOnOldRulesMarker(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	f.db.Set(projectpolicy.PathRulesMarker(), nil) // the rules a deploy that never ran left: no marker
	h := newMigrationRig(t, f, &initOptions{})

	err := h.check()
	if err == nil {
		t.Fatal("a policy node was migrated under rules that carry no policy marker: every run of the project would read a policy its rules cannot serve")
	}
	for _, want := range []string{"predate the policy model", "fugaro update"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	// And the move it names is the plain door: `fugaro update`'s rules stage
	// deploys this binary's generation over rules whose marker is absent, in the
	// same run as the migration, so sending the operator to --firebase-project
	// (the door that adopts a Firebase project) would be a command they need not
	// run (init_rules_stage.go).
	if strings.Contains(err.Error(), "--firebase-project") {
		t.Errorf("the refusal still sends the operator to --firebase-project, which fugaro update no longer needs: %v", err)
	}
	if out, err := h.apply(t, true); err == nil {
		t.Errorf("the migration wrote the node anyway:\n%s", out)
	}
	if got := nodeVersionOn(t, f.db); got != 3 {
		t.Errorf("the node moved to version %d on a refusal", got)
	}
}

// TestUpdateLeavesACurrentNodeAloneWhateverTheRulesAre: the gate is the
// migration's, not the stage's: a node already at this version is not written,
// so an installation whose rules are older than the policy model still
// converges (its rules are what fugaro update --firebase-project and doctor's
// policy-rules-skew are about, and neither is this stage's to fix).
func TestUpdateLeavesACurrentNodeAloneWhateverTheRulesAre(t *testing.T) {
	f := newProjectFixture(t, "")
	node := currentPolicyNode()
	node[bitbucketTokenKey] = map[string]any{"allow_repos": []string{"bitbucket/acme/other"}, "proxy": true}
	f.db.Set(projectpolicy.PathShared(), node)
	f.db.Set(projectpolicy.PathRulesMarker(), nil)
	h := newMigrationRig(t, f, &initOptions{})

	if err := h.check(); err != nil {
		t.Fatalf("a node already at this version was refused over the deployed rules: %v", err)
	}
	if out, err := h.apply(t, true); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Errorf("the node's version is %d, want %d", got, projectpolicy.Version)
	}
}

// TestUpdatePolicyMigrationRewritesAnOffModeInPlace is AB8a's Red step at the
// door that runs it: before the same-version step, `fugaro update` read a node
// already at this version, found no version to walk and wrote nothing, so the
// published node still said the word the vocabulary dropped and every run of
// the project was refused by a reader that no longer knows it (F22). The step
// runs at the version rather than across two, so the node's own number does not
// move (R4, D3025), and what the operator reads is the one line that says what
// was rewritten rather than a version move that is not there.
//
// The local config's own mode is the rows here. `observe` is the file that
// states the mode the step writes, so the diff the migration produces is the
// whole of this run's work; the word is the file this stage must still converge
// over — the population the step exists for, whose local config is AB8b's to
// rewrite — and a row that only had the first spelling hid a node the publish
// half put the word back into, with the update failing on a policy it had just
// written.
//
// The word's third row is the same file with one other member the node does not
// carry (a ceiling the config has moved since that publish), which is what makes
// this stage's publish half run at all: the mode is no drift of its own (the
// file's word asks for the mode the step writes), so a node whose every other
// member agrees is left alone — and it is the publish half, not the migration,
// that builds the node from the file and could put the word back into it.
func TestUpdatePolicyMigrationRewritesAnOffModeInPlace(t *testing.T) {
	for _, tc := range []struct {
		name, fileMode string
		nodeCeiling    float64
	}{
		{name: policy.ModeObserve, fileMode: policy.ModeObserve, nodeCeiling: 5},
		{name: "off", fileMode: "off", nodeCeiling: 5},
		{name: "off" + " with a member the publish half writes", fileMode: "off", nodeCeiling: 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newProjectFixture(t, "")
			setConfig(t, f, func(s string) string {
				return strings.Replace(s, "budget: { mode: enforce,", "budget: { mode: "+tc.fileMode+",", 1)
			})
			node := currentPolicyNode()
			node["budget"] = map[string]any{"mode": "off", "per_run_usd": tc.nodeCeiling}
			f.db.Set(projectpolicy.PathShared(), node)
			h := newMigrationRig(t, f, &initOptions{})

			st, err := h.s.Check(context.Background())
			if err != nil {
				t.Fatalf("a node that says the word was refused by the check: %v", err)
			}
			if st.State != initflow.Todo {
				t.Errorf("the check reports %q (%s), want the step as a todo", st.State, st.Detail)
			}
			if !strings.Contains(st.Detail, "rewrites it in place") {
				t.Errorf("the check line does not say what this run does: %s", st.Detail)
			}
			if strings.Contains(st.Detail, "writes version") {
				t.Errorf("the check line words the step as a version move the node does not make: %s", st.Detail)
			}

			out, err := h.apply(t, true)
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
				t.Fatalf("the node is version %d after the step, want %d: the step runs at the version and does not bump it (R4, D3025)", got, projectpolicy.Version)
			}
			if p := publishedPolicy(t, f); p.Budget.Mode != policy.ModeObserve || p.Budget.PerRunUSD != 5 {
				t.Errorf("the published node's budget is %+v, want the mode the step writes and the ceiling the file states", p.Budget)
			}
			if !strings.Contains(out, fmt.Sprintf("rewritten in place at version %d", projectpolicy.Version)) {
				t.Errorf("the diff does not say the node was rewritten at its own version:\n%s", out)
			}
			// The step's own line, and not a version move: the numbers a walk
			// reports would say the node went from a version to itself.
			if !strings.Contains(out, fmt.Sprintf("the budget mode: %s -> %s", "off", policy.ModeObserve)) {
				t.Errorf("the diff does not say what the mode became, in the step's own words:\n%s", out)
			}
			if strings.Contains(out, fmt.Sprintf("%d to %d:", projectpolicy.Version, projectpolicy.Version)) {
				t.Errorf("the diff words the step as a version move the node does not make:\n%s", out)
			}
			// The update converged: the node it wrote is the one this reader
			// serves, so the verification of the write has nothing to refuse —
			// the state a file that says the word used to break by having the
			// publish half copy it back over the step's own answer.
			if err := h.s.Verify(context.Background()); err != nil {
				t.Errorf("the update cannot verify the node it wrote: %v", err)
			}
			// A second update leaves the node where the first one put it: the
			// step is a fixed point, which is what keeps the one command the
			// upgrade is from rewriting a converged node on every run of it.
			h2 := newMigrationRig(t, f, &initOptions{})
			out2, err := h2.apply(t, true)
			if err != nil {
				t.Fatalf("%v\n%s", err, out2)
			}
			if strings.Contains(out2, "rewritten in place") {
				t.Errorf("a second update rewrote the node again:\n%s", out2)
			}
			if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
				t.Errorf("the node is version %d after a second update, want %d", got, projectpolicy.Version)
			}
			if p := publishedPolicy(t, f); p.Budget.Mode != policy.ModeObserve {
				t.Errorf("the node's mode is %q after a second update, want %q", p.Budget.Mode, policy.ModeObserve)
			}
		})
	}
}

func TestUpdatePolicyMigrationRefusesOverUnknownFields(t *testing.T) {
	f := newProjectFixture(t, "")
	node := v3Node(nil)
	node["future_key"] = true
	f.db.Set(projectpolicy.PathShared(), node)
	h := newMigrationRig(t, f, &initOptions{})

	out, err := h.apply(t, true)
	if err == nil {
		t.Fatalf("a node carrying a key this Fugaro does not know was written over:\n%s", out)
	}
	for _, want := range []string{"1 key(s) this Fugaro does not know", "brew upgrade dimipaun/tap/fugaro", "update again"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal lacks %q: %v", want, err)
		}
	}
	assertNamesTheBinaryUpgrade(t, err.Error())
	if strings.Contains(err.Error(), "true") {
		t.Errorf("the refusal prints a value out of the node: %v", err)
	}
	if got := nodeVersionOn(t, f.db); got != 3 {
		t.Errorf("the node moved to version %d", got)
	}
}

func TestPolicyPublishRefusesOverUnknownFields(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), map[string]any{
		"version": projectpolicy.Version, "budget": map[string]any{"mode": "enforce", "per_run_usd": 5},
		"allow_repos": []string{"github/acme/app"}, "future_key": true,
	})
	_, _, err := execute(t, "project", "policy", "publish")
	if err == nil {
		t.Fatal("the publish went ahead over a node carrying a key it does not know")
	}
	for _, want := range []string{"1 key(s) this Fugaro does not know", "publishing would drop them", "brew upgrade dimipaun/tap/fugaro", "fugaro update"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal lacks %q: %v", want, err)
		}
	}
	assertNamesTheBinaryUpgrade(t, err.Error())
}

// TestThePolicyQuestionIsTheFourthStep: the read-only mode of the one command
// asks about the node last, after the plugin, the checkout's own cloud half and
// the rules, and what it asks there is the check and not the stage — the node
// is in the project's Realtime Database and not in the checkout, so the whole
// answer the mode can give is that it cannot tell (update_check.go's
// policyCheck; TestUpdateCheckReportsEveryStep pins the line it prints).
func TestThePolicyQuestionIsTheFourthStep(t *testing.T) {
	names := make([]string, len(checkSteps))
	for i, s := range checkSteps {
		names[i] = s.name
	}
	if want := []string{"plugin", "cloud", "rules", "policy"}; !slices.Equal(names, want) {
		t.Fatalf("the steps are %v, want %v", names, want)
	}
	if got := reflect.ValueOf(checkSteps[3].run).Pointer(); got != reflect.ValueOf(policyCheck).Pointer() {
		t.Error("the policy step is registered under some other function")
	}
}

// TestPolicyCheckMakesNoCloudCall: fugaro update --check's own description, the
// door's help and the skill all promise it makes no cloud call and needs no
// credentials. The published node is not in the checkout — it is in the
// project's Realtime Database — so the check says it cannot tell instead of
// reading it. The read is denied on the fake for the length of this test and
// the stage's own check is run under the same denial, so the skip above is a
// skip and not a denial that failed quietly.
func TestPolicyCheckMakesNoCloudCall(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), v3Node(nil))
	f.db.DenyRead(projectpolicy.PathShared())
	out := &syncBuf{}
	cmd := NewRootCmd()
	cmd.SetOut(out)
	u := &stepCtx{cmd: cmd, w: out, loc: pluginwire.Location{Root: f.dir}}

	r := policyCheck(context.Background(), u)
	if r.state != stepSkipped {
		t.Fatalf("the step is %s, want skipped: %s", r.state, r.reason)
	}
	if !strings.Contains(out.String(), "makes no cloud call") || !strings.Contains(out.String(), "cannot tell") {
		t.Errorf("--check does not say it cannot tell:\n%s", out.String())
	}
	if got := nodeVersionOn(t, f.db); got != 3 {
		t.Errorf("the node moved to version %d under --check", got)
	}
	// The denial is real, and the stage says which read it stopped. The
	// ownership gate asks the database before the node does
	// (budgetDBUnadopted), and the fake denies every read that touches the
	// denied path — the root among them — so the read the stage reports is the
	// gate's. A database that cannot be read is a SKIP there and not a run
	// error, exactly as it is for the rules stage: the sentence names the read
	// that failed, which is what this assertion is for. What it must not be is
	// silence, which is what a denial the fake answered anyway would leave.
	st, err := newMigrationRig(t, f, &initOptions{}).s.Check(context.Background())
	switch {
	case err != nil:
		t.Fatalf("the denied read failed the run: %v", err)
	case st.State != initflow.Skipped:
		t.Fatalf("the denied read went through, so the skip above proves nothing: %s / %s", st.State, st.Detail)
	case !strings.Contains(st.Detail, "Permission denied"):
		t.Fatalf("the skip does not name the read that was denied: %s", st.Detail)
	}
}

// TestPolicyWriteAsksNoTypedNameOfAPersonOnAManagedProject: the owner's ruling
// of 2026-11-06, no typed prompt for a person at a real terminal on a managed
// project, and T7's extension of it to every session nothing stands in the
// write's way for. The tail is driven directly with admitted false (the gate
// did not stand in for the confirmation) and nothing on stdin: a person on a
// managed project proceeds on a note, and so does a person on a project that is
// not managed — nothing is typed in either — while a coding agent's session is
// refused, a run nobody is at writes on the same one line (the owner's ruling
// of 2026-12-18), and a run whose owner asked for the prompts back (--ask) is
// asked the step's own question again.
func TestPolicyWriteAsksNoTypedNameOfAPersonOnAManagedProject(t *testing.T) {
	run := func(t *testing.T, managed, terminal, ask bool, marker string) (*migrationRig, *projectFixture, error) {
		t.Helper()
		f := newProjectFixture(t, "")
		f.db.Set(projectpolicy.PathShared(), derivedV3Node(nil))
		h := newMigrationRig(t, f, &initOptions{ask: ask})
		if ask {
			// The flag is what the sanctioned question reads, and --ask is only
			// ever in the options because it was passed (init_confirm_test).
			h.cmd.Flags().Bool("ask", true, "")
		}
		if terminal {
			fakeTerminal(t)
		} else {
			noTerminal(t)
		}
		if marker != "" {
			t.Setenv(marker, "1")
		}
		h.cmd.SetIn(strings.NewReader(""))
		m, _, err := h.s.plan(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return h, f, policyMigrationConfirm(context.Background(), h.cmd, m, false, h.out, false, managed, false, h.s.e.r.conditions(), inflightAsk)
	}
	// refused is the two sessions that can answer neither by being there nor by
	// --yes: the run is stopped without a line being read, and the node does
	// not move.
	refused := func(t *testing.T, why string, managed, terminal, ask bool, marker string) {
		t.Helper()
		h, f, err := run(t, managed, terminal, ask, marker)
		if err == nil {
			t.Fatalf("%s confirmed the write:\n%s", why, h.out)
		}
		if strings.Contains(h.out.String(), "⚠ CONFIRM") {
			t.Errorf("%s was shown a banner for a write it cannot confirm:\n%s", why, h.out)
		}
		if strings.Contains(h.out.String(), "[y/N]") {
			t.Errorf("%s was asked a question it cannot answer:\n%s", why, h.out)
		}
		if got := nodeVersionOn(t, f.db); got != 3 {
			t.Errorf("%s moved the node to version %d without a confirmation", why, got)
		}
	}
	t.Run("a person on a managed project", func(t *testing.T) {
		h, f, err := run(t, true, true, false, "")
		if err != nil {
			t.Fatalf("a person on a managed project was asked to confirm: %v\n%s", err, h.out)
		}
		if strings.Contains(h.out.String(), "⚠ CONFIRM (project aurora)") {
			t.Errorf("a person on a managed project was asked to type the project's name:\n%s", h.out)
		}
		if !strings.Contains(h.out.String(), "note: this rewrites the published policy node") {
			t.Errorf("the note is missing:\n%s", h.out)
		}
		if got := nodeVersionOn(t, f.db); got == 3 {
			t.Errorf("the node was not written (version %d)", got)
		}
	})
	t.Run("an unmanaged project", func(t *testing.T) {
		// The same person, on a project the marks did not answer "managed" for:
		// the line above the diff is the whole of what stands in for the typed
		// name — which is the half of the ruling T7 is.
		h, f, err := run(t, false, true, false, "")
		if err != nil {
			t.Fatalf("a person on a project that is not managed was refused: %v\n%s", err, h.out)
		}
		if !strings.Contains(h.out.String(), "note: this rewrites the published policy node") {
			t.Errorf("the write was not noted:\n%s", h.out)
		}
		if strings.Contains(h.out.String(), "Type ") {
			t.Errorf("a project that is not managed was asked to type something:\n%s", h.out)
		}
		if got := nodeVersionOn(t, f.db); got == 3 {
			t.Errorf("the node was not written (version %d)", got)
		}
	})
	t.Run("an unmanaged project whose owner passed --ask", func(t *testing.T) {
		// The flag's own rule, read at this door too (restoreAsk): --ask puts
		// back the question a managed project's gate replaces, and a project
		// whose marks did not answer "managed" has none to put back — so it is
		// the no-op its help describes, and the person at the terminal is the
		// confirmation exactly as they are without it. Before this read, the
		// flag asked here while the run's every other step asked nothing.
		h, f, err := run(t, false, true, true, "")
		if err != nil {
			t.Fatalf("--ask in a project that is not managed refused the write: %v\n%s", err, h.out)
		}
		if strings.Contains(h.out.String(), "[y/N]") {
			t.Errorf("--ask asked a question it has nothing to put back:\n%s", h.out)
		}
		if got := nodeVersionOn(t, f.db); got == 3 {
			t.Errorf("the node was not written (version %d)", got)
		}
	})
	t.Run("a coding agent's session on a managed project", func(t *testing.T) {
		refused(t, "a coding agent's session", true, true, false, "CLAUDECODE")
	})
	t.Run("a coding agent's session with no terminal", func(t *testing.T) {
		refused(t, "a coding agent's session with no terminal", true, false, false, "CLAUDECODE")
	})
	t.Run("a managed project with no terminal", func(t *testing.T) {
		// Nobody at the session (cron, a pipe) and no marker: the rewrite
		// widens nothing, so it is written with one line (the owner's ruling
		// of 2026-12-18) and reads nothing.
		h, f, err := run(t, true, false, false, "")
		if err != nil {
			t.Fatalf("a managed project with nobody at the session was refused: %v\n%s", err, h.out)
		}
		if strings.Contains(h.out.String(), "⚠ CONFIRM") || !strings.Contains(h.out.String(), "note: this rewrites the published policy node") {
			t.Errorf("the write is not one plain line:\n%s", h.out)
		}
		if got := nodeVersionOn(t, f.db); got == 3 {
			t.Errorf("the node was not written (version %d)", got)
		}
	})
	t.Run("a managed project whose owner asked for the prompts back", func(t *testing.T) {
		// The prompt comes back as this step's own question, and it is answered
		// here: nothing on the input is a no, which is the refusal — and the
		// write waits for a y, which the subtest after this one gives it.
		h, f, err := run(t, true, true, true, "")
		if err == nil {
			t.Fatalf("an empty answer confirmed the write:\n%s", h.out)
		}
		if !strings.Contains(h.out.String(), "[y/N]") {
			t.Errorf("--ask did not put the step's question back:\n%s", h.out)
		}
		if strings.Contains(h.out.String(), "Type ") {
			t.Errorf("--ask restored the typed name instead of the step's own question:\n%s", h.out)
		}
		if got := nodeVersionOn(t, f.db); got != 3 {
			t.Errorf("the node moved to version %d on an unanswered question", got)
		}
	})
	t.Run("a managed project whose owner answered the question", func(t *testing.T) {
		f := newProjectFixture(t, "")
		f.db.Set(projectpolicy.PathShared(), derivedV3Node(nil))
		h := newMigrationRig(t, f, &initOptions{ask: true})
		h.cmd.Flags().Bool("ask", true, "")
		fakeTerminal(t)
		h.cmd.SetIn(strings.NewReader("y\n"))
		m, _, err := h.s.plan(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if err := policyMigrationConfirm(context.Background(), h.cmd, m, false, h.out, false, true, false, h.s.e.r.conditions(), inflightAsk); err != nil {
			t.Fatalf("--ask with a y did not confirm the write: %v\n%s", err, h.out)
		}
		if got := nodeVersionOn(t, f.db); got == 3 {
			t.Errorf("the node was not written (version %d)", got)
		}
	})
	// A project's FIRST node is the note's case too, and the one no other
	// subtest here reaches: they all drive a node that is already published.
	// The write replaces nothing and deletes nothing, its document is entirely
	// the person's own local config, and the diff above the note is the first
	// publish's own — every member the node is created with, named against the
	// empty document it is created from. The first publish that does keep a
	// warning of its own is the empty allow-list one, which the subtest after
	// this one pins.
	t.Run("a managed project with no node to publish yet", func(t *testing.T) {
		h, f := firstPublishRig(t, "", true)
		out := h.out.String()
		if strings.Contains(out, "⚠ CONFIRM (project aurora)") {
			t.Errorf("a managed project's first node was asked for by name:\n%s", out)
		}
		if !strings.Contains(out, "note: this writes the project's first published policy node") {
			t.Errorf("the note does not say the node is the project's first:\n%s", out)
		}
		if v := f.db.Value(projectpolicy.PathShared()); v == nil {
			t.Errorf("the first node was not written:\n%s", out)
		}
	})
	// The empty allow-list first publish is the one write of that case that
	// says the consequence before it: the node it writes admits no repository,
	// so from the moment it lands every run of the project stops before it
	// starts. Nothing is typed under the warning any more (T7): the publisher's
	// own sentence is printed, and the write goes ahead — --ask is the flag
	// that would put the question back.
	t.Run("a managed project with no node and no repository listed", func(t *testing.T) {
		h, f := firstPublishRig(t, "no-repos", true)
		if !strings.Contains(h.out.String(), "⚠ the published policy admits no repository") {
			t.Errorf("a node that admits nothing was written without the warning:\n%s", h.out)
		}
		if !strings.Contains(h.out.String(), "every run stops before it starts") {
			t.Errorf("the warning does not say the consequence:\n%s", h.out)
		}
		if f.db.Value(projectpolicy.PathShared()) == nil {
			t.Error("the warned publish wrote no node")
		}
	})
	// The two rows the review of T7 raised: --yes says "the ordinary steps",
	// and this is the write that stops every run of the project, while
	// --non-interactive and --json say nobody is reading. Before T7 this step
	// took a typed name, and neither session could type one, so each was
	// refused — and each is refused again, at a real terminal included, or a
	// converge nobody is watching publishes a policy that admits nothing.
	for _, row := range []struct {
		name string
		o    *initOptions
	}{
		{"--yes --non-interactive", &initOptions{yes: true, nonInteractive: true}},
		{"--yes --json", &initOptions{yes: true, asJSON: true}},
	} {
		t.Run("a managed project with no node and no repository listed, "+row.name, func(t *testing.T) {
			h, f, err := firstPublishRigErr(t, "no-repos", true, row.o)
			if err == nil {
				t.Fatalf("%s wrote a node that admits nothing:\n%s", row.name, h.out)
			}
			for _, want := range []string{"needs a real terminal", "every run stops before it starts", "fugaro project repos add provider/owner/name"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not say %q: %v", want, err)
				}
			}
			if f.db.Value(projectpolicy.PathShared()) != nil {
				t.Errorf("%s wrote the node", row.name)
			}
		})
	}
	// The note is the person's, so a first publish reached without one is left
	// to the owner's own update.
	t.Run("a managed project with no node and nobody at the terminal", func(t *testing.T) {
		h, f := firstPublishRig(t, "", false)
		if !strings.Contains(h.out.String(), "a widening needs a terminal") {
			t.Errorf("a first node with nobody at the terminal was not left to the owner:\n%s", h.out)
		}
		if v := f.db.Value(projectpolicy.PathShared()); v != nil {
			t.Errorf("the first node was written with nobody at the terminal: %v", v)
		}
	})
}

// firstPublishRig plans the stage over a project that has never published a
// node — an image_catalog in the local config is what makes that a first
// publish rather than nothing to do — and runs the tail over it: managed, a
// person at the terminal unless terminal is false, and nothing on stdin. extra
// "no-repos" rewrites the config so the node it would write admits no
// repository, which is the first publish that warns before it writes. Its own
// error is logged: firstPublishRigErr is the same rig for the rows a refusal is
// the subject of.
func firstPublishRig(t *testing.T, extra string, terminal bool) (*migrationRig, *projectFixture) {
	t.Helper()
	h, f, err := firstPublishRigErr(t, extra, terminal, &initOptions{})
	if err != nil {
		t.Logf("the tail refused the first publish: %v", err)
	}
	return h, f
}

// firstPublishRigErr is firstPublishRig over the run's own options, with the
// tail's error handed back: the rows that are about a refusal need it, and the
// rows that write do not.
func firstPublishRigErr(t *testing.T, extra string, terminal bool, o *initOptions) (*migrationRig, *projectFixture, error) {
	t.Helper()
	f := newProjectFixture(t, catalogConfigYAML)
	if extra == "no-repos" {
		setCatalogConfigWithNoRepos(t, f)
	}
	h := newMigrationRig(t, f, o)
	if terminal {
		fakeTerminal(t)
	} else {
		noTerminal(t)
	}
	h.cmd.SetIn(strings.NewReader(""))
	m, _, err := h.s.plan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !m.firstPublish {
		t.Fatalf("the rig planned a publish of a node that is there, so this is not the first node")
	}
	return h, f, policyMigrationConfirm(context.Background(), h.cmd, m, false, h.out, false, true, false, h.s.e.r.conditions(), inflightAsk)
}

// TestPublishNeedsNoDefaultPerProviderInUse is P3's publish half: a block that
// serves two providers publishes without a default for each (that repository
// keeps its per-repository job), and one that defines both still publishes.
func TestPublishNeedsNoDefaultPerProviderInUse(t *testing.T) {
	const profiles = "profiles:\n" +
		"  standard: { provider: github, cpu: 2, memory: 4Gi, timeout_class: 6h }\n" +
		"  svc: { provider: bitbucket, cpu: 4, memory: 8Gi, timeout_class: 6h }\n"
	// P3: a block that serves Bitbucket with no Bitbucket default publishes.
	f := newProjectFixture(t, profiles)
	if out, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("publishing a block with no default for a served provider failed: %v\n%s", err, out)
	}
	if _, ok := publishedPolicy(t, f).Profiles["svc"]; !ok {
		t.Error("the published node carries no profiles.svc")
	}

	// The other half: a block that defines the default of every provider it
	// serves publishes, and the node carries both.
	defined := newProjectFixture(t, profiles+
		"  standard-bitbucket: { provider: bitbucket, cpu: 2, memory: 4Gi, timeout_class: 6h }\n")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("publishing a block that defines a default for each provider it serves failed: %v", err)
	}
	p := publishedPolicy(t, defined)
	for _, name := range []string{projectpolicy.DefaultProfileName, projectpolicy.DefaultProfileName + "-bitbucket"} {
		if _, ok := p.Profiles[name]; !ok {
			t.Errorf("the published node carries no profiles.%s: %v", name, p.ProfileNames())
		}
	}
}

// TestAReportsCommitNodeMigratesInPlaceOnceThePolicyStageRuns: the bump to
// version 10 is shape-free, so a node one version behind that already carries
// the member the bump introduces keeps its bytes and moves only its number
// (projectpolicy's shapeFreeSteps). That is the whole of what the bump buys an
// installation: `fugaro update` is the one command (the HARD RULE), and a commit
// run of the release that follows reads the designation the node carried with
// nobody publishing again.
//
// Version 9 is this release's own predecessor: no *released* binary wrote a
// version-9 node without version 10 — both are 0.26.0, uncut — so the fixture
// stands for an installation running this line's own build from before the
// change landed, which is the one state in which a node of that version can
// carry a member no publish of it writes.
func TestAReportsCommitNodeMigratesInPlaceOnceThePolicyStageRuns(t *testing.T) {
	f := newProjectFixture(t, "")
	f.db.Set(projectpolicy.PathShared(), map[string]any{
		"version":        9,
		"budget":         map[string]any{"mode": "enforce", "per_run_usd": 5},
		"allow_repos":    []string{"github/acme/app"},
		"reports_commit": map[string]any{"repo": "acme/reports", "dir": "docs/reports"},
	})
	h := newMigrationRig(t, f, &initOptions{})
	out, err := h.apply(t, true)
	if err != nil {
		t.Fatalf("the policy stage refused a version-9 node carrying the member: %v\n%s", err, out)
	}
	if got := nodeVersionOn(t, f.db); got != projectpolicy.Version {
		t.Fatalf("the node is version %d, want %d", got, projectpolicy.Version)
	}
	if !strings.Contains(out, "the version field: 9 to 10") {
		t.Errorf("the migration does not report the step it made:\n%s", out)
	}
	p := publishedPolicy(t, f)
	if got := p.ReportsCommitRepo(); got != "acme/reports" {
		t.Errorf("ReportsCommitRepo() = %q, want acme/reports: the step dropped the designation the node carried", got)
	}
	if got := p.ReportsCommitDir(); got != "docs/reports" {
		t.Errorf("ReportsCommitDir() = %q, want docs/reports", got)
	}
	// The block is the node's own bytes and not a re-encode of a value this
	// binary chose: a step that rewrote the member would be one a reader a
	// version behind could not be handed its own node for (ReadsVersion's
	// shape-free tolerance), and the whole point of the step is that it moves
	// the number alone.
	raw := nodeJSON(t, f, projectpolicy.PathShared())
	for _, want := range []string{`"reports_commit"`, `"acme/reports"`, `"docs/reports"`} {
		if !strings.Contains(raw, want) {
			t.Errorf("the migrated node does not carry %s:\n%s", want, raw)
		}
	}
}

func noNodeGradesRig(t *testing.T, local, layer string) (r *convergeRig, localPath, layerPath string) {
	t.Helper()
	r = newConvergeRig(t, nil)
	r.db.Set(projectpolicy.PathShared(), nil)
	if local != "" {
		r.appendConfig(t, local)
	}
	localPath = filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "fugaro", "projects", initProjectName+".yaml")
	layerPath, err := localcfg.ReposFile(os.Getenv, initProjectName)
	if err != nil {
		t.Fatal(err)
	}
	if layer != "" {
		if err := os.WriteFile(layerPath, []byte(layer), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	registerInstallation(t, r.initRig)
	return r, localPath, layerPath
}

func wantNoGradesAnywhere(t *testing.T, r *convergeRig, files ...string) {
	t.Helper()
	if got := nodeJSONOf(t, r); strings.Contains(got, "model_grades") {
		t.Errorf("the node carries the retired block: %s", got)
	}
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil && strings.Contains(string(b), "model_grades") {
			t.Errorf("%s still holds model_grades:\n%s", f, b)
		}
	}
}

// TestUpdateFirstPublishMigratesGradesOnly: a project with no node whose only
// node-only content is grades gets the first node, the engines and the block's
// removal in one update; the second is silent and moves no byte.
func TestUpdateFirstPublishMigratesGradesOnly(t *testing.T) {
	r, local, _ := noNodeGradesRig(t, gradesLocalYAML, "")
	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	p := convergeNode(t, r)
	wantGradeEngine(t, p.Engines, "grade-strong", "anthropic/claude-sonnet-5.5", 10)
	wantGradeEngine(t, p.Engines, "grade-strongest", "anthropic/claude-opus-5.5", 20)
	if !strings.Contains(out, "grade strong is now engine grade-strong") {
		t.Errorf("update did not say it migrated the grade:\n%s", out)
	}
	wantNoGradesAnywhere(t, r, local)
	fileBefore, nodeBefore := readFileString(t, local), nodeJSONOf(t, r)
	for i := 0; i < 3; i++ {
		again := convergeOn(t, r, nil)
		if strings.Contains(again, "grade ") || strings.Contains(again, "model_grades") {
			t.Errorf("update %d spoke of grades again:\n%s", i+2, again)
		}
		if readFileString(t, local) != fileBefore || nodeJSONOf(t, r) != nodeBefore {
			t.Fatalf("update %d changed the file or the node", i+2)
		}
	}
}

func TestUpdateFirstPublishWithNoGradesIsUnchanged(t *testing.T) {
	r, _, _ := noNodeGradesRig(t, "", "")
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	if v := r.db.Value(projectpolicy.PathShared()); v != nil {
		t.Errorf("a project with nothing node-only got a node: %v", v)
	}
}

// TestFirstPublishGradesInBothFiles: with no node the local file's grade wins a
// clash with the layer file's, and both files are marked for the tail to clean.
func TestFirstPublishGradesInBothFiles(t *testing.T) {
	dir := t.TempDir()
	local, layer := filepath.Join(dir, "c.yaml"), filepath.Join(dir, "l.yaml")
	if err := os.WriteFile(local, []byte(gradesLocalYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(layer, []byte("defaults:\n  model_grades:\n    strong:\n      model: other/layer\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	next, g, _ := migrateGradesForPublish(&localcfg.Config{}, local, layer, nil)
	if g == nil || !g.fromLocal || !g.fromLayer {
		t.Fatalf("migration = %+v, want both files marked", g)
	}
	wantGradeEngine(t, next.Engines, "grade-strong", "anthropic/claude-sonnet-5.5", 10)
	if !firstPublishCarriesGrades(next, &localcfg.Config{}) {
		t.Error("the first publish does not fire for migrated grades")
	}
}

// TestUpdateFirstPublishWithAStaleGeneration: a file that records a generation
// for a node that is gone still migrates in one update.
func TestUpdateFirstPublishWithAStaleGeneration(t *testing.T) {
	r, local, _ := noNodeGradesRig(t, "policy_generation: old-etag\n"+gradesLocalYAML, "")
	convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	wantGradeEngine(t, convergeNode(t, r).Engines, "grade-strong", "anthropic/claude-sonnet-5.5", 10)
	wantNoGradesAnywhere(t, r, local)
}

// TestUpdateFirstPublishWithAHostileGradesBlock: a block no reader can decode
// neither panics nor hangs the update, and never reaches the bucket.
func TestUpdateFirstPublishWithAHostileGradesBlock(t *testing.T) {
	r, local, _ := noNodeGradesRig(t, "model_grades: {? [x] : 1, <<: {y: 2}}\n", "")
	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "cannot be read") && len(l) > 140 {
			t.Errorf("warning over 140 characters: %q", l)
		}
	}
	if v := r.db.Value(projectpolicy.PathShared()); v != nil {
		wantNoGradesAnywhere(t, r)
	}
	_ = local
}
