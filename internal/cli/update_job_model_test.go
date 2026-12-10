package cli

//fugaro:labels update

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/task"
)

// update_job_model_test.go is plan task J4 of docs/job-model: the gate around
// the workflow-to-entry mapping IM7 writes. TestUpdateSwitchesJobs asks it of
// an installation that records every piece D3604 sequences before the switch;
// TestUpdateSkipsWithMissingPiece asks it of one piece at a time and of
// several at once.
//
// The rig runs IM7's migration for real and then the gate on its output, so
// what a test judges is the state the update leaves and not a mapping a test
// hand-built.

// jobModelRoutedNode is the published node of an installation migrated to
// model-credentials-routing release 1: the key RT4 publishes, with the member
// release 2's X3 adds left off. The key is release 1's own marker — what the
// credentials service reads (credsvc's `migrated`) — and NOT the release-2
// marker the job switch waits on, which is why this is the node a
// release-1-migrated installation carries. The entries are a table of one and
// nothing resolves through it here.
func jobModelRoutedNode() map[string]any {
	n := staleBudgetNode()
	n["model_routing"] = map[string]any{
		"entries": []any{map[string]any{
			"match": "claude-*",
			"chain": []any{map[string]any{"kind": "anthropic"}},
		}},
	}
	return n
}

// jobModelRoutedNodeRelease2 is jobModelRoutedNode with release 2's own
// migration marker set: what X3 writes on the node as it empties the retired
// members in place, and what the job switch's fourth piece reads.
func jobModelRoutedNodeRelease2() map[string]any {
	n := jobModelRoutedNode()
	n["model_routing"].(map[string]any)["migrated_release"] = 2
	return n
}

// jobModelGateRig runs the migration the gate judges — IM7's own, on the
// fixture's Bitbucket repository, whose yaml the migration's tests spell — and
// leaves the run with every piece of D3604's gate except the ones named in off.
// built says whether the mapped entry's build record is there.
//
// It answers the rig and the entry the migration wrote, which is the name an
// assertion about the mapping or the record needs.
func jobModelGateRig(t *testing.T, off []string, built bool) (*migrationRig, string) {
	t.Helper()
	return jobModelGateRigNode(t, off, built, jobModelRoutedNodeRelease2())
}

// jobModelGateRigNode is jobModelGateRig with the published node the
// model-credentials-routing release 2 piece reads spelled out, so a case can
// hand it a release-1 node (the key alone, no release-2 marker) and ask what
// the switch does with it.
func jobModelGateRigNode(t *testing.T, off []string, built bool, routed map[string]any) (*migrationRig, string) {
	t.Helper()
	return jobModelGateRigYAML(t, off, built, routed, jobModelDockerfileYAML)
}

// jobModelGateRigYAML is the rig with the migrated repository's yaml spelled
// out, so a case can migrate a workflow other than the dockerfile one and ask
// the gate about it (a plain workflow, whose entry is the prebuilt default).
func jobModelGateRigYAML(t *testing.T, off []string, built bool, routed map[string]any, yaml string) (*migrationRig, string) {
	t.Helper()
	f := newProjectFixture(t, "")
	h := newMigrationRig(t, f, &initOptions{})
	e := h.s.e
	e.r.res.Outputs = nil
	on := func(piece string) bool { return !slices.Contains(off, piece) }

	// launcher-does-not-mint, as LM14's own stage leaves the installation
	// root's tfvars.
	if on("launcher-does-not-mint") {
		writePeopleMinterOff(t)
	}
	// The App key served by the service (#907) with KS16: C2.2's release fills
	// this list, and that one global is the piece.
	if on("the App key served by the service (#907)") {
		prev := config.ServiceHeldSecretNames
		config.ServiceHeldSecretNames = []string{config.GitHubAppKeySecret}
		t.Cleanup(func() { config.ServiceHeldSecretNames = prev })
	}
	// secrets-brokering's switch: the service's block in this machine's config
	// and the repository record R12 writes beside it. Two repositories are
	// served — the one the mapping moves, which is what the piece is about, and
	// acme/app, which it does not move: a rig that served only the unmoved one
	// would pass a project-wide check and move a workflow nothing serves.
	if on("secrets-brokering's switch") {
		e.lc.CredentialsService = &localcfg.CredentialsService{URL: credentialsServiceURL}
		for _, name := range []string{"acme/app", "acme/other"} {
			repo := e.lc.Repos[name]
			repo.ProviderKeysServed = localcfg.RecordSwitch(true)
			e.lc.Repos[name] = repo
		}
	}
	// model-credentials-routing release 2: the published node's own marker.
	if on("model-credentials-routing release 2") {
		f.db.Set(projectpolicy.PathShared(), routed)
	}

	useJobModelRepos(t, jobModelView("bitbucket", "acme/other", yaml,
		map[string]string{"docker/web.Dockerfile": jobModelDockerfile}))
	recordJobModelBuilds(t)

	e.migrateJobModelImages(t.Context())
	entry := e.lc.WorkflowImages["bitbucket/acme/other/web"]
	if entry == "" {
		t.Fatalf("the migration mapped no entry for bitbucket/acme/other's web workflow: %v\n%s", e.lc.WorkflowImages, h.out.String())
	}
	if built {
		writeJobModelBuildRecord(t, f, "bitbucket", "acme/other", entry)
	}
	return h, entry
}

