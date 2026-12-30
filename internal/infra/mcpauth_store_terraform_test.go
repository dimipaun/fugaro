//go:build terraform

package infra

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra/tf"
)

// TestTheStoreConvergesWithTheFrontDoorsOptIn is D935's convergence test, and
// it is the migration the repository requires of a change that reaches an
// installation: the store the front door's records live in is a bucket this
// task creates, and the three things that must hold are that an update WITH
// the front door's flag ends with the bucket and its one grant, that an update
// without the flag ends with neither, and that the bucket is created rather
// than adopted — so a bucket already held under that name in another project
// (bucket names are global and `fugaro-mcpauth-<gcp-project>` is a function of
// the project alone) fails the apply instead of receiving this installation's
// token hashes.
//
// The plan below is a REAL plan of the embedded installation root — the same
// tree `fugaro update` writes into its workdir — read out of `terraform show
// -json`'s resource_changes, which is what an update applies. It is a fresh
// create plan and reads nothing from Google: the root's one data source
// (budget.tf's google_project) hangs off google_project_service.this, which
// this same plan creates, so the provider defers the read to apply
// (scripts/gen-golden-plans.sh's own recipe, which is what makes the committed
// goldens real plans of an unreachable machine). The provider block is
// overridden with a placeholder token and the three skip flags
// (real_addresses_test.go's providerOverride), and the plan runs with a fresh
// HOME and a dead proxy so nothing of the caller's environment reaches it.
//
// The two opt-in cases are one function's two calls: specWithTheFrontDoor and
// specWithoutIt differ in one field, spec.MCPServer, which is exactly the key
// `fugaro update --mcp-server` writes into the tfvars and exactly what the
// module's local.mcp_server_on reads. "An installation at the previous
// version" is this same root without that key: the store is created by
// nothing else in the tree, so a plan without it is a plan of the installation
// that existed before this task, and the third claim below is what keeps the
// create from turning into an adoption of a name somebody else holds.
func TestTheStoreConvergesWithTheFrontDoorsOptIn(t *testing.T) {
	const (
		storeBucket = "fugaro-mcpauth-proj-1234"
		storeAddr   = "module.installation.google_storage_bucket.mcpauth_store[0]"
		grantAddr   = "module.installation.google_storage_bucket_iam_member.mcpauth_store[0]"
		// The front door's own account, which the mock provider computes the
		// way the real one does: account_id at the project.
		storeMember = "serviceAccount:fugaro-mcp@proj-1234.iam.gserviceaccount.com"
	)

	t.Run("with the front door's opt-in", func(t *testing.T) {
		plan := installationPlanFor(t, specWithTheFrontDoor(t))

		bucket, ok := plan[storeAddr]
		if !ok {
			t.Fatalf("the plan of an installation that passed --mcp-server creates no %s: the store D935 names is this task's, and an update that turned the front door on without it would ship an endpoint whose records have nowhere to live", storeAddr)
		}
		for _, want := range []struct {
			what string
			got  any
			want any
		}{
			{"name", bucket.After["name"], storeBucket},
			{"uniform_bucket_level_access", bucket.After["uniform_bucket_level_access"], true},
			{"public_access_prevention", bucket.After["public_access_prevention"], "enforced"},
			{"force_destroy", bucket.After["force_destroy"], false},
		} {
			if want.got != want.want {
				t.Errorf("%s: %s is %v, want %v", storeAddr, want.what, want.got, want.want)
			}
		}

		grant, ok := plan[grantAddr]
		if !ok {
			t.Fatalf("the plan creates the store and no %s: D935's whole content is that the bucket's IAM names one member, and a bucket with no binding is a store no front door can read", grantAddr)
		}
		for _, want := range []struct {
			what string
			got  any
			want any
		}{
			{"bucket", grant.After["bucket"], storeBucket},
			{"role", grant.After["role"], "roles/storage.objectAdmin"},
			{"member", grant.After["member"], storeMember},
		} {
			if want.got != want.want {
				t.Errorf("%s: %s is %v, want %v", grantAddr, want.what, want.got, want.want)
			}
		}

		// One member, and no other row of the plan names the store's bucket:
		// the bucket itself and the one binding are the whole of it, so a
		// second grant — however it is spelled — is a member nobody reviewed.
		var naming []string
		for _, rc := range plan {
			if strings.Contains(rc.json(), storeBucket) {
				naming = append(naming, rc.Address)
			}
		}
		if len(naming) != 2 || !contains(naming, storeAddr) || !contains(naming, grantAddr) {
			t.Errorf("the plan's rows naming %s are %v, want exactly [%s %s]: the store's member list is one, and a third row is a reader D935 does not name", storeBucket, naming, storeAddr, grantAddr)
		}

		// Created and never adopted (the squatting half of D935): the bucket's
		// change is a create, carries no importing, and no data source reads a
		// bucket of this name — a create against a name that already exists
		// fails the apply, which is the fail-closed direction, where an import
		// or a read would take a bucket this installation did not create.
		for _, rc := range []plannedResource{bucket, grant} {
			if len(rc.Actions) != 1 || rc.Actions[0] != "create" {
				t.Errorf("%s: the plan's actions are %v, want [create]: the store is created by this installation with the owner's own rights, and anything else is a name taken rather than made (D935, 2026-11-05)", rc.Address, rc.Actions)
			}
			if rc.Importing != nil {
				t.Errorf("%s: the plan imports the resource (%v): a bucket that already exists under the store's name fails the apply rather than being adopted, and an import is the adoption", rc.Address, rc.Importing)
			}
		}
		for _, rc := range plan {
			if rc.Type == "google_storage_bucket" && len(rc.Actions) == 1 && rc.Actions[0] == "read" {
				t.Errorf("%s reads a bucket: nothing may read the store out of a bucket that is already there, and M2 opens the name this task publishes rather than discovering one", rc.Address)
			}
		}
	})

	t.Run("without the front door's opt-in", func(t *testing.T) {
		plan := installationPlanFor(t, specWithoutIt(t))
		for _, rc := range plan {
			if strings.Contains(rc.Address, "mcpauth_store") || strings.Contains(rc.json(), storeBucket) {
				t.Errorf("the plan of an installation that did not pass --mcp-server carries %s: the store arrives with the front door's own opt-in and with nothing else, so an installation that asked only for the coordinator's read-only view acquires neither the bucket nor its grant (D934, D935)", rc.Address)
			}
		}
	})
}

