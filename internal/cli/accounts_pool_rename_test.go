package cli

//fugaro:labels accounts

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

var (
	renameAnn = routing.Principal{Kind: routing.PrincipalPerson, ID: "100"}
	renameBob = routing.Principal{Kind: routing.PrincipalPerson, ID: "200"}
)

const (
	renameCredentials = "credentials:\n  - { name: a, type: claude-oauth }\n  - { name: b, type: claude-oauth }\n"
	renamePools       = "pools:\n  - name: old\n    owner: o@example.com\n    members:\n      - a   # the subscription\n  - name: spare\n    owner: o@example.com\n    members:\n      - b\n"
	renameRoutes      = "model_routing:\n  - match: \"claude-*\"\n    chain:\n      - {kind: pool, pool: old}\n      - {kind: anthropic}\n"
	renameCrafts      = "crafts:\n  senior-review:\n    access: old\n"
)

// renameNodeWith is a published node whose pool `old` stands in every place the
// document may hold it, with extra's members over it.
func renameNodeWith(extra map[string]any) map[string]any {
	n := rigDerived(v3Node(nil))
	n["version"] = projectpolicy.Version
	n["allow_repos"] = []any{"github/acme/app"}
	n["craft_credentials"] = []any{map[string]any{"name": "a", "type": "claude-oauth"}, map[string]any{"name": "b", "type": "claude-oauth"}}
	n["craft_pools"] = []any{
		map[string]any{"name": "old", "owner": "o@example.com", "allowed_users": []any{"u@example.com"}, "members": []any{"a"}},
		map[string]any{"name": "spare", "owner": "o@example.com", "members": []any{"b"}},
	}
	n["model_routing"] = map[string]any{
		"entries": []any{map[string]any{"match": "claude-*", "chain": []any{map[string]any{"kind": "pool", "pool": "old"}, map[string]any{"kind": "anthropic"}}}},
		"pools": []any{map[string]any{"name": "old", "owner": "o@example.com", "members": []any{"a"}, "rule": "round-robin",
			"principal": map[string]any{"kind": "project", "id": "aurora"}}},
	}
	n["crafts"] = map[string]any{"senior-review": map[string]any{"access": "old"}}
	for k, v := range extra {
		if v == nil {
			delete(n, k)
			continue
		}
		n[k] = v
	}
	return n
}

// renameRig is an owner's terminal with no agent marker, the file holding
// local and the node published.
func renameRig(t *testing.T, local string, node map[string]any) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	releaseBuild(t, "0.50.0")
	openEmptyPoolHold(t)
	r, db := afterWriteFixture(t)
	noAgentSession(t)
	db.Set(projectpolicy.PathShared(), node)
	// The project config's publish refuses a database URL that is not
	// Firebase's, so the file names one and requests are carried to the fake.
	base, err := url.Parse(db.URL)
	if err != nil {
		t.Fatal(err)
	}
	budgetTransport = carryToFake{base: base, rt: http.DefaultTransport}
	t.Cleanup(func() { budgetTransport = nil })
	cfg := strings.Replace(readFileString(t, r.cfg), db.URL, "https://"+initProject+"-default-rtdb.firebaseio.com", 1)
	cfg = regexp.MustCompile(`service_account: [^,}\n]*`).ReplaceAllString(cfg, "service_account: ''")
	cfg = strings.Replace(cfg, "budget: { ", "budget: { token_signer: fugaro-token-signer@"+initProject+".iam.gserviceaccount.com, ", 1)
	if err := os.WriteFile(r.cfg, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	// The package's own opener is a new memory bucket each time: the project
	// document needs one that lasts.
	opener := sharedBucketOpener
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) { return r.gcs.Bucket(t, initRunsBucket), nil }
	t.Cleanup(func() { sharedBucketOpener = opener })
	r.appendConfig(t, renameCredentials+local)
	return r, db
}

func renameFull(t *testing.T) (*initRig, *gcpfake.RTDB) {
	t.Helper()
	return renameRig(t, renamePools+renameRoutes+renameCrafts, renameNodeWith(nil))
}

func renamePool(t *testing.T, args ...string) (string, error) {
	t.Helper()
	if len(args) == 0 {
		args = []string{"old", "new"}
	}
	out, errOut, err := execute(t, append([]string{"accounts", "pool", "rename", "--shared"}, args...)...)
	return out + errOut, err
}

func renamePublished(t *testing.T, db *gcpfake.RTDB) string {
	t.Helper()
	return jsonText(db.Value(projectpolicy.PathShared()))
}

