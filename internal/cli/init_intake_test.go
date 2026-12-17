package cli

//fugaro:labels init

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/workspace"
)

// The secrets intake on its own (docs/intake-standalone, plan task T1;
// D3770-D3773). The intake is a subcommand of the same released image as the
// credentials service and reads no bundle and no database, so `fugaro update`
// deploys it, moves its image and fills its audience on every installation —
// including the ones the credentials service cannot be deployed on at all,
// which is now the one with no Firebase backend (R2's declined run: there the
// intake is planned and not deployed, TestDeclinedApplySaysTheIntakeIsPlanned).
//
// The tfvars carrying an intake and no credentials_service are still an INPUT
// these tests start from — the state a run of an earlier release left, and the
// one the deploy path never reached before this task — but it is no longer an
// output of anything: since T9 of docs/credentials-identity-repo a run deploys
// the credentials service, with its job table empty, on every installation that
// names a Firebase backend, whether or not that installation has enrolled a
// repository. A fixture here whose run reaches the deploy therefore has the
// run's own block in its tfvars afterwards, and its outputs carry the service
// (credentialsOutputs).

// withoutRepositoryWorkflows rewrites the rig's one repository so it names no
// workflow: the config that derives an EMPTY job table (T9 of
// docs/credentials-identity-repo), which the module admits and which binds a
// service that admits nobody. Before T9 this was an installation the
// credentials service could not be deployed on at all; now it is one the
// service arrives on with no row, and the intake needs no such table either
// way (IntakeSpec).
func withoutRepositoryWorkflows(t *testing.T, r *imagesRig) {
	t.Helper()
	before := readFileString(t, r.cfg)
	after := strings.Replace(before, credentialsRigRepoLine,
		"  acme/sandbox: { provider: bitbucket, base_branch: master }", 1)
	if after == before {
		t.Fatalf("the rig's config does not carry the repository line this fixture replaces:\n%s", before)
	}
	if err := os.WriteFile(r.cfg, []byte(after), 0o600); err != nil {
		t.Fatal(err)
	}
}

// intakeOnlyOutputs makes the installation root's `terraform output -json`
// answer carry the intake and nothing else the two cloud services answer with.
// It is the answer of a run that applied nothing — the declined run, whose
// intake block is planned rather than written (TestDeclinedApplySaysTheIntake-
// IsPlanned) — and no run of this release leaves it for one that deployed,
// because the service is deployed wherever the intake is.
func intakeOnlyOutputs(t *testing.T, r *imagesRig) {
	t.Helper()
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
		"intake": intakeServiceOutput(),
	})}
	r.save(t)
}

// intakeEntry is the intake block the installation root's tfvars carry after a
// run.
func intakeEntry(t *testing.T, r *imagesRig) map[string]any {
	t.Helper()
	block, _ := r.tfvars(t)["intake"].(map[string]any)
	if block == nil {
		t.Fatalf("the installation's tfvars carry no intake: %v", r.tfvars(t))
	}
	return block
}

// seedBothServices writes the installation root's tfvars in the state a run of
// this release leaves behind: the credentials service's block with its own
// audience (seedCredentialsService) and the intake's beside it, with ITS
// audience and the people the caller names — the two writes a later run of the
// same release has nothing to fill.
func seedBothServices(t *testing.T, r *imagesRig, image string, people []string) {
	t.Helper()
	seedCredentialsService(t, r, image)
	path := filepath.Join(r.root(), infra.VarsFile)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	vars, err := infra.SetIntake(b, infra.Intake(image))
	if err != nil {
		t.Fatal(err)
	}
	if vars, err = infra.SetIntakeURL(vars, intakeServiceURL); err != nil {
		t.Fatal(err)
	}
	if vars, err = infra.SetIntakePeople(vars, people); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, vars, 0o600); err != nil {
		t.Fatal(err)
	}
}

// withoutABudgetDatabase rewrites the rig's config so it records no database:
// the state R2's no-flag arm answers with a line rather than creating one, and
// the arm whose declined line the intake's own fill reads (sayIntakePlanned).
// The rest of the run carries on exactly as it does on a project whose owner
// must create the database first — that is the whole point of the line.
func withoutABudgetDatabase(t *testing.T, r *imagesRig) {
	t.Helper()
	before := readFileString(t, r.cfg)
	recorded := "budget: { mode: observe, per_run_usd: 5, firebase_project: " + fpID + ", rtdb_url: " + r.db.URL + " }\n"
	after := strings.Replace(before, recorded, "budget: { mode: observe, per_run_usd: 5 }\n", 1)
	if after == before {
		t.Fatalf("the rig's config does not carry the budget line this fixture rewrites:\n%s", before)
	}
	if err := os.WriteFile(r.cfg, []byte(after), 0o600); err != nil {
		t.Fatal(err)
	}
}

