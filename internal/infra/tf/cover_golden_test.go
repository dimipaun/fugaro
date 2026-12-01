package tf

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The golden plans are real `terraform show -json` plans of the three roots
// (scripts/gen-golden-plans.sh makes them, with the google provider and no
// network), cut down to their resource_changes. Cover reads attributes out of
// nested blocks (template[0].template[0].containers, http_target[0].oauth_token[0]):
// if the provider's or Terraform's plan JSON drifts in shape, those reads find
// nothing and every plan would silently turn "not covered" (or, worse, a check
// would read an empty value as fine). These tests cover the plans as they are
// and pin the shapes the checks read.

func goldenPlan(t *testing.T, name string) *Plan {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "golden", name+".plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p Plan
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.ResourceChanges) < 10 {
		t.Fatalf("%s: only %d resource changes", name, len(p.ResourceChanges))
	}
	return &p
}

// goldenCover is the run each golden plan was made for (the tfvars the
// script uses): project proj-1234 (the Firebase root's project aurora-fp is
// a second one), the default registry and the default runs bucket, and the
// installation's pull-through repository with the owner its images are
// recorded against (installation-credentials names one of them, so the
// credentials service's stricter image check reads both).
func goldenCover(listed ...string) Cover {
	return Cover{Projects: []string{"proj-1234", "aurora-fp"}, Registry: "us-east5-docker.pkg.dev", Region: "us-east5",
		Buckets: []string{"fugaro-runs-proj-1234"}, Ghcr: "fugaro-ghcr", Owner: "dimipaun", Listed: listed}
}