// TestTheStoreIsNotWhatRefusesTheFrontDoorsPlan is the other half of D935's
// migration, and the half `fugaro update`'s own rule lives on: the store the
// release that turns the front door on creates must not be what the run's one
// confirmation refuses, or that release's installation step asks its own typed
// confirmation for a command that is meant to be one confirmation.
//
// The store's grant is why this had to be said. roles/storage.objectAdmin on a
// bucket was a people-only row and the front door's own account (`fugaro-mcp`)
// was no kind the table knew, so the plan that creates the store was refused
// item by item. The table now reads that account as a kind of its own (toMCP)
// and narrows the row to D935's one grant — the account, that role, the store's
// bucket, no condition — and TestMCPAccountIsItsOwnPrincipalKind in
// internal/infra/tf is what keeps the row from growing past it, with the runs
// bucket's objectAdmin, another member on the store and a condition as the
// cases it refuses.
//
// What the plan still carries is the FRONT DOOR's first half, and none of it is
// the store: the service runs as `fugaro-mcp` (a module-created account, but
// not the credentials service's, which is the account the service check knows),
// D920's public invoker binding is `allUsers` (a member the cover never admits,
// for a public endpoint by design), and the runs bucket's read is D932's. Those
// rows are #1716's, they are refused before and after this change, and the
// release that turns the front door on is where the owner decides them — this
// test fails if the STORE joins them, and the case below says what "the store"
// means: any item naming it at all.
func TestTheStoreIsNotWhatRefusesTheFrontDoorsPlan(t *testing.T) {
	const storeBucket = "fugaro-mcpauth-proj-1234"
	spec := specWithTheFrontDoor(t)
	plan, _ := installationPlan(t, spec)
	for _, item := range theRunsConfirmation(t, spec).NotCovered(plan, nil) {
		if strings.Contains(item, storeBucket) || strings.Contains(item, "mcpauth_store") {
			t.Errorf("the run's one confirmation refuses the store: %s\n`fugaro update --mcp-server` creates D935's bucket and its one grant, so that step must not ask the owner for a confirmation of its own over them", item)
		}
	}
}