// seedStandaloneIntake writes the installation root's tfvars as an installation
// that has the intake alone leaves them: the block on image, with the address
// and the people the caller names.
func seedStandaloneIntake(t *testing.T, r *imagesRig, image, url string, people []string) {
	t.Helper()
	spec := infra.Intake(image)
	spec.URL = url
	spec.People = people
	b, err := json.Marshal(map[string]any{"intake": spec})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(r.root(), infra.VarsFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestUpdateDeploysTheIntakeWithNoRepositoryJob is the intake's half of the run
// that finds no service block, and its other half is T9's: a config that names
// no repository with a workflow derives an EMPTY job table, and the run deploys
// the service with it — `fugaro secrets` works on a project that has enrolled
// no repository at all, one `fugaro update` after it was created.
//
// The intake needs no fact of its own: it is a subcommand of the same released
// image and reads no bundle and no database (IntakeSpec), so its block is
// written in the same run and from the same pin.
func TestUpdateDeploysTheIntakeWithNoRepositoryJob(t *testing.T) {
	r := credentialsRig(t)
	withoutRepositoryWorkflows(t, r)
	r.setPlanAt(t, "installation", append(
		installationCredentialsPlan("create", r.credentialsRef()),
		installationServicePlan(intakeServiceShape(), "create", r.credentialsRef())...)...)
	credentialsOutputs(t, r)

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("an installation with no repository job for the credentials service could not be updated: %v\n%s", err, s)
	}
	// The table is the config's own fact and not a condition the service is
	// deployed under: it is empty, it renders as a list, and the service admits
	// nobody — which is the whole of what T9 changes for a project with no
	// repository (and never a null, which the module refuses).
	svc := credentialsServiceEntry(t, r)
	jobs, ok := svc["job_accounts"].([]any)
	if !ok || len(jobs) != 0 {
		t.Errorf("credentials_service.job_accounts = %v (a %T), want an empty list: the installation has enrolled no repository, and the service is deployed with a table that admits nobody\n%s", svc["job_accounts"], svc["job_accounts"], s)
	}
	intake := intakeEntry(t, r)
	if got := intake["image"]; got != r.credentialsRef() {
		t.Errorf("intake.image = %v, want %s: the block is created from this release's own verified pin, which is the binary the apply that creates the service runs\n%s", got, r.credentialsRef(), s)
	}
	if got := intake["service"]; got != infra.IntakeServiceName {
		t.Errorf("intake.service = %v, want %s", got, infra.IntakeServiceName)
	}
	if got := intake["url"]; got != intakeServiceURL {
		t.Errorf("intake.url = %v, want %s: the run's own apply created the service, so the audience fill puts the module's own output back on it\n%s", got, intakeServiceURL, s)
	}
	if got := svc["image"]; got != r.credentialsRef() {
		t.Errorf("credentials_service.image = %v, want %s: the two services are one pin of one image\n%s", got, r.credentialsRef(), s)
	}
}

// TestIntakeResolvesOnlyWhenStale: a block whose image is already this
// release's resolves nothing and writes nothing, and one naming the release
// behind resolves this release's image exactly once. The count is the whole
// assertion: resolving is the operator's own ADC spent on cosign and the
// registry, and the rule that keeps a converged installation off that network
// is that the recorded image is compared against this release before anything
// is asked for.
//
// Both services' blocks are seeded, which is the converged installation the
// count is about: an installation with the intake's block alone is one whose
// service is still to deploy, and that run spends its one resolve on the
// service it composes (TestUpdateMovesAStandaloneIntakesImage).
func TestIntakeResolvesOnlyWhenStale(t *testing.T) {
	t.Run("an up-to-date block resolves nothing", func(t *testing.T) {
		r := credentialsRig(t)
		withoutRepositoryWorkflows(t, r)
		r.setPlanAt(t, "installation", installationServicePlan(intakeServiceShape(), "create", r.credentialsRef())...)
		credentialsOutputs(t, r)
		seedBothServices(t, r, r.credentialsRef(), nil)

		out, errOut, err := executeStdin(t, "", "update")
		s := out + errOut
		if err != nil {
			t.Fatalf("the update failed: %v\n%s", err, s)
		}
		if r.resolveCalls != 0 || r.arCalls != 0 {
			t.Errorf("the update resolved %d image(s) and read %d back, want none: a block already on this release's image has nothing to resolve\n%s", r.resolveCalls, r.arCalls, s)
		}
		if got := intakeEntry(t, r)["image"]; got != r.credentialsRef() {
			t.Errorf("intake.image = %v, want the recorded block's %s left as it stands\n%s", got, r.credentialsRef(), s)
		}
	})
	t.Run("a stale block resolves this release's image", func(t *testing.T) {
		r := credentialsRig(t)
		withoutRepositoryWorkflows(t, r)
		r.setPlanAt(t, "installation", installationServicePlan(intakeServiceShape(), "create", r.credentialsRef())...)
		credentialsOutputs(t, r)
		seedBothServices(t, r, oldCredentialsRef("1.2.2"), nil)
		seedRepoClaimDeploy(t, r)

		out, errOut, err := executeStdin(t, "", "update")
		s := out + errOut
		if err != nil {
			t.Fatalf("the update failed: %v\n%s", err, s)
		}
		if r.resolveCalls != 1 {
			t.Errorf("resolve calls %d after one update, want 1: the stale blocks are moved onto this release's image by the run's own resolve\n%s", r.resolveCalls, s)
		}
		if got := intakeEntry(t, r)["image"]; got != r.credentialsRef() {
			t.Errorf("intake.image = %v, want %s: a block naming the release behind is moved forward, or the service keeps running the old binary\n%s", got, r.credentialsRef(), s)
		}
	})
}

// TestUpdateMovesAStandaloneIntakesImage: the move is not the credentials
// service's alone. moveCredentialsImage returns early on an installation whose
// tfvars carry no service block (recordedCredentialsImage answers nil), so an
// installation that has the intake alone is moved by the deployment step
// instead (ensureIntakeBlock's stale arm) — one run, the recorded image
// replaced by this release's verified pin, and the service's own block written
// beside it (T9: the deploy path is the one this state reaches).
func TestUpdateMovesAStandaloneIntakesImage(t *testing.T) {
	r := credentialsRig(t)
	withoutRepositoryWorkflows(t, r)
	r.setPlanAt(t, "installation", append(
		installationCredentialsPlan("create", r.credentialsRef()),
		installationServicePlan(intakeServiceShape(), "update", r.credentialsRef())...)...)
	credentialsOutputs(t, r)
	seedStandaloneIntake(t, r, oldCredentialsRef("1.2.2"), intakeServiceURL, nil)

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the update failed: %v\n%s", err, s)
	}
	intake := intakeEntry(t, r)
	if got := intake["image"]; got != r.credentialsRef() {
		t.Errorf("intake.image = %v, want %s: an installation the move's own step does not reach still has its intake moved onto this release's image\n%s", got, r.credentialsRef(), s)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != r.credentialsRef() {
		t.Errorf("credentials_service.image = %v, want %s: the run composed the block it found none of and put this release's verified pin in it\n%s", got, r.credentialsRef(), s)
	}
	if got := intake["url"]; got != intakeServiceURL {
		t.Errorf("intake.url = %v, want %s left as it stood: the move changes the image and nothing else\n%s", got, intakeServiceURL, s)
	}
}

// TestIntakeResolveFailureKeepsTheBlock: a resolve this run cannot make leaves
// the block exactly as it stands and prints one line, which is the deploy
// path's own answer to the same failure and the HARD RULE read at the intake:
// nothing is left stale (the block names the release it already named), the
// rest of the upgrade carries on, and the next run tries again.
func TestIntakeResolveFailureKeepsTheBlock(t *testing.T) {
	r := credentialsRig(t)
	withoutRepositoryWorkflows(t, r)
	r.setPlanAt(t, "installation", installationServicePlan(intakeServiceShape(), "update", r.credentialsRef())...)
	intakeOnlyOutputs(t, r)
	seedStandaloneIntake(t, r, oldCredentialsRef("1.2.2"), intakeServiceURL, nil)
	r.resolveErr = errors.New("the signature of dimipaun/fugaro-credentials:1.2.3-pinned did not verify")

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("an installation whose intake image could not be resolved could not be updated: %v\n%s", err, s)
	}
	// Both lines, and the intake's is the one under test: the same resolve
	// composes the service's block and moves the intake's, so one failure
	// leaves both where they were and says so twice (the deploy path's own
	// answer to the same failure).
	if !strings.Contains(s, "the credentials service is not deployed") {
		t.Errorf("the run said nothing about the service whose pin it could not resolve:\n%s", s)
	}
	if !strings.Contains(s, "the secrets intake is not deployed") {
		t.Errorf("the run said nothing about the intake it could not move:\n%s", s)
	}
	if got := intakeEntry(t, r)["image"]; got != oldCredentialsRef("1.2.2") {
		t.Errorf("intake.image = %v, want the recorded %s kept: a resolve that failed leaves the block as it stands rather than writing a digest nothing verified\n%s", got, oldCredentialsRef("1.2.2"), s)
	}
}