func renameDesignate(db *gcpfake.RTDB, who routing.Principal, pool string) {
	db.Set(creds.DesignationPath(who), routing.Designation{Principal: who, Project: initProjectName, Pool: pool})
}

func renameDesignation(db *gcpfake.RTDB, who routing.Principal) string {
	m, _ := db.Value(creds.DesignationPath(who)).(map[string]any)
	s, _ := m["pool"].(string)
	return s
}

// renameSlip is a claimed, live run of who.
func renameSlip(db *gcpfake.RTDB, key, run string, who routing.Principal, extra map[string]any) {
	m := map[string]any{"slug": "acme-app", "run": time.Now().UTC().Format("20060102-150405") + "-" + run, "launcher": who,
		"max_runtime": int64(time.Hour), "claim_hash": "h", "claimed": map[string]any{"account": "x", "at": time.Now()}}
	for k, v := range extra {
		m[k] = v
	}
	db.Set("creds/slips/"+key, m)
}

func TestPoolRenameRewritesRoutesAndCrafts(t *testing.T) {
	r, db := renameFull(t)
	renameDesignate(db, renameAnn, "old")
	out, err := renamePool(t)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	file := readFileString(t, r.cfg)
	for _, want := range []string{"name: new", "pool: new", "access: new", "# the subscription"} {
		if !strings.Contains(file, want) {
			t.Errorf("no %q in the file:\n%s", want, file)
		}
	}
	if strings.Contains(file, "old") || strings.Contains(renamePublished(t, db), `"old"`) {
		t.Errorf("the old name stands:\n%s\n%s", file, renamePublished(t, db))
	}
	lc, err := localcfg.Load(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	if etag := renameETag(t, db); lc.PolicyGeneration != etag {
		t.Errorf("policy_generation %q, node %q", lc.PolicyGeneration, etag)
	}
	if got := renameDesignation(db, renameAnn); got != "new" {
		t.Errorf("designation %q", got)
	}
	for _, want := range []string{"pool old is now new; designations moved: 1", "fugaro config pull", "fugaro.yaml"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q:\n%s", want, out)
		}
	}
	if doc := renameDoc(t, r); !strings.Contains(doc, "name: new") || strings.Contains(doc, "name: old") {
		t.Errorf("project config:\n%s", doc)
	}
}