func TestGoldenPlansAreCovered(t *testing.T) {
	for name, listed := range map[string][]string{
		"installation": nil,
		// The account axis's plan: the same root and the same run, with a
		// profile serving a Claude account. It is a real plan of the account
		// job's mounts and secret grants, and the review screen must cover it
		// (TestGoldenAccountJobMountsOnlyItsOwnToken reads the rest).
		"installation-accounts": nil,
		"installation-managed":  nil,
		// The credentials service ON (C1.14): the same root and run with the
		// service's environment on its revision, read off a real plan.
		// TestGoldenCredentialsServiceCarriesItsNames reads those names back
		// against the fixture — the seven the process requires, the verifier
		// list (C3.9g1) and, since BB4, the read mint's admitted people. Only
		// this golden's fixture names an operator, so this is the only plan that
		// carries the person's invoker grant on the service (the grant BB4 adds)
		// and the environment entry it is derived from; the person is listed here
		// for the same reason any other person-grant is, and the one grant of
		// theirs the run does not cover whole is pinned below.
		"installation-credentials": {"user:person-1@example.com"},
		// The mobile switch ON beside the credentials service (mobile plan task
		// P5; D2782 as amended by F31, O8): the second Cloud Run service of the
		// credentials image, its account, its database binding and its public
		// invoker binding are planned here, and that binding is the plan's
		// single finding below — the cover names no kind for `allUsers`, exactly
		// as on the front door's and the hop's own bindings. It is a golden of
		// its own and not installation-credentials with the key: `fugaro update`
		// writes no key for the switch, so every other installation golden here
		// is what a previous-version installation plans, and
		// installation-credentials and installation-voice stay the pair that
		// differs by the voice hop alone (deploy/terraform's
		// TestVoiceProviderKeyOptOutIsTwoSteps reads the two against each other).
		// The fixture is the credentials golden's own, so it carries that
		// operator's grants too.
		"installation-mobile": {"user:person-1@example.com"},
		// The credentials service ON and NO profiles at all: the ONE implicit
		// default review job (the owner's requirement of 2026-11-13) is
		// planned here and nowhere else — its job, its own account and its two
		// bucket grants, with no secret grant and no shared coding job beside
		// them (TestGoldenImplicitReviewJobIsDeployedWithoutProfiles reads the
		// whole of it). The fixture names no operator or launcher, so no
		// person's grant is in this plan.
		"installation-review": nil,
		// The voice hop ON (P5.3.3): the same root, the same run and the same
		// image pin as the credentials service's golden beside it, with the
		// hop's service (min instances 0, args `voice serve`, its own two
		// environment names), its account, its one role binding and the one
		// allUsers invoker member a phone reaches it through. That member is
		// why this plan is the tree's first golden to carry a grant the run's
		// confirmation does NOT cover: `allUsers` is a principal no kind of the
		// grant table names (cover.go's toVoice), exactly as on the front
		// door's own binding, so it is pinned below as a finding rather than
		// quietly classified — the member is on purpose (voice.tf), and what
		// refuses it anywhere else is deploy/terraform's
		// TestAllUsersIsRefusedOnEveryOtherResource. The fixture is the
		// credentials golden's own, operator and all, so this plan carries that
		// operator's grants too — and the same one of them the cover does not
		// reach (below).
		"installation-voice": {"user:person-1@example.com"},
		// The coordinator's opt-in ON (coordinator plan P5): its account, the
		// account's two reads, its job and schedule, and the Firebase root's
		// database grant to it. TestTheCoordinatorIsInTheOptInGoldensOnly
		// holds the other goldens to planning none of it.
		"installation-coordinator": nil,
		// The viewer list ON (RS4, roles.md §4): the two goldens whose
		// fixtures name a viewer, and the only plans that carry the viewer's
		// grants at all. The members are on the review screen's list here for
		// the reason every other person's grant is — the list is what makes a
		// person a person to the cover — and TestGoldenViewerPlans reads each
		// plan's set of changes naming one back.
		"installation-viewers": {"user:viewer@example.com", "group:auditors@example.com"},
		"firebase-viewers":     {"user:viewer@example.com", "group:auditors@example.com", "user:launcher@example.com", "user:operator@example.com", "user:extra@example.com", "user:owner@example.com", "group:editors@example.com"},
		"repo":                 {"user:launcher@example.com", "user:operator@example.com"},
		"firebase":             {"user:launcher@example.com", "user:operator@example.com", "user:extra@example.com", "user:owner@example.com", "group:editors@example.com"},
		"firebase-coordinator": {"user:launcher@example.com", "user:operator@example.com", "user:extra@example.com", "user:owner@example.com", "group:editors@example.com"},
		// The Firebase root with the runtime account handed over as
		// mobile_account (mobile plan task P5; D2782 as amended by F31, O8): the
		// device-only signer and the one signJwt on it — the public mobile
		// service's whole reach over the Firebase project — are planned and
		// covered here, and this is the plan internal/infra's
		// TestCredentialsMobileSignerIsInTheFirebaseProject reads them off. Every
		// other Firebase golden plans neither, which is the convergence the
		// update owes (TestMobileServiceIsOffUntilTheSwitchIsOn: the tfvars
		// hand no account over, and the signer does not exist).
		"firebase-mobile": {"user:launcher@example.com", "user:operator@example.com", "user:extra@example.com", "user:owner@example.com", "group:editors@example.com"},
		// The Firebase root with the installation's credentials account handed
		// over as issuer_account (launcher-does-not-mint plan task LM13; D3121,
		// F7): the ONE row this design adds is planned here — the root's own
		// fugaroTokenMinter on the RUNS' signer account of this Firebase project,
		// held by the credentials account the installation root creates — and the
		// cover reads it by account and role rather than by the cell alone
		// (issuerMinterGrant; TestIssuerMinterGrantIsCovered reads the refusals).
		// It is a golden of its own and not `firebase` carrying the key because a
		// fresh setup's first apply creates no credentials service: its Firebase
		// root is handed no account and the plan names no row (U9, and
		// internal/cli's TestFreshSetupPlansNoRowForAMissingAccount).
		"firebase-issuer": {"user:launcher@example.com", "user:operator@example.com", "user:extra@example.com", "user:owner@example.com", "group:editors@example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			p := goldenPlan(t, name)
			c := goldenCover(listed...)
			// The licence renewal job's container, for the one golden whose
			// fixture carries a licence block (installation-coordinator, the
			// coordinator's own opt-in): licenceSecretGrant is the one grant the
			// cover reads a TARGET for, because its four calls are a read of a
			// value where every other row's are reads of a key the job holds, and
			// the ID a real run carries is what internal/infra.LicenceRenewalSecretID
			// derives from the fixture's Fugaro project (aurora). A literal here
			// and not a call: internal/infra imports this package, so the
			// derivation cannot be reached from it.
			if name == "installation-coordinator" {
				c.LicenceRenewalSecret = "fugaro-project-aurora-licence-renewal-0e382f732fd21bbd"
			}
			got := c.NotCovered(p, nil)
			// The credentials fixture is the one fixture that names an operator,
			// and the three goldens made from it (installation-credentials,
			// installation-voice and installation-mobile) are the plans that
			// create the grants an operator receives (iam.tf's
			// `for_each = toset(var.operators)`) —
			// and one of those, objectAdmin on the installation's state bucket,
			// is on a bucket a run's own cover does not carry: Cover.Buckets is
			// the runs bucket alone, because `fugaro setup` creates the state
			// bucket before any Terraform runs (Cover.Buckets,
			// internal/cli/init_review.go). So this one grant is outside what the
			// review announced and its step reads the note and is applied —
			// which is what happens to every operator added to a running
			// installation, on main as much as here, and is a fact about that
			// bucket and not about the read mint's grant. Pinned whole, in both
			// directions: any other refusal fails this test, and so does this
			// refusal going away, which is what would say the cover learned the
			// bucket and this exception is stale.
			//
			// installation-voice is the tree's one plan that carries a grant to
			// NOBODY: the hop's public invoker binding (voice.tf). The grant
			// table names no kind for `allUsers` — the same state the front
			// door's own binding is in, and deliberately so (cover.go's toVoice)
			// — so the binding is refused here as a principal nobody
			// classified, which is what puts it in front of the operator on
			// every update that plans it. Pinned for the state bucket's reason
			// and one more: a row here would be the cover quietly carrying a
			// public endpoint, and the plan order below is what the golden
			// really emits.
			// The public mobile service's own invoker binding (mobile plan task
			// P5; D2782 as amended by F31, O8) is the same state one service
			// over, and it is in ONE plan of this root: installation-mobile,
			// whose tfvars carry the mobile switch beside the credentials
			// service. The switch is what creates the mobile service, its
			// account and this binding (mobile_service.tf), and the script adds
			// the key rather than a fixture writing it, because `fugaro update`
			// writes no key for it until a released image runs the mode the
			// service is started in. Every other plan of this root — the three
			// credentials goldens among them — carries the credentials service
			// and NOT the switch, which is the shape a previous-version
			// installation's plan has: no service, no public binding, no finding.
			// The member is on purpose, the cover names no kind for `allUsers`
			// (the front door's and the hop's state), and what refuses the member
			// everywhere else is deploy/terraform's
			// TestAllUsersIsRefusedOnEveryOtherResource. The two appends are in
			// the order the plans emit their changes, sorted by address.
			want := []string{}
			if name == "installation-mobile" {
				want = append(want, `module.installation.google_cloud_run_v2_service_iam_member.mobile_public[0] (grants to allUsers, who is not on the review screen)`)
			}
			if name == "installation-voice" {
				want = append(want, `module.installation.google_cloud_run_v2_service_iam_member.voice_public[0] (grants to allUsers, who is not on the review screen)`)
			}
			if name == "installation-credentials" || name == "installation-voice" || name == "installation-mobile" {
				want = append(want, `module.installation.google_storage_bucket_iam_member.state["user:person-1@example.com"] (on bucket fugaro-tfstate-proj-1234, which is not this run's)`)
			}
			if !slices.Equal(got, want) {
				t.Fatalf("a real %s plan is not covered: %q, want %q", name, got, want)
			}
			for _, rc := range p.ResourceChanges {
				if !slices.Equal(rc.Change.Actions, []string{"create"}) {
					t.Errorf("%s: actions %v, want a fresh create plan", rc.Address, rc.Change.Actions)
				}
			}
		})
	}
}