// TestUpdateFillsAStandaloneIntakesAudienceAndPeople is the fill on the
// installation this task is about (R4): the intake's audience is written in the
// run that gives it its block, and the roster's people ride the same write.
// Before this task the fill was the deploy path's alone, and an installation
// whose intake arrived without the service had no audience at all.
//
// The two blocks are read independently on purpose: the repository roots read
// the credentials service's output to decide whether their jobs mount a model
// credential, so each block's address is its own write and neither is derived
// from the other's presence.
func TestUpdateFillsAStandaloneIntakesAudienceAndPeople(t *testing.T) {
	t.Run("the intake's url is written in the run that deploys the service", func(t *testing.T) {
		r := credentialsRig(t)
		withoutRepositoryWorkflows(t, r)
		r.setPlanAt(t, "installation", append(
			installationCredentialsPlan("create", r.credentialsRef()),
			installationServicePlan(intakeServiceShape(), "create", r.credentialsRef())...)...)
		credentialsOutputs(t, r)

		out, errOut, err := executeStdin(t, "", "update")
		s := out + errOut
		if err != nil {
			t.Fatalf("the update failed: %v\n%s", err, s)
		}
		if got := intakeEntry(t, r)["url"]; got != intakeServiceURL {
			t.Errorf("intake.url = %v, want %s: the fill is the only write that puts the module's own address on the revision, and it is not gated on the service's block\n%s", got, intakeServiceURL, s)
		}
		if want := "the secrets intake's audience is its own URL: " + intakeServiceURL; !strings.Contains(s, want) {
			t.Errorf("the run did not report the intake's own audience (%q):\n%s", want, s)
		}
		// And the service the same run created has its own address: two blocks,
		// two writes, each from the module's own output.
		if got := credentialsServiceEntry(t, r)["url"]; got != credentialsServiceURL {
			t.Errorf("credentials_service.url = %v, want %s: the same fill writes the service's own audience in the run that created it\n%s", got, credentialsServiceURL, s)
		}
	})
	t.Run("the intake's url is written with the service's block too", func(t *testing.T) {
		r := credentialsRig(t)
		// The service is already on this release's image, so nothing about it
		// moves: the only write left is the intake's audience.
		r.setPlanAt(t, "installation", installationServicePlan(intakeServiceShape(), "create", r.credentialsRef())...)
		credentialsOutputs(t, r)
		seedCredentialsService(t, r, r.credentialsRef())

		out, errOut, err := executeStdin(t, "", "update")
		s := out + errOut
		if err != nil {
			t.Fatalf("the update failed: %v\n%s", err, s)
		}
		if got := credentialsServiceEntry(t, r)["url"]; got != credentialsServiceURL {
			t.Errorf("credentials_service.url = %v, want %s left as it stood: the fill writes each block's own address\n%s", got, credentialsServiceURL, s)
		}
		if got := intakeEntry(t, r)["url"]; got != intakeServiceURL {
			t.Errorf("intake.url = %v, want %s: the fill writes the intake's audience on an installation that has the service as well\n%s", got, intakeServiceURL, s)
		}
	})
	t.Run("a workspace's own installation writes the roster's people", func(t *testing.T) {
		r := credentialsRig(t)
		withoutRepositoryWorkflows(t, r)
		// The owner's half of a workspace's own configuration and nothing else:
		// the predicate the render is gated on (workspaceDeclared, R5), with no
		// member table for the record stage to publish.
		r.appendConfig(t, wsOwnerCap)
		registerInstallation(t, r.initRig)
		r.setPlanAt(t, "installation", append(
			installationCredentialsPlan("create", r.credentialsRef()),
			installationServicePlan(intakeServiceShape(), "create", r.credentialsRef())...)...)
		credentialsOutputs(t, r)
		// The workspace's own project, which a config declaring the owner's half
		// deploys in the same run (W3): the converged state its own root plans
		// (wsOwnerConvergeRig's fixture), and the URL the stage reads back.
		r.script["plan@workspace"] = wsPlanSeq()
		r.setPlanAt(t, "workspace", wsRootPlan(initProjectName, r.credentialsRef())...)
		r.script["output@workspace"] = map[string]any{
			"stdout": `{"workspace_service_url":{"value":"` + wsServiceURL + `"}}`}
		roster, err := workspace.EncodeRoster(&workspace.Roster{
			Version:   workspace.RosterVersion,
			Mechanism: workspace.MechanismSA,
			People: []workspace.Person{
				{Address: "ada@example.com", Kind: workspace.KindHuman, External: true},
				{Address: "bot@proj-1234.iam.gserviceaccount.com", Kind: workspace.KindSA},
				{Address: "zoe@example.com", Kind: workspace.KindHuman, External: true},
			},
			Admins: []string{"zoe@example.com"},
		})
		if err != nil {
			t.Fatalf("encoding the roster: %v", err)
		}
		path, err := workspace.PathRoster(initProjectName)
		if err != nil {
			t.Fatalf("workspace.PathRoster: %v", err)
		}
		r.db.Set(path, json.RawMessage(roster))
		r.save(t)

		out, errOut, err := executeStdin(t, "", "update")
		s := out + errOut
		if err != nil {
			t.Fatalf("the update failed: %v\n%s", err, s)
		}
		intake := intakeEntry(t, r)
		if got := intake["url"]; got != intakeServiceURL {
			t.Errorf("intake.url = %v, want %s\n%s", got, intakeServiceURL, s)
		}
		got, _ := intake["people"].([]any)
		want := []any{"ada@example.com", "zoe@example.com"}
		if !slices.Equal(got, want) {
			t.Errorf("intake.people = %v, want %v: the roster's humans, with no machine and no duplicate, written by the same fill as the intake's own address\n%s", got, want, s)
		}
	})
}