func renameDoc(t *testing.T, r *initRig) string {
	t.Helper()
	data, _, err := r.gcs.Bucket(t, initRunsBucket).Read(context.Background(), infra.ProjectConfigObject)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPoolRenameKeepsWhatOnlyThePolicyHolds(t *testing.T) {
	// The file states neither owner's users, the rule, the principal nor the
	// marker of the second pool; the node holds them.
	legacy := renameNodeWith(nil)
	legacy["craft_pools"].([]any)[1] = map[string]any{"name": "spare", "legacy_open": true, "members": []any{"b"}}
	_, db := renameRig(t, renamePools+renameRoutes, legacy)
	if out, err := renamePool(t); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := renamePool(t, "spare", "other"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := renamePublished(t, db)
	for _, want := range []string{
		`{"allowed_users":["u@example.com"],"members":["a"],"name":"new","owner":"o@example.com"}`,
		`{"legacy_open":true,"members":["b"],"name":"other"}`,
		`"principal":{"id":"aurora","kind":"project"},"rule":"round-robin"`,
		`{"kind":"pool","pool":"new"}`,
		`"crafts":{"senior-review":{"access":"new"}}`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in %s", want, got)
		}
	}
}

func TestPoolRenameOfAPoolOneDocumentHolds(t *testing.T) {
	t.Run("the config alone", func(t *testing.T) {
		r, db := renameRig(t, renamePools+"  - name: local\n    members:\n      - b\n", renameNodeWith(nil))
		renameDesignate(db, renameAnn, "local")
		db.Set("creds/personal_pools/"+renameAnn.ID+"/local", map[string]any{"pool": "local"})
		renameDesignate(db, renameBob, "local")
		out, err := renamePool(t, "local", "new")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if !slices.Equal(poolMembersIn(t, r.cfg, "new"), []string{"b"}) {
			t.Error("not renamed in the file")
		}
		// The policy never held it: Ann's designation means Ann's own pool.
		if a, b := renameDesignation(db, renameAnn), renameDesignation(db, renameBob); a != "local" || b != "new" || !strings.Contains(out, "own pool local: 1") {
			t.Errorf("designations %q %q:\n%s", a, b, out)
		}
	})
	t.Run("the policy alone", func(t *testing.T) {
		_, db := renameRig(t, "", renameNodeWith(nil))
		if out, err := renamePool(t); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := renamePublished(t, db); strings.Contains(got, `"old"`) {
			t.Errorf("%s", got)
		}
	})
}

func TestPoolRenameOfAnUnknownPoolMovesNothing(t *testing.T) {
	r, db := renameFull(t)
	renameDesignate(db, renameAnn, "odl")
	before, node := readFileString(t, r.cfg), renamePublished(t, db)
	out, err := renamePool(t, "odl", "new")
	if err == nil || !strings.Contains(err.Error(), "no pool odl") {
		t.Errorf("%v\n%s", err, out)
	}
	if readFileString(t, r.cfg) != before || renamePublished(t, db) != node || renameDesignation(db, renameAnn) != "odl" {
		t.Error("something was written")
	}
}

func TestPoolRenameRefusesATakenName(t *testing.T) {
	r, db := renameRig(t, renamePools+"  - name: local\n    members:\n      - b\n",
		renameNodeWith(map[string]any{"craft_pools": []any{
			map[string]any{"name": "old", "owner": "o@example.com", "members": []any{"a"}},
			map[string]any{"name": "published", "owner": "o@example.com", "members": []any{"b"}},
		}}))
	db.Set("creds/personal_pools/100/theirs", map[string]any{"pool": "theirs"})
	before, node := readFileString(t, r.cfg), renamePublished(t, db)
	for _, to := range []string{"local", "published", "theirs", "b"} {
		if out, err := renamePool(t, "old", to); err == nil || !strings.Contains(err.Error(), "already the name") {
			t.Errorf("%s: %v\n%s", to, err, out)
		}
	}
	for _, to := range []string{"mine", "old"} {
		if out, err := renamePool(t, "old", to); err == nil {
			t.Errorf("%s: %s", to, out)
		}
	}
	if readFileString(t, r.cfg) != before || renamePublished(t, db) != node {
		t.Error("a refused rename wrote")
	}
}

func TestPoolRenameRefusesAnAgentSession(t *testing.T) {
	r, db := renameFull(t)
	t.Setenv("CLAUDECODE", "1")
	before, node := readFileString(t, r.cfg), renamePublished(t, db)
	out, err := renamePool(t)
	if err == nil || !strings.Contains(err.Error(), "agent's session") {
		t.Errorf("%v\n%s", err, out)
	}
	if readFileString(t, r.cfg) != before || renamePublished(t, db) != node {
		t.Error("a refused rename wrote")
	}
}

func TestPoolRenameRefusesAnUnpublishedMemberEdit(t *testing.T) {
	for name, members := range map[string]string{"an edit": "    members:\n      - a\n      - b\n", "a held empty pool": ""} {
		t.Run(name, func(t *testing.T) {
			r, db := renameRig(t, "pools:\n  - name: old\n    owner: o@example.com\n"+members, renameNodeWith(nil))
			before, node := readFileString(t, r.cfg), renamePublished(t, db)
			out, err := renamePool(t)
			if err == nil || !strings.Contains(err.Error(), "`fugaro update`") {
				t.Errorf("%v\n%s", err, out)
			}
			if readFileString(t, r.cfg) != before || renamePublished(t, db) != node {
				t.Error("a refused rename wrote")
			}
		})
	}
}

func TestPoolRenameRefusesWhileARunMayUseIt(t *testing.T) {
	for name, seed := range map[string]func(*gcpfake.RTDB){
		"live and named": func(db *gcpfake.RTDB) {
			renameSlip(db, "s", "ab12", renameAnn, map[string]any{"pool": "old"})
		},
		"live through a designation": func(db *gcpfake.RTDB) {
			renameDesignate(db, renameAnn, "old")
			renameSlip(db, "s", "ab12", renameAnn, map[string]any{"sources": []any{map[string]any{"kind": "launcher-pool"}}})
		},
		"paused": func(db *gcpfake.RTDB) {
			db.Set(creds.PathPause("acme-app", "20261226-000000-ab12"), map[string]any{"launcher": renameAnn, "pool": "old"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, db := renameFull(t)
			seed(db)
			before, node := readFileString(t, r.cfg), renamePublished(t, db)
			out, err := renamePool(t)
			if err == nil || !strings.Contains(err.Error(), "ab12 (100)") {
				t.Errorf("%v\n%s", err, out)
			}
			if readFileString(t, r.cfg) != before || renamePublished(t, db) != node {
				t.Error("a refused rename wrote")
			}
		})
	}
}

func TestPoolRenameRefusesWhenTheRunsCannotBeRead(t *testing.T) {
	r, db := renameFull(t)
	db.DenyRead("creds/slips")
	before, node := readFileString(t, r.cfg), renamePublished(t, db)
	out, err := renamePool(t)
	if err == nil || !strings.Contains(err.Error(), "unreadable") {
		t.Errorf("%v\n%s", err, out)
	}
	if readFileString(t, r.cfg) != before || renamePublished(t, db) != node {
		t.Error("a refused rename wrote")
	}
}

// stopRenameAfter makes the rename stop after one of its steps, once.
func stopRenameAfter(t *testing.T, step int) {
	t.Helper()
	old := poolRenameStopped
	stopped := false
	poolRenameStopped = func(n int) error {
		if n == step && !stopped {
			stopped = true
			return errors.New("stopped")
		}
		return nil
	}
	t.Cleanup(func() { poolRenameStopped = old })
}

func TestPoolRenameFinishesAfterAStop(t *testing.T) {
	for step, name := range map[int]string{1: "after the policy", 2: "after the config", 3: "after the project config"} {
		t.Run(name, func(t *testing.T) {
			r, db := renameFull(t)
			renameDesignate(db, renameAnn, "old")
			stopRenameAfter(t, step)
			if out, err := renamePool(t); err == nil {
				t.Fatalf("not stopped:\n%s", out)
			}
			out, err := renamePool(t)
			// Once the file is renamed, a person with no pool of their own
			// named old still moves.
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if got := renameDesignation(db, renameAnn); got != "new" {
				t.Errorf("designation %q", got)
			}
			if doc := renameDoc(t, r); !strings.Contains(doc, "name: new") || strings.Contains(doc, "name: old") {
				t.Errorf("project config:\n%s", doc)
			}
			if !slices.Equal(poolMembersIn(t, r.cfg, "new"), []string{"a"}) {
				t.Error("the file")
			}
			// Nothing left: it says so.
			if out, err := renamePool(t); err == nil || !strings.Contains(err.Error(), "no pool old") {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}
}

func TestPoolRenameRerunFinishesWithALiveDesignatedRun(t *testing.T) {
	_, db := renameFull(t)
	renameDesignate(db, renameAnn, "old")
	stopRenameAfter(t, 1)
	if out, err := renamePool(t); err == nil {
		t.Fatalf("not stopped:\n%s", out)
	}
	renameSlip(db, "s", "ab12", renameAnn, map[string]any{"sources": []any{map[string]any{"kind": "launcher-pool"}}})
	if out, err := renamePool(t); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := renameDesignation(db, renameAnn); got != "new" {
		t.Errorf("designation %q", got)
	}
}

func TestPoolRenameStoppedAfterThePolicyIsNotReversed(t *testing.T) {
	for name, generation := range map[string]bool{"a recorded generation": true, "none recorded": false} {
		t.Run(name, func(t *testing.T) {
			r, db := renameFull(t)
			if generation {
				r.appendConfig(t, "policy_generation: \""+renameETag(t, db)+"\"\n")
			}
			stopRenameAfter(t, 1)
			if out, err := renamePool(t); err == nil {
				t.Fatalf("not stopped:\n%s", out)
			}
			out, errOut, _ := execute(t, "accounts", "pool", "add", "spare", "a", "--shared")
			if got := renamePublished(t, db); strings.Contains(got, `"old"`) {
				t.Errorf("another publish added the old name back:\n%s%s\n%s", out, errOut, got)
			}
			if out, err := renamePool(t); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			// The rerun records what the stopped run published (#6970).
			if got := readFileString(t, r.cfg); !strings.Contains(got, renameETag(t, db)) {
				t.Errorf("generation not recorded:\n%s", got)
			}
		})
	}
}

// The pending file of a stopped rename records nothing for another rename, nor
// once someone else has changed the node.
func TestPoolRenameRecordsOnlyItsOwnUnchangedWrite(t *testing.T) {
	for name, c := range map[string]struct {
		args   []string
		change bool
	}{"another rename": {args: []string{"typo", "spare"}}, "a changed node": {args: []string{"old", "new"}, change: true}} {
		t.Run(name, func(t *testing.T) {
			r, db := renameFull(t)
			stopRenameAfter(t, 1)
			if out, err := renamePool(t); err == nil {
				t.Fatalf("not stopped:\n%s", out)
			}
			if c.change {
				node, _ := db.Value(projectpolicy.PathShared()).(map[string]any)
				node["allow_repos"] = []any{"github/acme/app", "github/acme/other"}
				db.Set(projectpolicy.PathShared(), node)
			}
			out, _ := renamePool(t, c.args...)
			if got := readFileString(t, r.cfg); strings.Contains(got, renameETag(t, db)) {
				t.Errorf("generation recorded:\n%s\n%s", out, got)
			}
		})
	}
}

// With no base the published project document wins the merge, and would bring
// the old name back.
func TestPoolRenameRefusesWithNoProjectDocumentBase(t *testing.T) {
	r, db := renameFull(t)
	if out, err := renamePool(t, "spare", "other"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	_, lc, err := settingsSelection()
	if err != nil {
		t.Fatal(err)
	}
	project, local, err := localcfg.ReadConfigHalves(policyConfigPath(lc))
	if err != nil {
		t.Fatal(err)
	}
	local = regexp.MustCompile(`(?m)^project_config_generation:.*\n`).ReplaceAll(local, nil)
	if err := localcfg.WriteConfigHalves(policyConfigPath(lc), project, local); err != nil {
		t.Fatal(err)
	}
	cfg := readFileString(t, r.cfg)
	before := renamePublished(t, db)
	_, err = renamePool(t)
	if err == nil || !strings.Contains(ErrorText(err), "fugaro config pull") {
		t.Fatalf("got %v", err)
	}
	if readFileString(t, r.cfg) != cfg || renamePublished(t, db) != before {
		t.Error("the refused rename wrote")
	}
}

func TestAnAgentsPublishAfterAPoolRenameKeepsIt(t *testing.T) {
	r, db := renameRig(t, strings.Replace(renamePools, "      - a   # the subscription\n", "      - a\n      - b\n", 1),
		renameNodeWith(map[string]any{"craft_pools": []any{map[string]any{"name": "old", "owner": "o@example.com", "members": []any{"a", "b"}}}}))
	if out, err := renamePool(t); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Setenv("CLAUDECODE", "1")
	out, errOut, err := execute(t, "accounts", "pool", "rm", "new", "b", "--shared")
	// The session reads the pools from the project document, so it finds new
	// there. Its own publish of the policy is the managed gate's to admit.
	if !strings.Contains(out, "leaving [a]") {
		t.Fatalf("%v\n%s%s", err, out, errOut)
	}
	if doc := renameDoc(t, r); !strings.Contains(doc, "name: new") || strings.Contains(doc, "name: old") {
		t.Errorf("project config:\n%s", doc)
	}
	if got := renamePublished(t, db); strings.Contains(got, `"old"`) || !strings.Contains(got, `"name":"new"`) {
		t.Errorf("%s\n%s%s", got, out, errOut)
	}
}

func TestPoolRenamePublishesNothingElseThatWaits(t *testing.T) {
	_, db := renameRig(t, renamePools+renameRoutes+renameCrafts+"model_prices:\n  acme/one: {input_per_m: 1, output_per_m: 2}\n", renameNodeWith(nil))
	if out, err := renamePool(t); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := renamePublished(t, db); strings.Contains(got, "model_prices") {
		t.Errorf("%s", got)
	}
}

func renameETag(t *testing.T, db *gcpfake.RTDB) string {
	t.Helper()
	c, err := rtdb.New(db.URL, rtdb.Auth{IDToken: func() string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	var raw json.RawMessage
	etag, _, err := c.GetETag(context.Background(), projectpolicy.PathShared(), &raw)
	if err != nil {
		t.Fatal(err)
	}
	return etag
}

// A published service address that is not this installation's stops the rename
// before the policy node, the file or the project config is written (#7601).
func TestPoolRenameRefusesAForeignServiceAddress(t *testing.T) {
	r, db := renameFull(t)
	r.run.AddServiceURI(infra.CredentialsServiceName, fenceOwnAddress)
	if out, err := renamePool(t); err != nil {
		t.Fatalf("the first rename, which publishes the project config: %v\n%s", err, out)
	}
	b := r.gcs.Bucket(t, initRunsBucket)
	doc, _, err := b.Read(t.Context(), infra.ProjectConfigObject)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Put(t.Context(), infra.ProjectConfigObject, append(doc, "credentials_service:\n    url: "+fenceForgedAddress+"\n"...), "application/yaml"); err != nil {
		t.Fatal(err)
	}
	writes := r.gcs.ObjectWrites(initRunsBucket, infra.ProjectConfigObject)
	file, node := readFileString(t, r.cfg), renamePublished(t, db)

	out, err := renamePool(t, "new", "third")

	if err == nil || !strings.HasPrefix(err.Error(), "nothing was written: ") || !strings.Contains(err.Error(), "999999999999") {
		t.Errorf("the rename = %v, want the address refused with nothing written\n%s", err, out)
	}
	if readFileString(t, r.cfg) != file || renamePublished(t, db) != node || r.gcs.ObjectWrites(initRunsBucket, infra.ProjectConfigObject) != writes {
		t.Error("the refused rename wrote the file, the node or the project config")
	}
}