// plannedResource is one entry of a plan's resource_changes, in the shape these
// tests read: the address, the type, the action, the planned values and
// whether the change imports.
type plannedResource struct {
	Address string         `json:"address"`
	Type    string         `json:"type"`
	Actions []string       `json:"actions"`
	After   map[string]any `json:"after"`
	// Importing is the plan's own importing block, nil for a create: D935's
	// bucket is made here and never adopted.
	Importing *tf.Importing `json:"importing"`
}

// json is the resource as one string, for the "no row names this bucket"
// assertions: an address is not enough, because the bucket's name reaches a row
// through a value (the grant's own bucket) rather than through its address.
func (r plannedResource) json() string {
	b, err := json.Marshal(r)
	if err != nil {
		return ""
	}
	return string(b)
}

func contains(hay []string, needle string) bool {
	for _, h := range hay {
		if h == needle {
			return true
		}
	}
	return false
}

// specWithTheFrontDoor is the installation an owner gets from
// `fugaro update --firebase-project proj-1234 --coordinator --mcp-server`:
// the coordinator's opt-in beside the front door's, which is the pair the
// option refuses without (InstallOptions.MCPServer's refusal).
func specWithTheFrontDoor(t *testing.T) InstallationSpec {
	t.Helper()
	spec := specWithoutIt(t)
	m, err := MCPServer(parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+projectProfilesLCBlock))
	if err != nil {
		t.Fatal(err)
	}
	spec.MCPServer = &m
	return spec
}

// specWithoutIt is the same installation one flag earlier: the coordinator's
// job and the budget backend are there, and the front door's key is not — the
// installation every golden plan in internal/infra/tf/testdata/golden is a plan
// of.
func specWithoutIt(t *testing.T) InstallationSpec {
	t.Helper()
	spec := projectJobSpec(t)
	spec.Launchers = []string{"user:launcher@example.com"}
	spec.Operators = []string{"user:operator@example.com"}
	email := "ops@example.com"
	spec.AlertEmail = &email
	h := History0(t, true)
	spec.EnableBudget, spec.History = true, &h
	cs := Coordinator0(t, true)
	spec.Coordinator = &cs
	return spec
}

// installationPlanFor plans the embedded installation root for spec and
// returns its resource_changes by address. It is real_addresses_test.go's
// generator recipe without the -update gate: the plan reads no Google API
// (the root's one data source is deferred behind a resource this same plan
// creates), so it needs no credential and no network beyond init's provider
// download.
//
// dropModule removes those files from the installation module before the plan,
// which is how a convergence test plans the release before the one it is in:
// a module file a task adds is the whole of that task's plan change, and the
// tree without it is the tree an installation at the previous version holds.
func installationPlanFor(t *testing.T, spec InstallationSpec, dropModule ...string) map[string]plannedResource {
	t.Helper()
	_, rows := installationPlan(t, spec, dropModule...)
	return rows
}

// installationPlan is installationPlanFor with the plan itself, which the
// plan review reads (tf.Cover.NotCovered): what an update applies is the plan,
// and whether its one confirmation covers it is a question about the whole
// document rather than about the rows these tests pick out of it.
func installationPlan(t *testing.T, spec InstallationSpec, dropModule ...string) (*tf.Plan, map[string]plannedResource) {
	t.Helper()
	return installationPlanWith(t, spec, nil, dropModule...)
}

// installationPlanWith is installationPlan with tfvars keys added to the ones
// InstallationVars writes, which is how a test plans an installation that is
// opted into something the CLI has no writer for yet: the key is written here
// and nowhere else, exactly as an operator's own hand-edited tfvars would carry
// it, so the plan is of the module rather than of a spec field this release
// does not have.
func installationPlanWith(t *testing.T, spec InstallationSpec, extra map[string]any, dropModule ...string) (*tf.Plan, map[string]plannedResource) {
	t.Helper()
	return installationPlanAgainst(t, spec, extra, nil, dropModule...)
}