// TestServiceArrivingKeepsTheIntakeBlock is the fence around the deploy path's
// own write: infra.SetIntake replaces the WHOLE block, so a run that reached
// for it while the credentials service arrives would drop the intake's address
// and the people it admits — an installation left with an intake whose
// audience is the module's unassigned placeholder (or none at all) and a
// roster's people admitted by nothing. The deploy writes the credentials
// service's key alone (SetCredentialsService), and this test pins that.
func TestServiceArrivingKeepsTheIntakeBlock(t *testing.T) {
	r := credentialsRig(t)
	people := []string{"ada@example.com", "zoe@example.com"}
	r.setPlanAt(t, "installation", append(
		installationCredentialsPlan("create", r.credentialsRef()),
		installationServicePlan(intakeServiceShape(), "create", r.credentialsRef())...)...)
	credentialsOutputs(t, r)
	seedStandaloneIntake(t, r, r.credentialsRef(), intakeServiceURL, people)

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("the update failed: %v\n%s", err, s)
	}
	svc := credentialsServiceEntry(t, r)
	if got := svc["url"]; got != credentialsServiceURL {
		t.Errorf("credentials_service.url = %v, want %s: the service that arrived has its own audience filled from the module's output\n%s", got, credentialsServiceURL, s)
	}
	intake := intakeEntry(t, r)
	if got := intake["url"]; got != intakeServiceURL {
		t.Errorf("intake.url = %v, want %s kept: the service's arrival rewrote the intake's whole block, so the address its callers' ID tokens are minted for is gone and the intake admits nobody\n%s", got, intakeServiceURL, s)
	}
	got, _ := intake["people"].([]any)
	want := []any{"ada@example.com", "zoe@example.com"}
	if !slices.Equal(got, want) {
		t.Errorf("intake.people = %v, want %v kept: the deploy path writes the service's own key, never the intake's whole block\n%s", got, want, s)
	}
}