// writeJobModelBuildRecord writes the record a built catalog entry has, under
// the slug of the repository its build ran as: what the gate reads is that the
// record is there, never what it says.
func writeJobModelBuildRecord(t *testing.T, f *projectFixture, provider, repo, entry string) {
	t.Helper()
	slug, err := task.Slug(provider, repo)
	if err != nil {
		t.Fatal(err)
	}
	key, err := gcp.CatalogLegacyRecordKey(slug, entry)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(f.dir, "runs", filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"entry":"`+entry+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

// jobModelVarsPath is the installation root's tfvars as the update door reads
// them in a run with no workdir: the file the last update left in the state
// directory this test isolated.
func jobModelVarsPath(t *testing.T) string {
	t.Helper()
	dir, err := infra.InstallationWorkdir(os.Getenv, initProject)
	if err != nil {
		t.Fatal(err)
	}
	return infra.WorkdirVarsPath(dir, "installation")
}

// TestUpdateSwitchesJobs: with every piece recorded and every mapped entry
// built, the gate keeps the mapping, says what it moves, and the publisher
// would write the mapping onto the node — which is what makes a launch after
// this update target a profile job (project_job.go's own read of the node).
func TestUpdateSwitchesJobs(t *testing.T) {
	h, entry := jobModelGateRig(t, nil, true)

	if !h.s.e.jobModelSwitch(t.Context()) {
		t.Fatalf("the gate skipped the switch with every piece recorded and the entry built:\n%s", h.out.String())
	}
	want := "job switch: launches move to the profile jobs (1 mapped entries); the old jobs and accounts stay and runs in flight are untouched"
	if out := h.out.String(); !strings.Contains(out, want) {
		t.Errorf("the switch's line is not %q:\n%s", want, out)
	}
	if out := h.out.String(); strings.Contains(out, "warning") {
		t.Errorf("the switch that turned on warns about a piece:\n%s", out)
	}
	got := workflowImagesForPublish(h.s.e.lc, nil)
	if len(got) != 1 || got["bitbucket/acme/other/web"] != entry {
		t.Errorf("the publisher would write %v, want the one workflow on %s", got, entry)
	}
}

// TestUpdateKeepsTheMappingWhateverPieceIsMissing: every piece D3604 named, on
// its own and the shipped App-key one in particular (the list it reads is empty
// in every release), no longer drops the mapping. Since J5d-a a workflow the
// node does not map is refused at launch, so a dropped map refuses every launch
// of the project (the 0.38.0 regression). An unbuilt entry is named and kept.
func TestUpdateKeepsTheMappingWhateverPieceIsMissing(t *testing.T) {
	for _, off := range []string{
		"launcher-does-not-mint",
		"secrets-brokering's switch",
		"the App key served by the service (#907)",
		"model-credentials-routing release 2",
	} {
		t.Run(off, func(t *testing.T) {
			h, entry := jobModelGateRig(t, []string{off}, true)
			if !h.s.e.jobModelSwitch(t.Context()) {
				t.Fatalf("the switch was withheld with %s missing:\n%s", off, h.out.String())
			}
			if got := workflowImagesForPublish(h.s.e.lc, nil); got["bitbucket/acme/other/web"] != entry {
				t.Errorf("the publisher would write %v, want the workflow on %s", got, entry)
			}
		})
	}

	t.Run("an entry no build has produced", func(t *testing.T) {
		h, entry := jobModelGateRig(t, nil, false)
		if !h.s.e.jobModelSwitch(t.Context()) {
			t.Fatalf("the switch was withheld for an unbuilt entry:\n%s", h.out.String())
		}
		if out := h.out.String(); !strings.Contains(out, "is not built yet") || !strings.Contains(out, entry) {
			t.Errorf("the unbuilt entry %s is not named:\n%s", entry, out)
		}
		if len(h.s.e.lc.WorkflowImages) == 0 {
			t.Error("the mapping was dropped over an unbuilt entry")
		}
	})
}

// TestUpdateSwitchesAPlainWorkflowOntoThePrebuiltDefault pins AS6 against J4's
// gate: the migration maps a workflow that states no image definition onto the
// project's default entry (`base`, the prebuilt base image writeDefaultCatalogEntry
// writes), and the gate must keep that mapping rather than wait on a build
// record nothing was ever going to write and drop the whole map.
func TestUpdateSwitchesAPlainWorkflowOntoThePrebuiltDefault(t *testing.T) {
	h, entry := jobModelGateRigYAML(t, nil, false, jobModelRoutedNodeRelease2(), jobModelPlainYAML)
	if entry != config.DefaultCatalogEntry {
		t.Fatalf("the migration mapped the plain workflow to %q, want the prebuilt default %q", entry, config.DefaultCatalogEntry)
	}
	if !h.s.e.jobModelSwitch(t.Context()) {
		t.Fatalf("the gate dropped a plain workflow's mapping onto the prebuilt default:\n%s", h.out.String())
	}
	if got := h.s.e.lc.WorkflowImages["bitbucket/acme/other/web"]; got != config.DefaultCatalogEntry {
		t.Errorf("the switch kept %q, want the prebuilt default %q", got, config.DefaultCatalogEntry)
	}
}