// installationPlanAgainst is installationPlanWith planning against a PRIOR
// STATE: state builds the terraform state document the plan diffs against from
// the tfvars it is handed, and a nil state is a plan of a project that holds
// nothing (every other plan in these tests). It is what a test of a plan the
// owner's installation meets uses — a change that must leave what exists alone
// can only be judged against a state that exists.
func installationPlanAgainst(t *testing.T, spec InstallationSpec, extra map[string]any, state func(vars map[string]any) map[string]any, dropModule ...string) (*tf.Plan, map[string]plannedResource) {
	t.Helper()
	vars, err := InstallationVars(spec)
	if err != nil {
		t.Fatal(err)
	}
	return rootPlanAgainst(t, "installation", vars, extra, state, providerOverride, dropModule...)
}

// rootPlanAgainst is the machinery: it plans the root of the embedded tree
// named root, against a PRIOR STATE when state is not nil, with the tfvars the
// caller's own writer produces (plus everything in extra). Every root is
// planned the same way — a copy in a temp directory, a fake access token, a
// dead proxy, a local backend — so the roots' tests share one body rather than
// one each.
//
// A drop entry takes a file out of the copied tree, which is how a test plans
// the release before a change: a module file's name, or "file:type.name" for
// one resource block inside a file. The block form exists for the file another
// file's resource references — the previous release has neither the file nor
// the row, and a tree that kept the row while the file went would not plan at
// all (state_read.tf's role is named by orchestrator.tf's binding, so the whole
// file cannot go while that binding stays).
func rootPlanAgainst(t *testing.T, rootName string, vars []byte, extra map[string]any, state func(vars map[string]any) map[string]any, override string, drop ...string) (*tf.Plan, map[string]plannedResource) {
	t.Helper()
	bin, err := exec.LookPath("terraform")
	if err != nil {
		t.Fatalf("this test needs terraform on PATH: %v", err)
	}
	if len(extra) != 0 {
		doc := map[string]any{}
		if err := json.Unmarshal(vars, &doc); err != nil {
			t.Fatal(err)
		}
		for k, v := range extra {
			doc[k] = v
		}
		if vars, err = json.Marshal(doc); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	writeTree(t, dir)
	root := filepath.Join(dir, "gcp", "roots", rootName)
	// The root's own terraform tests are not what this test runs.
	if err := os.RemoveAll(filepath.Join(root, "tests")); err != nil {
		t.Fatal(err)
	}
	for _, name := range drop {
		file, block, hasBlock := strings.Cut(name, ":")
		path := filepath.Join(dir, "gcp", "modules", "installation", file)
		if !hasBlock {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(dropResourceBlock(t, string(src), block)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string]string{
		"terraform.tfvars.json": string(vars),
		"provider_override.tf":  override,
		"backend_override.tf":   backendOverride,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	planArgs := []string{"-input=false", "-no-color", "-out=plan.bin", "-var-file=terraform.tfvars.json"}
	if state != nil {
		doc := map[string]any{}
		if err := json.Unmarshal(vars, &doc); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(state(doc))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "prior.tfstate"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		// -refresh=false: the state is the test's own document, and reading it
		// back from Google would need credentials the plan deliberately has none
		// of. Nothing here compares state with the cloud.
		planArgs = append(planArgs, "-refresh=false", "-state=prior.tfstate")
	}
	tfdata := filepath.Join(dir, "tfdata")
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	// A fresh HOME and a data directory outside the tree, so nothing of the
	// developer's terraform setup (a provider mirror, a CLI config) is read and
	// no provider binary lands inside the embedded tree.
	base := []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TF_DATA_DIR=" + tfdata,
		"TF_IN_AUTOMATION=1", "TF_INPUT=0", "CHECKPOINT_DISABLE=1",
	}
	run := func(env []string, args ...string) []byte {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Dir = root
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("terraform %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return out
	}
	// init needs the provider registry (the lock file pins hashicorp/google
	// 8.4.0 and the plugin cache is not guaranteed); the plan needs nothing.
	run(base, "init", "-input=false", "-no-color", "-lockfile=readonly")
	planEnv := append(base,
		"GOOGLE_OAUTH_ACCESS_TOKEN=no-credentials-the-plan-makes-no-api-call",
		"HTTPS_PROXY=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9",
		"https_proxy=http://127.0.0.1:9", "http_proxy=http://127.0.0.1:9",
		"NO_PROXY=", "no_proxy=",
	)
	run(planEnv, append([]string{"plan"}, planArgs...)...)
	show := run(planEnv, "show", "-json", "plan.bin")
	// tf.Plan is the package's own decoding of the document (its
	// UnmarshalJSON keeps the top-level keys beside the fields), so what the
	// review reads here is the same parse `fugaro update` gives it.
	var plan tf.Plan
	if err := json.Unmarshal(show, &plan); err != nil {
		t.Fatal(err)
	}
	out := make(map[string]plannedResource, len(plan.ResourceChanges))
	for _, rc := range plan.ResourceChanges {
		out[rc.Address] = plannedResource{
			Address: rc.Address, Type: rc.Type, Actions: rc.Change.Actions,
			After: rc.Change.After, Importing: rc.Change.Importing,
		}
	}
	return &plan, out
}

// dropResourceBlock removes the resource block named by "type.name" from a
// module file's source, and the blank line it leaves: the block form of a drop
// entry, used to plan a release in which one row of a file another file
// references did not exist yet. The braces are counted rather than the block
// matched by a pattern, because a block's own nested blocks (lifecycle,
// precondition) and its interpolations would otherwise end it early; a `${...}`
// in a string is balanced, so counting braces inside strings is the same count.
func dropResourceBlock(t *testing.T, src, block string) string {
	t.Helper()
	typ, name, ok := strings.Cut(block, ".")
	if !ok {
		t.Fatalf("the block to drop is %q, want type.name", block)
	}
	header := `resource "` + typ + `" "` + name + `"`
	start := strings.Index(src, header)
	if start < 0 {
		t.Fatalf("the file it is dropped from declares no %s", header)
	}
	depth := 0
	for i := start + len(header); i < len(src); i++ {
		switch src[i] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				end := i + 1
				for end < len(src) && src[end] == '\n' {
					end++
				}
				return src[:start] + src[end:]
			}
		}
	}
	t.Fatalf("%s is never closed", header)
	return src
}

// theRunsConfirmation is the cover the run's one confirmation judges this
// installation's plans by: internal/cli's initEngine.cover for the run that
// would write spec — the project, the region, the runs bucket, the registry,
// the owner of the base images and the people the review screen lists. It is
// built here rather than read out of internal/cli because that one is a method
// on the run, and what this asks is the table's own answer about a real plan of
// the embedded root.
func theRunsConfirmation(t *testing.T, spec InstallationSpec) tf.Cover {
	t.Helper()
	lc := parseLC(t, m4LocalConfig+projectJobRepoLC+m5Additions+projectProfilesLCBlock)
	c := tf.Cover{
		Projects: []string{spec.Project}, Region: spec.Region, Buckets: []string{spec.RunsBucket},
		Ghcr: GhcrRegistry, Listed: slices.Concat(spec.Launchers, spec.Operators), Admins: spec.Operators,
	}
	// The Firebase project too, which is what the run's own cover carries when
	// the installation has one (init_review.go's cover appends
	// --firebase-project when it is not the installation's own project): the
	// front door's database role and the credentials service's are declared in
	// that project, and a cover without it would read them as roles of a
	// project this run does not know.
	for _, fp := range firebaseProjects(spec) {
		if fp != spec.Project && !slices.Contains(c.Projects, fp) {
			c.Projects = append(c.Projects, fp)
		}
	}
	if host, err := RegistryHost(lc); err == nil {
		c.Registry, _, _ = strings.Cut(host, "/")
	}
	// The licence renewal job's container too, when the spec carries one: it is
	// the one grant the cover reads a target for (licenceSecretGrant), and
	// init_review.go's cover sets it from the same field.
	if spec.Licence != nil {
		c.LicenceRenewalSecret = spec.Licence.RenewalSecret
	}
	_, c.Owner, _ = strings.Cut(lc.ImageSource, "/")
	return c
}

// firebaseProjects are the Firebase projects spec's own specs name: the
// Firebase root's project is where the coordinator's and the history job's
// database lives (D6), and it is the project the run's cover carries beside the
// installation's own.
func firebaseProjects(spec InstallationSpec) []string {
	var out []string
	if spec.Coordinator != nil && spec.Coordinator.FirebaseProject != "" {
		out = append(out, spec.Coordinator.FirebaseProject)
	}
	if spec.History != nil && spec.History.FirebaseProject != "" {
		out = append(out, spec.History.FirebaseProject)
	}
	return out
}