// TestUpdateAddsTheIntakeFromThePreviousRelease is the other half of the
// migration: an installation that has the credentials service and no intake at
// all is every installation this release upgrades, and the one documented
// command gives it one — on this release's image, because the image in the
// block is the binary the apply that creates the intake's revision runs
// (intake.tf's argv). The service moves onto the same pin in the same run.
func TestUpdateAddsTheIntakeFromThePreviousRelease(t *testing.T) {
	r := credentialsRig(t)
	r.setPlanAt(t, "installation", installationServicePlan(intakeServiceShape(), "create", r.credentialsRef())...)
	credentialsOutputs(t, r)
	seedCredentialsService(t, r, oldCredentialsRef("1.2.2"))
	seedRepoClaimDeploy(t, r)

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("one update of an installation with the service and no intake failed: %v\n%s", err, s)
	}
	intake := intakeEntry(t, r)
	if got := intake["image"]; got != r.credentialsRef() {
		t.Errorf("intake.image = %v, want %s: the intake the run added runs the binary this release resolved, not the release behind's, whose image has no `intake serve` subcommand\n%s", got, r.credentialsRef(), s)
	}
	if got := intake["url"]; got != intakeServiceURL {
		t.Errorf("intake.url = %v, want %s: the same run's apply created the service, so the fill puts its own address back on it\n%s", got, intakeServiceURL, s)
	}
	if got := credentialsServiceEntry(t, r)["image"]; got != r.credentialsRef() {
		t.Errorf("credentials_service.image = %v, want %s: the service moves onto the same pin in the same run\n%s", got, r.credentialsRef(), s)
	}
}