// What a covered plan is checked against must be in it: the checks would
// otherwise pass on plans that merely lack the shape.
func TestGoldenPlansHaveTheShapesTheChecksRead(t *testing.T) {
	var jobs, scheds, roles, members, buckets, keys, sinks, checkSpecs, bucketEnvs, runsBucketEnvs int
	for _, name := range []string{"installation", "installation-accounts", "repo", "firebase"} {
		for _, rc := range goldenPlan(t, name).ResourceChanges {
			a := rc.Change.After
			switch rc.Type {
			case "google_cloud_run_v2_job":
				jobs++
				cs := objects(at(a["template"], "template", "containers"))
				if len(cs) != 1 || str(cs[0]["image"]) == "" {
					t.Fatalf("%s: no template[0].template[0].containers[0].image in %v", rc.Address, a["template"])
				}
				for _, e := range objects(cs[0]["env"]) {
					if e["name"] == "FUGARO_CHECK_SPEC" {
						checkSpecs++
					}
					// The bucket a covered job's records go to, which checkSpecs
					// holds to this run's: a golden whose env lost the entry
					// would leave the check reading nothing, so it is counted —
					// and so is the sweeps' own name for it, the second variable
					// the same check holds.
					if e["name"] == bucketEnv {
						bucketEnvs++
					}
					if e["name"] == runsBucketEnv {
						runsBucketEnvs++
					}
				}
				if _, ok := cs[0]["command"]; !ok {
					t.Errorf("%s: containers[0] has no command key (the plan lists every attribute, null when unset)", rc.Address)
				}
			case "google_cloud_scheduler_job":
				scheds++
				if str(at(a["http_target"], "uri")) == "" || str(at(a["http_target"], "oauth_token", "service_account_email")) == "" {
					t.Fatalf("%s: no http_target[0].uri and oauth_token[0].service_account_email in %v", rc.Address, a["http_target"])
				}
			case "google_project_iam_custom_role":
				roles++
				if str(a["role_id"]) == "" || str(a["project"]) == "" || len(strList(a["permissions"])) == 0 {
					t.Fatalf("%s: role_id, project and permissions are not plain values: %v", rc.Address, a)
				}
			case "google_project_iam_member", "google_service_account_iam_member", "google_storage_bucket_iam_member":
				if str(a["member"]) == "" || str(a["role"]) == "" {
					t.Logf("%s: member or role is computed (%v)", rc.Address, rc.Change.AfterUnknown)
					continue
				}
				members++
			case "google_storage_bucket":
				buckets++
				if a["public_access_prevention"] != "enforced" || a["uniform_bucket_level_access"] != true {
					t.Fatalf("%s: bucket attributes are not plain values: %v", rc.Address, a)
				}
			case "google_apikeys_key":
				keys++
				if len(objects(at(a["restrictions"], "api_targets"))) != 2 {
					t.Fatalf("%s: restrictions[0].api_targets is not two targets: %v", rc.Address, a["restrictions"])
				}
			case "google_logging_project_sink":
				sinks++
				if !strings.HasPrefix(str(a["destination"]), "logging.googleapis.com/projects/") {
					t.Fatalf("%s: destination = %v", rc.Address, a["destination"])
				}
			}
		}
	}
	for what, n := range map[string]int{"jobs": jobs, "schedulers": scheds, "custom roles": roles, "iam members": members, "buckets": buckets, "api keys": keys, "sinks": sinks, "check specs": checkSpecs, "runs buckets": bucketEnvs, "the sweeps' runs bucket": runsBucketEnvs} {
		if n == 0 {
			t.Errorf("the golden plans hold no %s", what)
		}
	}
}

// Silent drift: a plan whose job or scheduler blocks changed shape must fail
// closed, not pass because the nested reads came back empty.
func TestShapeDriftFailsClosed(t *testing.T) {
	mutate := func(name, typ string, f func(a map[string]any)) *Plan {
		p := goldenPlan(t, name)
		for _, rc := range p.ResourceChanges {
			if rc.Type == typ {
				f(rc.Change.After)
			}
		}
		return p
	}
	listed := []string{"user:launcher@example.com", "user:operator@example.com"}
	for name, p := range map[string]*Plan{
		"job template renamed":      mutate("repo", "google_cloud_run_v2_job", func(a map[string]any) { a["tmpl"] = a["template"]; delete(a, "template") }),
		"job containers flattened":  mutate("repo", "google_cloud_run_v2_job", func(a map[string]any) { a["template"] = []any{map[string]any{"containers": []any{}}} }),
		"scheduler target renamed":  mutate("repo", "google_cloud_scheduler_job", func(a map[string]any) { a["http"] = a["http_target"]; delete(a, "http_target") }),
		"scheduler token renamed":   mutate("repo", "google_cloud_scheduler_job", func(a map[string]any) { a["http_target"].([]any)[0].(map[string]any)["oauth_token"] = nil }),
		"member renamed":            mutate("repo", "google_project_iam_member", func(a map[string]any) { a["principal"] = a["member"]; delete(a, "member") }),
		"role renamed":              mutate("repo", "google_project_iam_member", func(a map[string]any) { a["roles"] = a["role"]; delete(a, "role") }),
		"bucket attributes renamed": mutate("installation", "google_storage_bucket", func(a map[string]any) { delete(a, "public_access_prevention") }),
		"custom role id renamed":    mutate("installation", "google_project_iam_custom_role", func(a map[string]any) { a["id"] = a["role_id"]; delete(a, "role_id") }),
	} {
		t.Run(name, func(t *testing.T) {
			if got := goldenCover(listed...).NotCovered(p, nil); len(got) == 0 {
				t.Fatal("a plan of a drifted shape is covered")
			}
		})
	}
}