// TestUpdateKeepsBothServicesUnchanged is the converged installation: both
// blocks are on this release's image with their audiences written and nothing
// has anything to do. The assertions are the network as much as the blocks —
// a converged installation spends no resolve at all, because both moves are
// gated on the recorded image being a release this binary is past, and the
// fill is gated on the value it would write differing from the one that is
// there.
//
// The credentials service's block is not compared byte for byte: the carry
// refreshes its job tables and identity names on every run that reaches it
// (writeCarriedCredentials), and those three members are this release's own
// convergence rather than a move. What must not change is the pin, the
// audience and the people the intake admits — the facts this task's writes
// touch.
func TestUpdateKeepsBothServicesUnchanged(t *testing.T) {
	r := credentialsRig(t)
	people := []string{"ada@example.com", "zoe@example.com"}
	seedBothServices(t, r, r.credentialsRef(), people)
	credentialsOutputs(t, r)
	r.setPlanAt(t, "installation")

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut
	if err != nil {
		t.Fatalf("one update of a converged installation failed: %v\n%s", err, s)
	}
	if r.resolveCalls != 0 || r.arCalls != 0 {
		t.Errorf("the update resolved %d image(s) and read %d back, want none: a converged installation has nothing to move\n%s", r.resolveCalls, r.arCalls, s)
	}
	svc := credentialsServiceEntry(t, r)
	if got := svc["image"]; got != r.credentialsRef() {
		t.Errorf("credentials_service.image = %v, want the recorded %s: a converged service is not moved\n%s", got, r.credentialsRef(), s)
	}
	if got := svc["url"]; got != credentialsServiceURL {
		t.Errorf("credentials_service.url = %v, want the recorded %s\n%s", got, credentialsServiceURL, s)
	}
	intake := intakeEntry(t, r)
	if got := intake["image"]; got != r.credentialsRef() {
		t.Errorf("intake.image = %v, want the recorded %s: a converged intake is not moved\n%s", got, r.credentialsRef(), s)
	}
	if got := intake["url"]; got != intakeServiceURL {
		t.Errorf("intake.url = %v, want the recorded %s\n%s", got, intakeServiceURL, s)
	}
	got, _ := intake["people"].([]any)
	want := []any{"ada@example.com", "zoe@example.com"}
	if !slices.Equal(got, want) {
		t.Errorf("intake.people = %v, want the recorded %v: a run with nothing to fill leaves the list it found\n%s", got, want, s)
	}
	if !strings.Contains(s, "No changes") {
		t.Errorf("the run does not report a converged installation:\n%s", s)
	}
}

// TestAgentSessionDeploysNoIntake: a coding agent's session deploys neither
// service. The engine stages are PLANNED in such a session rather than
// skipped, so an ordinary `fugaro update` from one does reach the installation
// stage — and a write there would spend the operator's own ADC on the resolve
// and leave a block in the workdir for a run that applies nothing. The intake
// is refused with the service, at the same marker, and the session says the
// step is left for the owner.
func TestAgentSessionDeploysNoIntake(t *testing.T) {
	r := credentialsRig(t)
	r.setPlanAt(t, "installation", installationCredentialsPlan("update", r.credentialsRef())...)
	credentialsOutputs(t, r)
	seedCredentialsService(t, r, oldCredentialsRef("1.2.2"))
	t.Setenv("CLAUDECODE", "1")

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut + newestLog(t, "update")
	if err != nil && !strings.Contains(s, "left for you") {
		t.Fatalf("an ordinary update in a coding agent's session failed with something other than the steps it leaves for the user: %v\n%s", err, s)
	}
	if raw, ok := r.tfvars(t)["intake"]; ok {
		t.Errorf("an agent's session wrote an intake block (%v): the session applies nothing, so the block would name a revision nobody created\n%s", raw, s)
	}
	if r.resolveCalls != 0 || r.arCalls != 0 {
		t.Errorf("an agent's session resolved %d image(s) and read %d back, want none: the intake's block is gated on the same marker as the service's\n%s", r.resolveCalls, r.arCalls, s)
	}
}

// TestPlanOnlySaysTheIntakeIsPlanned is the intake's own line on a run that
// writes nothing: `--plan-only` never applies, so the fill — the step that
// could have said whether the intake is deployed — says it is planned instead.
// Once per run, because the installation stage and the Firebase stage are one
// run's two callers of the fill (intakeSaid), and not the audience, which no
// revision carries yet.
func TestPlanOnlySaysTheIntakeIsPlanned(t *testing.T) {
	r := credentialsRig(t)
	seedBothServices(t, r, r.credentialsRef(), nil)
	credentialsOutputs(t, r)
	r.setPlanAt(t, "installation")

	out, errOut, err := executeStdin(t, "", "update", "--plan-only")
	s := out + errOut
	if err != nil && !strings.Contains(s, "left for you") {
		t.Fatalf("a plan-only update failed with something other than the steps it leaves for the user: %v\n%s", err, s)
	}
	if got := strings.Count(s, "the secrets intake is planned"); got != 1 {
		t.Errorf("the run said the secrets intake is planned %d time(s), want exactly 1: the fill is reached from two stages, and the line is once per run\n%s", got, s)
	}
	if strings.Contains(s, "the secrets intake's audience is its own URL") {
		t.Errorf("a plan-only run reported an audience it never wrote:\n%s", s)
	}
}

// TestDeclinedApplySaysTheIntakeIsPlanned is the other run that applies
// nothing: the Firebase stage's no-flag arm found that this run may not create
// the installation's database (R2 — the credential may not make the project's
// IAM changes here), so the whole run changes nothing and the intake's line is
// the plan's. The rest of the update carries on, which is the point of the
// declined line, and the intake's own line rides it.
func TestDeclinedApplySaysTheIntakeIsPlanned(t *testing.T) {
	r := credentialsRig(t)
	withoutABudgetDatabase(t, r)
	seedStandaloneIntake(t, r, r.credentialsRef(), intakeServiceURL, nil)
	// The intake alone: outputs that also carried the credentials service would
	// record a service this installation, with no database, cannot have.
	r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{"intake": intakeServiceOutput()})}
	r.save(t)
	r.setPlanAt(t, "installation")

	out, errOut, err := executeStdin(t, "", "update")
	s := out + errOut + newestLog(t, "update")
	if err != nil {
		t.Fatalf("an update whose database the run may not create failed instead of saying its line: %v\n%s", err, s)
	}
	if !strings.Contains(s, "no budget database was created") {
		t.Errorf("the run did not report the database it declined to create:\n%s", s)
	}
	if got := strings.Count(s, "the secrets intake is planned"); got != 1 {
		t.Errorf("the run said the secrets intake is planned %d time(s), want exactly 1: a run that applied nothing says the plan's line, once\n%s", got, s)
	}
	if strings.Contains(s, "the secrets intake's audience is its own URL") {
		t.Errorf("a run that applied nothing reported the intake's audience:\n%s", s)
	}
}