// The Firebase root of a same-project layout (the Firebase project is the
// installation's own: fugaro-dev style), planned for real: one project, no
// second one in Cover.Projects, and none of the APIs the installation root
// enables (skip_apis).
func TestGoldenSameProjectFirebasePlan(t *testing.T) {
	p := goldenPlan(t, "firebase-same-project")
	cover := Cover{Projects: []string{"proj-1234"}, Registry: "us-east5-docker.pkg.dev", Region: "us-east5", Listed: []string{"user:owner@example.com"}}
	if got := cover.NotCovered(p, nil); len(got) != 0 {
		t.Fatalf("a real same-project firebase plan is not covered: %q", got)
	}
	var members, services int
	for _, rc := range p.ResourceChanges {
		if !slices.Equal(rc.Change.Actions, []string{"create"}) {
			t.Errorf("%s: actions %v, want a fresh create plan", rc.Address, rc.Change.Actions)
		}
		if proj := str(rc.Change.After["project"]); proj != "proj-1234" {
			t.Errorf("%s: project = %q, want the installation's own proj-1234", rc.Address, proj)
		}
		switch rc.Type {
		case "google_project_service":
			services++
			if s := str(rc.Change.After["service"]); s == "cloudresourcemanager.googleapis.com" || s == "iam.googleapis.com" {
				t.Errorf("%s: the Firebase root enables %s, which the installation root owns", rc.Address, s)
			}
		case "google_project_iam_member":
			members++
			if str(rc.Change.After["member"]) == "" || str(rc.Change.After["role"]) == "" {
				t.Errorf("%s: member or role is not a plain value", rc.Address)
			}
		}
	}
	if members < 5 || services < 5 {
		t.Errorf("only %d iam members and %d services in the plan", members, services)
	}
	// The plan is covered only for the run it was made for.
	for name, c := range map[string]Cover{
		"the owner not on the review screen": {Projects: cover.Projects, Registry: cover.Registry, Region: cover.Region},
		"another project":                    {Projects: []string{"other"}, Registry: cover.Registry, Region: cover.Region, Listed: cover.Listed},
	} {
		if got := c.NotCovered(p, nil); len(got) == 0 {
			t.Errorf("covered for %s", name)
		}
	}
}

// The import variants (*-adopt.plan.json) are the real goldens with chosen
// creates turned into what Terraform emits for a matching import (jq, in
// scripts/gen-golden-plans.sh: a real import plan needs the live resource).
// Their addresses are the plan's own, so Cover's attribute and custom role
// checks run on them as on the fresh plans.
var adoptVariants = []struct {
	name, golden string
	cover        Cover
	imports      []ImportKey
}{
	{"installation-adopt", "installation", goldenCover(), []ImportKey{
		{"module.installation.google_storage_bucket.runs", "proj-1234/fugaro-runs-proj-1234"},
		{"module.installation.google_project_iam_custom_role.launcher", "projects/proj-1234/roles/fugaroLauncher"},
	}},
	{"repo-adopt", "repo", goldenCover("user:launcher@example.com", "user:operator@example.com"), []ImportKey{
		{`module.repo.google_secret_manager_secret.this["github-app-key"]`, "projects/proj-1234/secrets/fugaro-acme-webapp-github-app-key-35b331db19bcc682"},
		{`module.repo.module.workflow["api"].google_service_account.job`, "projects/proj-1234/serviceAccounts/fugaro-acme-webapp-ap-7daad322@proj-1234.iam.gserviceaccount.com"},
	}},
	{"firebase-adopt", "firebase", goldenCover("user:launcher@example.com", "user:operator@example.com", "user:extra@example.com", "user:owner@example.com", "group:editors@example.com"), []ImportKey{
		{"module.firebase.google_firebase_database_instance.this", "projects/aurora-fp/locations/us-central1/instances/aurora-fp-default-rtdb"},
		{"module.firebase.google_apikeys_key.web", "projects/aurora-fp/locations/global/keys/fugaro-web"},
		{"module.firebase.google_service_account.signer", "projects/aurora-fp/serviceAccounts/fugaro-token-signer@aurora-fp.iam.gserviceaccount.com"},
		{"module.firebase.google_project_iam_custom_role.token_minter", "projects/aurora-fp/roles/fugaroTokenMinter"},
	}},
}

func TestGoldenAdoptVariants(t *testing.T) {
	for _, v := range adoptVariants {
		t.Run(v.name, func(t *testing.T) {
			p := goldenPlan(t, v.name)
			// The imports, and only they, are no-op rows with an importing ID;
			// the rest of the plan is the fresh create plan.
			got := map[string]string{}
			for _, rc := range p.ResourceChanges {
				if rc.Change.Importing != nil {
					got[rc.Address] = rc.Change.Importing.ID
					if !slices.Equal(rc.Change.Actions, []string{"no-op"}) || !reflect.DeepEqual(rc.Change.Before, rc.Change.After) {
						t.Errorf("%s: actions %v, before == after %v", rc.Address, rc.Change.Actions, reflect.DeepEqual(rc.Change.Before, rc.Change.After))
					}
				} else if !slices.Equal(rc.Change.Actions, []string{"create"}) {
					t.Errorf("%s: actions %v, want create", rc.Address, rc.Change.Actions)
				}
			}
			if len(got) != len(v.imports) {
				t.Fatalf("importing %v, want %v", got, v.imports)
			}
			for _, k := range v.imports {
				if got[k.Address] != k.ID {
					t.Errorf("%s imports %q, want %q", k.Address, got[k.Address], k.ID)
				}
			}
			if out := v.cover.NotCovered(p, v.imports); len(out) != 0 {
				t.Fatalf("the variant is not covered with its discovery's list: %q", out)
			}
			if out := v.cover.NotCovered(p, nil); len(out) != len(v.imports) {
				t.Errorf("with an empty list %d not covered, want %d: %q", len(out), len(v.imports), out)
			}
			for i, k := range v.imports {
				badID := slices.Clone(v.imports)
				badID[i].ID += "x"
				if out := v.cover.NotCovered(p, badID); len(out) != 1 || !strings.HasPrefix(out[0], k.Address) {
					t.Errorf("%s: one ID changed gives %q", k.Address, out)
				}
				badAddr := slices.Clone(v.imports)
				badAddr[i].Address += "x"
				if out := v.cover.NotCovered(p, badAddr); len(out) != 1 || !strings.HasPrefix(out[0], k.Address) {
					t.Errorf("%s: one address changed gives %q", k.Address, out)
				}
			}
		})
	}
}

// The attribute and custom role checks run on imported resources: an import
// of a role with an extra permission, or of a key with a wider restriction,
// is not covered (the variants are edited in memory, not committed twice).
func TestGoldenAdoptVariantsStillCheckAttributes(t *testing.T) {
	edit := func(name, address string, f func(a map[string]any)) (*Plan, ImportKey) {
		p := goldenPlan(t, name)
		for _, rc := range p.ResourceChanges {
			if rc.Address == address {
				f(rc.Change.After)
				f(rc.Change.Before)
				return p, ImportKey{address, rc.Change.Importing.ID}
			}
		}
		t.Fatalf("%s has no %s", name, address)
		return nil, ImportKey{}
	}
	byName := map[string]int{}
	for i, v := range adoptVariants {
		byName[v.name] = i
	}
	for name, tc := range map[string]struct {
		variant, address string
		f                func(a map[string]any)
	}{
		"launcher role with an extra permission": {"installation-adopt", "module.installation.google_project_iam_custom_role.launcher", func(a map[string]any) {
			a["permissions"] = append(a["permissions"].([]any), "resourcemanager.projects.setIamPolicy")
		}},
		"token minter role with an extra permission": {"firebase-adopt", "module.firebase.google_project_iam_custom_role.token_minter", func(a map[string]any) {
			a["permissions"] = append(a["permissions"].([]any), "resourcemanager.projects.setIamPolicy")
		}},
		"web key with a third api target": {"firebase-adopt", "module.firebase.google_apikeys_key.web", func(a map[string]any) {
			r := a["restrictions"].([]any)[0].(map[string]any)
			r["api_targets"] = append(r["api_targets"].([]any), map[string]any{"methods": nil, "service": "firebasedatabase.googleapis.com"})
		}},
		"runs bucket without public access prevention": {"installation-adopt", "module.installation.google_storage_bucket.runs", func(a map[string]any) {
			a["public_access_prevention"] = "inherited"
		}},
	} {
		t.Run(name, func(t *testing.T) {
			v := adoptVariants[byName[tc.variant]]
			p, _ := edit(tc.variant, tc.address, tc.f)
			out := v.cover.NotCovered(p, v.imports)
			if len(out) != 1 || !strings.HasPrefix(out[0], tc.address) {
				t.Fatalf("got %q, want only %s not covered", out, tc.address)
			}
		})
	}
}

// What the script writes into a variant's changes has the field set real
// terraform emits for an import (testdata/plan_import.json, made by
// real_terraform_test.go with an import block), so the variants cannot drift
// from the plan JSON the classifier reads in production.
func TestAdoptVariantShapeMatchesRealTerraform(t *testing.T) {
	keys := func(raw []byte, pick func(rc map[string]any) bool) (change, importing []string) {
		var doc struct {
			ResourceChanges []map[string]any `json:"resource_changes"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		for _, rc := range doc.ResourceChanges {
			ch := rc["change"].(map[string]any)
			if ch["importing"] == nil || !pick(rc) {
				continue
			}
			for k := range ch {
				if k == "after_identity" { // set by newer providers for resources with an identity; the fixture's terraform_data has none
					continue
				}
				change = append(change, k)
			}
			for k := range ch["importing"].(map[string]any) {
				importing = append(importing, k)
			}
			slices.Sort(change)
			slices.Sort(importing)
			return change, importing
		}
		t.Fatal("no importing change")
		return nil, nil
	}
	realRaw, err := os.ReadFile(filepath.Join("testdata", "plan_import.json"))
	if err != nil {
		t.Fatal(err)
	}
	wantChange, wantImporting := keys(realRaw, func(map[string]any) bool { return true })
	for _, v := range adoptVariants {
		raw, err := os.ReadFile(filepath.Join("testdata", "golden", v.name+".plan.json"))
		if err != nil {
			t.Fatal(err)
		}
		gotChange, gotImporting := keys(raw, func(map[string]any) bool { return true })
		if !slices.Equal(gotChange, wantChange) {
			t.Errorf("%s: change fields %v, real terraform has %v", v.name, gotChange, wantChange)
		}
		if !slices.Equal(gotImporting, wantImporting) {
			t.Errorf("%s: importing fields %v, real terraform has %v", v.name, gotImporting, wantImporting)
		}
	}
}

// The installation golden is the one real plan of what Task 1.5 adds to the
// module, so TestGoldenPlansAreCovered is only a test of the deployer if the
// deployer is in it: a golden left stale (no deployer account, roles or
// bindings) would pass that test without reading any of them. This pins that
// it carries the account, all eight roles (with the pinned permission lists),
// all eight project bindings with their literal roles and each conditioned
// binding's exact condition, and — beside the deployer roles' creation — a
// non-project grant whose role is computed (history_runner's), the shape the
// computed-role refusal must admit. It then breaks each of the golden's
// conditioned bindings in turn and requires the cover to refuse that binding
// alone, so the condition check runs against the real plan's shape and not only
// against hand-written fixtures.
//
// The conditioned roles and their bindings are gated off by default
// (managed_deployer_scoped, deployer.tf's header), so they are read from
// installation-managed, the same root planned with the gate open; the default
// golden must carry everything else of the deployer and none of the fourteen.
func TestGoldenInstallationPlanCarriesTheDeployer(t *testing.T) {
	const mod = "module.installation."
	def := goldenPlan(t, "installation")
	defAddr := map[string]bool{}
	for _, rc := range def.ResourceChanges {
		defAddr[rc.Address] = true
	}
	for _, label := range deployerRoleLabel {
		for _, kind := range []string{"google_project_iam_custom_role.", "google_project_iam_member."} {
			for _, a := range []string{mod + kind + label, mod + kind + label + "[0]"} {
				if defAddr[a] {
					t.Errorf("the default installation golden plans %s, which is gated off unless managed_deployer_scoped is set", a)
				}
			}
		}
	}
	for _, addr := range []string{"google_service_account.fugaro_deployer", "google_project_iam_custom_role.fugaro_deployer", "google_project_iam_member.fugaro_deployer"} {
		if !defAddr[mod+addr] {
			t.Errorf("the default installation golden has no %s: the account and its unconditioned role are not gated", addr)
		}
	}

	p := goldenPlan(t, "installation-managed")
	byAddr := map[string]ResourceChange{}
	for _, rc := range p.ResourceChanges {
		byAddr[rc.Address] = rc
	}
	need := func(addr string) ResourceChange {
		t.Helper()
		rc, ok := byAddr[mod+addr]
		if !ok {
			t.Fatalf("the installation-managed golden has no %s: regenerate it with scripts/gen-golden-plans.sh", addr)
		}
		if !slices.Equal(rc.Change.Actions, []string{"create"}) {
			t.Fatalf("%s: actions %v, want create", addr, rc.Change.Actions)
		}
		return rc
	}
	if got := str(need("google_service_account.fugaro_deployer").Change.After["account_id"]); got != DeployerAccountID {
		t.Errorf("the deployer account's ID is %q, want %q", got, DeployerAccountID)
	}
	// roleID -> the golden address its custom role has. One role per service,
	// each addressed by the module's own label.
	roleAddr := map[string]string{"google_project_iam_custom_role.fugaro_deployer": DeployerRole}
	memberAddr := map[string]string{"google_project_iam_member.fugaro_deployer": DeployerRole}
	for role, label := range deployerRoleLabel {
		roleAddr["google_project_iam_custom_role."+label+"[0]"] = role
		memberAddr["google_project_iam_member."+label+"[0]"] = role
	}
	for addr, id := range roleAddr {
		rc := need(addr)
		if got := str(rc.Change.After["role_id"]); got != id {
			t.Errorf("%s: role_id %q, want %q", addr, got, id)
		}
		var got []string
		for _, x := range rc.Change.After["permissions"].([]any) {
			got = append(got, x.(string))
		}
		slices.Sort(got)
		want := slices.Clone(RolePermissions[id])
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: the golden's permissions are not RolePermissions[%q]", addr, id)
		}
	}
	member := "serviceAccount:" + DeployerAccount("proj-1234")
	for addr, id := range memberAddr {
		rc := need(addr)
		if unknown(rc.Change, "role") || str(rc.Change.After["role"]) != "projects/proj-1234/roles/"+id {
			t.Errorf("%s: role %v, want the literal projects/proj-1234/roles/%s", addr, rc.Change.After["role"], id)
		}
		if got := str(rc.Change.After["member"]); got != member {
			t.Errorf("%s: member %q, want %q", addr, got, member)
		}
		want, _ := DeployerConditionExpression("proj-1234", id)
		conds := objects(rc.Change.After["condition"])
		if id == DeployerRole {
			if len(conds) != 0 {
				t.Errorf("%s: the unconditioned binding carries a condition %v", addr, conds)
			}
			continue
		}
		if len(conds) != 1 || str(conds[0]["title"]) != DeployerConditionTitle || str(conds[0]["expression"]) != want {
			t.Errorf("%s: the binding's condition is not exactly %s on the managed prefix for %s:\n%v\nwant\n%s", addr, DeployerConditionTitle, id, conds, want)
		}
	}
	// The other side of the computed-role refusal: a computed role on a grant
	// that is not a project binding, planned beside the deployer roles.
	var computedNonProject bool
	for _, rc := range p.ResourceChanges {
		if strings.HasSuffix(rc.Type, "_iam_member") && rc.Type != "google_project_iam_member" && unknown(rc.Change, "role") {
			computedNonProject = true
		}
	}
	if !computedNonProject {
		t.Error("the installation golden has no non-project grant with a computed role, so the golden test no longer shows that refusal is scoped to project bindings")
	}

	// Each of the golden's own conditioned bindings, with its condition
	// removed, widened, and replaced by another service's: each must be refused
	// by address, and the refusal must name the binding that was tampered with
	// — a fence that stops being read on one service is a hole on that service
	// alone, so a test that only tampered with one of them would not see it.
	for _, role := range DeployerServiceRoles() {
		label := deployerRoleLabel[role]
		addr := mod + "google_project_iam_member." + label + "[0]"
		// A condition that is a real one, and not this binding's: storage's
		// own for any other service, and the Cloud Run job's for storage.
		other := DeployerStorageRole
		if role == DeployerStorageRole {
			other = DeployerRunJobRole
		}
		otherExpr, _ := DeployerConditionExpression("proj-1234", other)
		for name, cond := range map[string]any{
			"no condition":                []any{},
			"widened condition":           []any{map[string]any{"title": DeployerConditionTitle, "expression": "true", "description": nil}},
			"another service's condition": []any{map[string]any{"title": DeployerConditionTitle, "expression": otherExpr, "description": nil}},
		} {
			t.Run(role+"/"+name, func(t *testing.T) {
				var q Plan
				b, _ := json.Marshal(p)
				if err := json.Unmarshal(b, &q); err != nil {
					t.Fatal(err)
				}
				found := false
				for i, rc := range q.ResourceChanges {
					if rc.Address == addr {
						found = true
						q.ResourceChanges[i].Change.After["condition"] = cond
					}
				}
				if !found {
					t.Fatalf("the installation-managed golden has no %s: regenerate it with scripts/gen-golden-plans.sh", addr)
				}
				got := goldenCover().NotCovered(&q, nil)
				if len(got) != 1 || !strings.Contains(got[0], role) {
					t.Fatalf("the golden with %s's condition changed (%s): %q, want that binding alone refused", role, name, got)
				}
			})
		}
	}
}

// TestTheCoordinatorIsInTheOptInGoldensOnly: the coordinator is the owner's
// opt-in (P5, the security review's MAJOR-1), so the goldens of the default
// state — what every existing installation plans — hold no coordinator
// resource at all, and the opt-in goldens hold exactly the ones below.
//
// installation-credentials opts in too since BB5, and with the job off: the
// credentials service's tenth environment entry is the coordinator account's
// email, rendered from the account itself, so that fixture names the opt-in to
// put the entry and its value on a real plan (TestGoldenCredentialsServiceCarriesItsNames).
// The account arrives with the entry, which is the whole of what the two
// resources there are; the job, its schedule and its App key need the Firebase
// root's outputs and a deploy_job no fixture of the service's state sets.
func TestTheCoordinatorIsInTheOptInGoldensOnly(t *testing.T) {
	want := map[string][]string{
		"installation-coordinator": {
			"module.installation.google_cloud_run_v2_job.coordinator[0]",
			"module.installation.google_cloud_run_v2_job_iam_member.coordinator_runner[0]",
			"module.installation.google_cloud_scheduler_job.coordinator_sweep[0]",
			"module.installation.google_secret_manager_secret_iam_member.coordinator_app_key[0]",
			"module.installation.google_service_account.coordinator[0]",
			"module.installation.google_storage_bucket_iam_member.coordinator_runs_reader[0]",
		},
		"installation-credentials": {
			"module.installation.google_cloud_run_v2_service_iam_member.credentials_coordinator[0]",
			"module.installation.google_service_account.coordinator[0]",
			"module.installation.google_storage_bucket_iam_member.coordinator_runs_reader[0]",
		},
		"firebase-coordinator": {"module.firebase.google_project_iam_member.coordinator_database[0]"},
	}
	for _, name := range []string{"installation", "installation-accounts", "installation-managed", "installation-credentials", "installation-review", "installation-adopt",
		"installation-coordinator", "installation-viewers", "firebase", "firebase-same-project", "firebase-adopt", "firebase-coordinator", "firebase-viewers",
		"installation-catalog-add-repo"} {
		var got []string
		for _, rc := range goldenPlan(t, name).ResourceChanges {
			if strings.Contains(rc.Address, "coordinator") {
				got = append(got, rc.Address)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, want[name]) {
			t.Errorf("%s plans the coordinator resources %v, want %v", name, got, want[name])
		}
	}
}

// viewerMembers are the two members the viewer fixtures name (one person, one
// group, internal/infra's installation-viewers and firebase-viewers
// tfvars), and the only members in any golden that hold a viewer's grants.
const (
	viewerPerson = "user:viewer@example.com"
	viewerGroup  = "group:auditors@example.com"
)

var viewerMembers = []string{viewerGroup, viewerPerson}

// viewerGrants is every change of golden's plan that names a viewer member, by
// address, with the role it carries. An address that names one is a grant to
// them: the modules key every member resource by the member's own value, so the
// set of these is the whole of what that plan gives a viewer.
func viewerGrants(t *testing.T, golden string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, rc := range goldenPlan(t, golden).ResourceChanges {
		for _, m := range viewerMembers {
			if strings.Contains(rc.Address, m) {
				got[rc.Address] = str(rc.Change.After["role"])
			}
		}
	}
	return got
}

// viewerGrantsWithConditions is viewerGrants with each grant's IAM condition:
// the plan spells a grant bound under no condition as an empty list.
func viewerGrantsWithConditions(t *testing.T, golden string) map[string][]any {
	t.Helper()
	got := map[string][]any{}
	for _, rc := range goldenPlan(t, golden).ResourceChanges {
		for _, m := range viewerMembers {
			if strings.Contains(rc.Address, m) {
				conds, _ := rc.Change.After["condition"].([]any)
				got[rc.Address] = conds
			}
		}
	}
	return got
}

// The viewer gets no token-minter role (roles.md §8 R1). The minter is what
// makes a person's identity a claim the database's rules read, so a viewer who
// held it could mint anyone the Firebase project's people — the launcher's and
// operator's own identities included — and the read-only list would be a
// courtesy: the Firebase root granted it to local.people, which is the
// launchers and the operators, and the viewer list was deliberately not part of
// it. LM18 took the row out of the module (launcher-does-not-mint), so the scan
// below is a scan of a plan with no such row at all: it reads the plan as it is
// and would name a viewer the moment a row comes back with one in it.
//
// Fails when a row the signer account holds names a viewer — the shape
// local.people widened to local.readers would take, which is the one change
// this test exists to refuse.
func TestViewerGetsNoMinterRole(t *testing.T) {
	if got := viewerGrants(t, "firebase-viewers"); len(got) == 0 {
		t.Fatal("the firebase-viewers golden grants a viewer nothing: this test can no longer read it")
	}
	var minted []string
	for _, rc := range goldenPlan(t, "firebase-viewers").ResourceChanges {
		if !strings.Contains(rc.Address, "google_service_account_iam_member.minter[") {
			continue
		}
		for _, m := range viewerMembers {
			if strings.Contains(rc.Address, m) {
				minted = append(minted, rc.Address)
			}
		}
	}
	if len(minted) > 0 {
		t.Errorf("the Firebase root mints for a viewer: %v; a viewer must not be able to claim an identity, roles.md §4", minted)
	}
	// The people who run are still in this plan's own people list — the
	// database read local.readers resolves is granted to them by name — so the
	// absence above is the viewer's and not a golden that lists no people at
	// all. It is the launchers' and operators' rows it reads, which is the list
	// the minter row was built from.
	for _, m := range []string{"user:launcher@example.com", "user:operator@example.com"} {
		want := `module.firebase.google_project_iam_member.viewer["` + m + `"]`
		var found bool
		for _, rc := range goldenPlan(t, "firebase-viewers").ResourceChanges {
			if rc.Address == want {
				found = true
			}
		}
		if !found {
			t.Errorf("the firebase-viewers golden has no %s: the people's own read is the list the minter row was built from, and without it the viewer's absence above reads against nothing", want)
		}
	}
}

// The viewer gets no job-runner role and no launch surface at all (roles.md §8
// R1, §4): no fugaroJobRunner, no roles/run.invoker on a job, no launcher role,
// no serviceAccountUser and no secretAccessor. A viewer reads a run; starting
// one, acting as its account and reading a secret's value are the launcher's
// and the job's, and the installation root is where each of them is granted.
//
// Fails when the installation module writes a viewer's grant through one of
// those resources.
func TestViewerGetsNoJobRunner(t *testing.T) {
	got := viewerGrants(t, "installation-viewers")
	if len(got) == 0 {
		t.Fatal("the installation-viewers golden grants a viewer nothing: this test can no longer read it")
	}
	for addr, role := range got {
		if strings.HasPrefix(role, "roles/run.") || role == "projects/proj-1234/roles/fugaroJobRunner" ||
			role == "projects/proj-1234/roles/fugaroLauncher" || role == "roles/iam.serviceAccountUser" ||
			role == "roles/secretmanager.secretAccessor" || strings.HasPrefix(role, "projects/proj-1234/roles/fugaroBuild") {
			t.Errorf("%s grants a viewer %q: a viewer launches nothing and reads no secret, roles.md §4", addr, role)
		}
	}
	// The launch surface itself is in this plan — the root creates the job
	// runner's role, which is what a launcher is granted on each job — so the
	// viewer's absence above is the viewer's, and not a module that was handed
	// no launcher and no job either.
	var runner bool
	for _, rc := range goldenPlan(t, "installation-viewers").ResourceChanges {
		if rc.Address != "module.installation.google_project_iam_custom_role.job_runner" {
			continue
		}
		runner = true
		var perms []string
		for _, p := range rc.Change.After["permissions"].([]any) {
			perms = append(perms, p.(string))
		}
		if !slices.Contains(perms, "run.jobs.run") {
			t.Errorf("the installation-viewers golden's job runner role holds %v: it is the launch surface this test reads the viewer's absence against", perms)
		}
	}
	if !runner {
		t.Error("the installation-viewers golden creates no job runner role: the plan this test reads the viewer's absence against is not the installation's")
	}
}

// The viewer's cloud grants are roles.md §4's list and nothing else (RS4 of
// docs/roles-scopes/implementation-plan.md): the read-only job role on the
// project, the runs-bucket read (D683: objectViewer on the whole bucket, under
// no condition, because listing needs storage.objects.list, which a condition
// on an object's name cannot grant), the isolated log view (D684) and the
// Firebase project's reads: the database, the spend history, and the
// serviceusage consumer that history's Firestore call needs. The two goldens
// whose fixtures name a viewer
// are the only plans that carry any of it — an installation with an empty
// viewer list applies exactly today's plan (roles.md §8 R1) — and each plan's
// set of changes naming a viewer member is exact, so a grant nobody wrote down
// here fails this test rather than passing unseen. That exactness is the point
// of the list: no job_runner, no token minter, no state bucket, no
// secretAccessor, and no grant of any other role to a viewer.
//
// The positive half is what the modules define: a viewer's read is the row
// roles.md §4 names, on the resource the grant is the module's own (the
// project role, the runs bucket, the log view, the Firebase project's
// reads).
func TestGoldenViewerPlans(t *testing.T) {
	named := viewerGrants
	for _, c := range []struct {
		golden string
		// module is the root's own module prefix: each golden's plan holds the
		// changes of its own root alone, so the two roots' halves are two
		// goldens and neither plan can carry the other's.
		module string
		roles  map[string]string
	}{
		{"installation-viewers", "module.installation", map[string]string{
			// The read-only job role: the fugaroLauncher role minus
			// run.executions.cancel, so a viewer reads a run and its
			// execution and cannot cancel one.
			"google_project_iam_member.viewer": "projects/proj-1234/roles/" + ViewerRole,
			// The whole-bucket read, through the resource the launchers read
			// the bucket through: one role, one bucket, one set of bindings.
			"google_storage_bucket_iam_member.runs_reader": "roles/storage.objectViewer",
			// The isolated log view (D684), through the members resource the
			// launchers and operators read their runs' logs through.
			"google_logging_log_view_iam_member.runs": "roles/logging.viewAccessor",
		}},
		{"firebase-viewers", "module.firebase", map[string]string{
			"google_project_iam_member.viewer":           "roles/firebasedatabase.viewer",
			"google_project_iam_member.datastore_viewer": "roles/datastore.viewer",
			// The Firestore client's quota project, which the spend
			// history's read needs: the same set as datastore.viewer, the
			// viewer included, because a datastore.viewer without it is a
			// read Firestore refuses.
			"google_project_iam_member.usage_consumer": "roles/serviceusage.serviceUsageConsumer",
		}},
	} {
		t.Run(c.golden, func(t *testing.T) {
			want := map[string]string{}
			for typ, role := range c.roles {
				for _, m := range viewerMembers {
					want[c.module+"."+typ+`["`+m+`"]`] = role
				}
			}
			got := named(t, c.golden)
			for addr, role := range want {
				if got[addr] != role {
					t.Errorf("%s: %s is not in the plan with role %q (it carries %q)", c.golden, addr, role, got[addr])
				}
				delete(got, addr)
			}
			for addr, role := range got {
				t.Errorf("%s: %s grants %q to a viewer, and roles.md §4 names no such grant", c.golden, addr, role)
			}
			// No viewer's grant is conditioned, which is D683's answer for
			// the one that could be: a condition narrows what an object's
			// name may be, and listing the bucket needs
			// storage.objects.list, which a condition on an object's name
			// cannot grant — so a conditioned read is either a viewer who
			// cannot list or a bucket the cover refuses outright.
			for addr, conds := range viewerGrantsWithConditions(t, c.golden) {
				if len(conds) > 0 {
					t.Errorf("%s: %s binds a viewer under a condition (%v), and roles.md D683 answers the bucket read with no condition", c.golden, addr, conds)
				}
			}
		})
	}

	// The role resource itself: the launcher's permissions minus
	// run.executions.cancel and no other. RolePermissions pins the same list
	// for the cover, and TestViewerRoleHasNoCancelPermission reads the two
	// against each other.
	var role *ResourceChange
	for _, rc := range goldenPlan(t, "installation-viewers").ResourceChanges {
		if rc.Address == "module.installation.google_project_iam_custom_role.fugaro_viewer[0]" {
			change := rc
			role = &change
		}
	}
	if role == nil {
		t.Fatal("installation-viewers plans no module.installation.google_project_iam_custom_role.fugaro_viewer[0]: the viewer's read-only job role is not defined")
	}
	if got := str(role.Change.After["role_id"]); got != ViewerRole {
		t.Errorf("the viewer's role carries role_id %q, want %q", got, ViewerRole)
	}
	var got []string
	for _, p := range role.Change.After["permissions"].([]any) {
		got = append(got, p.(string))
	}
	if want := slices.Sorted(slices.Values(RolePermissions[ViewerRole])); !slices.Equal(slices.Sorted(slices.Values(got)), want) {
		t.Errorf("the viewer's role holds %v, want %v", got, want)
	}
}
