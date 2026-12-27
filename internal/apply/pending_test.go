package apply

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// pendingHome is a machine's config home as the reader and the writer see it:
// XDG_CONFIG_HOME under a temporary directory, which is the only home these
// tests touch. The project config itself is never written — the pending
// document sits beside it and nothing here reads the config.
func pendingHome(t *testing.T) func(string) string {
	t.Helper()
	home := t.TempDir()
	return func(k string) string {
		if k == "XDG_CONFIG_HOME" {
			return home
		}
		return ""
	}
}

// pendingProjectsDir is where the documents of pendingHome's machine live.
func pendingProjectsDir(t *testing.T, getenv func(string) string) string {
	t.Helper()
	dir, err := PendingPath(getenv, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(dir)
}

// TestPendingNeverHoldsAValue: the document names the change that asked for a
// step and never what was set (D1570). It is the one rule that keeps the file
// from becoming a second copy of the config — a place a loosened ceiling, or a
// secret a command wrote, would be written down a second time, on a machine
// whose config is not the authority and whose reader is not the writer.
//
// Both halves are pinned. The shape: the members of the document, of an entry
// and of the change are exactly the ones schemas/pending-steps.schema.json
// declares, and none of them is a member a value could travel in — the two
// numbers the queue itself needs (`seq` and `queued`) name when an entry was
// queued and never what was set, so they are the entry's own place in the
// record like its binding, and a value has no member to ride in anywhere. The
// write: the document a command's entry produces, read back off disk, holds
// those members at every level and no string but the change's subject and the
// entry's binding — a value has no member to ride in, and none appears in the
// bytes either.
func TestPendingNeverHoldsAValue(t *testing.T) {
	want := []string{"change", "gcp_project", "project", "queued", "step"}
	if got := jsonMembers(t, PendingStep{}); !slices.Equal(got, want) {
		t.Errorf("an entry's members are %v, want %v", got, want)
	}
	if got, want := jsonMembers(t, Change{}), []string{"key", "kind"}; !slices.Equal(got, want) {
		t.Errorf("a change's members are %v, want %v", got, want)
	}
	if got, want := jsonMembers(t, Pending{}), []string{"last_apply", "seq", "steps", "version"}; !slices.Equal(got, want) {
		t.Errorf("the document's members are %v, want %v", got, want)
	}

	// A member a value could travel in, under any name it is likely to take.
	for _, members := range [][]string{jsonMembers(t, Pending{}), jsonMembers(t, PendingStep{}), jsonMembers(t, Change{})} {
		for _, name := range members {
			switch name {
			case "value", "new", "old", "secret", "content", "setting", "text":
				t.Errorf("%q is a member a value could be written in, and the pending document holds no value (D1570)", name)
			}
		}
	}

	// The schema is the contract the shape is read by, so it declares the same
	// members and closes each object: a document carrying one this build does
	// not know is refused, which is what makes the member list the whole of it.
	schema := readSchema(t)
	if got := schemaMembers(t, schema); !slices.Equal(got, []string{"last_apply", "seq", "steps", "version"}) {
		t.Errorf("the schema's document members are %v, want last_apply, seq, steps and version", got)
	}
	if got := schemaMembers(t, schema, "properties", "steps", "items"); !slices.Equal(got, want) {
		t.Errorf("the schema's entry members are %v, want %v", got, want)
	}
	if got := schemaMembers(t, schema, "properties", "steps", "items", "properties", "change"); !slices.Equal(got, []string{"key", "kind"}) {
		t.Errorf("the schema's change members are %v, want key and kind", got)
	}
	for _, path := range [][]string{
		{},
		{"properties", "steps", "items"},
		{"properties", "steps", "items", "properties", "change"},
	} {
		if closed := schemaClosed(t, schema, path...); !closed {
			t.Errorf("the schema's object at %v is not closed: the reader decodes strictly, so a member it does not know is an error", path)
		}
	}

	// And the write itself: the entry a command queues for that change, saved,
	// read back the way a reader sees it. The members are the schema's at every
	// level, and the strings are the change's subject and the entry's binding —
	// which is the whole of what a value could be written as, since every JSON
	// string sits under a member name. A document that grew a member, or
	// carried one string more than the change's key, fails here.
	getenv := pendingHome(t)
	p := EmptyPending()
	p.LastApply = "sha256:0"
	p.Add(PendingStep{
		Step:       initflow.Policy,
		Project:    "workspace-a",
		GCPProject: "proj-1234",
		Change:     Change{Kind: Setting, Key: "image_catalog.entries.*.description"},
	})
	if err := SavePending(getenv, "workspace-a", p); err != nil {
		t.Fatal(err)
	}
	path, err := PendingPath(getenv, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc, entry := writtenDocument(t, data)
	if got, want := slices.Sorted(maps.Keys(doc)), []string{"last_apply", "seq", "steps", "version"}; !slices.Equal(got, want) {
		t.Errorf("the written document's members are %v, want %v", got, want)
	}
	if got := slices.Sorted(maps.Keys(entry)); !slices.Equal(got, want) {
		t.Errorf("the written entry's members are %v, want %v", got, want)
	}
	change, ok := entry["change"].(map[string]any)
	if !ok {
		t.Fatalf("the written entry holds no change object, but %v", entry["change"])
	}
	if got, want := slices.Sorted(maps.Keys(change)), []string{"key", "kind"}; !slices.Equal(got, want) {
		t.Errorf("the written change's members are %v, want %v", got, want)
	}
	wantStrings := []string{
		// The change's subject: the key, and never the value that was set.
		"image_catalog.entries.*.description",
		initflow.Policy,
		"proj-1234",
		string(Setting),
		"sha256:0",
		"workspace-a",
	}
	if got := documentStrings(t, doc); !slices.Equal(got, wantStrings) {
		t.Errorf("the written document holds the strings %v, want %v: an entry names the change that asked for the step and never what was set (D1570)", got, wantStrings)
	}
}

// writtenDocument is a saved pending document read back the way a reader sees
// it: the document and its one entry.
func writtenDocument(t *testing.T, data []byte) (doc, entry map[string]any) {
	t.Helper()
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("the written document does not decode: %v", err)
	}
	steps, ok := doc["steps"].([]any)
	if !ok || len(steps) != 1 {
		t.Fatalf("the written document holds %v as its steps, want the one entry that was added", doc["steps"])
	}
	entry, ok = steps[0].(map[string]any)
	if !ok {
		t.Fatalf("the written entry is %v, want an object", steps[0])
	}
	return doc, entry
}

// documentStrings is every string a decoded document holds, wherever it sits,
// sorted. Every JSON string sits under a member name somewhere in the document,
// so this set is the whole of what the document could have written down.
func documentStrings(t *testing.T, v any) []string {
	t.Helper()
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		case string:
			out = append(out, v)
		}
	}
	walk(v)
	slices.Sort(out)
	return out
}

// TestPendingRefusesAProjectMismatch: every entry is bound to the project name
// and the GCP project ID it was queued for, and a read refuses an entry bound
// elsewhere (D1575). A file that travelled — restored into another project's
// config directory, or copied to a machine whose installation is another GCP
// project — would otherwise run its steps against an installation the change
// was never made for.
func TestPendingRefusesAProjectMismatch(t *testing.T) {
	getenv := pendingHome(t)
	dir := pendingProjectsDir(t, getenv)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "workspace-a"+PendingFileSuffix)
	write := func(t *testing.T, project, gcpProject string) {
		t.Helper()
		doc := `{"version":1,"steps":[{"step":"policy","project":"` + project + `","gcp_project":"` + gcpProject + `",` +
			`"change":{"kind":"setting","key":"image_catalog.entries.*.name"}}]}`
		if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write(t, "workspace-b", "proj-1234")
	if _, err := LoadPending(getenv, "workspace-a", "proj-1234"); !errors.Is(err, ErrProjectMismatch) {
		t.Errorf("a document bound to another project loaded with err = %v, want ErrProjectMismatch", err)
	}
	write(t, "workspace-a", "proj-9999")
	_, err := LoadPending(getenv, "workspace-a", "proj-1234")
	if !errors.Is(err, ErrProjectMismatch) {
		t.Fatalf("a document bound to another GCP project loaded with err = %v, want ErrProjectMismatch", err)
	}

	// The refusal names both sides, so the person reading it can see which
	// project queued the steps and which one they are acting on.
	for _, want := range []string{"workspace-a", "proj-9999", "proj-1234", initflow.Policy} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q does not name %q", err, want)
		}
	}

	write(t, "workspace-a", "proj-1234")
	got, err := LoadPending(getenv, "workspace-a", "proj-1234")
	if err != nil {
		t.Fatalf("the document bound to this project did not load: %v", err)
	}
	if len(got.Steps) != 1 || got.Steps[0].Step != initflow.Policy {
		t.Errorf("the document loaded as %+v, want the one policy step", got.Steps)
	}
}

// TestPendingFileVersioned: the document carries its own version, is refused
// when it is another one's, and is written over unless that one is a newer
// fugaro's. It also pins where the file lives — beside the project config,
// named so that localcfg.Projects can never read it as a project config — and
// the state rules the rest of the file follows: no file is an empty document
// and no error, a write is 0600 in a 0700 directory, what was written
// round-trips member for member, and a document carrying a member this build
// does not know is refused (the format decodes strictly, CLAUDE.md).
func TestPendingFileVersioned(t *testing.T) {
	// The schema states this build's version, and the two are one fact in two
	// files: the schema's own $comment claims the mirror, and a bump of the
	// constant that left the schema behind would publish a contract stating a
	// version no binary of this build writes.
	if got := schemaVersion(t, readSchema(t)); got != PendingVersion {
		t.Errorf("the schema's version const is %d, want PendingVersion (%d)", got, PendingVersion)
	}

	getenv := pendingHome(t)
	path, err := PendingPath(getenv, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	configPath, err := localcfg.ProjectPath(getenv, "workspace-a")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(filepath.Dir(configPath), "workspace-a"+PendingFileSuffix); path != want {
		t.Errorf("the pending document is %s, want %s: beside the project config", path, want)
	}
	// The name is what keeps a project config's own directory honest: the file
	// beside the config may not be read back as a second project.
	if err := os.MkdirAll(filepath.Dir(configPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, []byte("name: workspace-a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("nothing was written and %s exists", path)
	}

	// A machine that has recorded nothing owes nothing, and that is not an
	// error: every reader starts here (D1575).
	empty, err := LoadPending(getenv, "workspace-a", "proj-1234")
	if err != nil {
		t.Fatalf("LoadPending with no file: %v", err)
	}
	if empty.Version != PendingVersion || len(empty.Steps) != 0 {
		t.Errorf("the empty document is %+v, want version %d and no steps", empty, PendingVersion)
	}

	p := EmptyPending()
	// The stamp is the caller's: a placeholder here, and nothing in this
	// package reads or compares it (D1575).
	p.LastApply = "sha256:0"
	p.Add(PendingStep{
		Step:       CatalogBuild,
		Project:    "workspace-a",
		GCPProject: "proj-1234",
		Change:     Change{Kind: Resource, Key: ResourceImage},
	})
	p.Add(PendingStep{
		Step:       initflow.Repository,
		Project:    "workspace-a",
		GCPProject: "proj-1234",
		Change:     Change{Kind: Resource, Key: ResourceImage},
	})
	if err := SavePending(getenv, "workspace-a", p); err != nil {
		t.Fatal(err)
	}
	got, err := LoadPending(getenv, "workspace-a", "proj-1234")
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != PendingVersion {
		t.Errorf("version = %d, want %d", got.Version, PendingVersion)
	}
	if got.LastApply != p.LastApply {
		t.Errorf("last_apply = %q, want %q", got.LastApply, p.LastApply)
	}
	if !slices.Equal(got.Steps, p.Steps) {
		t.Errorf("the entries came back as %+v, want %+v", got.Steps, p.Steps)
	}
	if mode, err := fileMode(path); err != nil || mode != 0o600 {
		t.Errorf("the document's mode is %v (err %v), want 0600", mode, err)
	}
	if mode, err := fileMode(filepath.Dir(path)); err != nil || mode != 0o700 {
		t.Errorf("the directory's mode is %v (err %v), want 0700", mode, err)
	}
	// And the file beside the config is not one: the projects directory lists
	// the project config alone.
	projects, err := localcfg.Projects(getenv)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(projects, []string{"workspace-a"}) {
		t.Errorf("localcfg.Projects lists %v, want the one project config: the pending document may not read back as a project", projects)
	}

	// A document from another build: refused by the reader, and never written
	// over by the writer — this build cannot read it, and rebuilding it from
	// nothing would drop that fugaro's record of what is owed.
	newer := `{"version":2,"steps":[]}`
	if err := os.WriteFile(path, []byte(newer), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPending(getenv, "workspace-a", "proj-1234"); err == nil {
		t.Error("a version 2 document loaded: the reader has to refuse a version it does not write")
	}
	if err := SavePending(getenv, "workspace-a", EmptyPending()); err == nil {
		t.Error("a version 2 document was written over: a newer fugaro's record of what is owed has to survive this one")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != newer {
		t.Errorf("the version 2 document is now %q (err %v), want it left alone", data, err)
	}

	// A version that is not a newer one is not protected, only refused: a
	// hand-edited or damaged document — this one says -1 — is written over
	// rather than left refusing every later write, the clear `fugaro update`
	// does among them (D1567). A writer that refused it would leave the machine
	// with a file only a person deleting it by hand could get past.
	damaged := `{"version":-1,"steps":[]}`
	if err := os.WriteFile(path, []byte(damaged), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPending(getenv, "workspace-a", "proj-1234"); err == nil {
		t.Error("a version -1 document loaded: the reader refuses a version it does not write")
	}
	if err := SavePending(getenv, "workspace-a", EmptyPending()); err != nil {
		t.Errorf("a version -1 document refused the write: %v", err)
	}
	if _, err := LoadPending(getenv, "workspace-a", "proj-1234"); err != nil {
		t.Errorf("the document written over the version -1 one does not load: %v", err)
	}

	// The format decodes strictly, so a document carrying a member this build
	// does not know is refused rather than read with the member dropped
	// (CLAUDE.md). That is what makes the schema's closed objects the whole of
	// the document: a value written into a member of its own is an error here,
	// not something the reader ignores and the next write drops.
	for _, doc := range []string{
		`{"version":1,"steps":[],"value":"x"}`,
		`{"version":1,"steps":[{"step":"policy","project":"workspace-a","gcp_project":"proj-1234",` +
			`"change":{"kind":"setting","key":"image_catalog.entries.*.name"},"value":"x"}]}`,
	} {
		if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadPending(getenv, "workspace-a", "proj-1234"); err == nil {
			t.Errorf("a document with a member this build does not know loaded: %s", doc)
		}
	}

	// A document this build cannot parse is state gone wrong and is rebuilt:
	// the file is a hint, and the last_apply stamp is what says whether
	// anything was owed (D1575).
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SavePending(getenv, "workspace-a", EmptyPending()); err != nil {
		t.Errorf("a corrupt document refused the write: %v", err)
	}
	if _, err := LoadPending(getenv, "workspace-a", "proj-1234"); err != nil {
		t.Errorf("the rewritten document does not load: %v", err)
	}
}

// TestPendingAddKeepsOneEntryPerStep: two changes that owe the same step leave
// one entry, and the entry that stays names the last change to ask for it. It is
// the dedupe spec rule 3 asks for (the steps run once): a second entry for one
// step would make `fugaro apply` run the same stage twice and show one change as
// two, and it is what keeps the document from growing with every change.
func TestPendingAddKeepsOneEntryPerStep(t *testing.T) {
	p := EmptyPending()
	first := Change{Kind: Setting, Key: "image_catalog.entries.*.name"}
	p.Add(PendingStep{Step: initflow.Policy, Project: "workspace-a", GCPProject: "proj-1234", Change: first})
	last := Change{Kind: Setting, Key: "image_catalog.entries.*.description"}
	p.Add(PendingStep{Step: initflow.Policy, Project: "workspace-a", GCPProject: "proj-1234", Change: last})

	if len(p.Steps) != 1 {
		t.Fatalf("two changes owing %s left %d entries, want one: the steps dedupe", initflow.Policy, len(p.Steps))
	}
	if got := p.Steps[0].Change; got != last {
		t.Errorf("the entry that stayed names %+v, want %+v: it is the last change to ask for the step", got, last)
	}

	// A step the document does not owe is added, and the entry already there
	// keeps its place rather than being displaced by it.
	p.Add(PendingStep{Step: CatalogBuild, Project: "workspace-a", GCPProject: "proj-1234", Change: first})
	if got, want := p.Names(), []string{initflow.Policy, CatalogBuild}; !slices.Equal(got, want) {
		t.Errorf("after a second step the document owes %v, want %v", got, want)
	}
}

// TestPendingAddStampsEveryQueue: the same step queued twice is two entries as
// far as a run is concerned, because the record holds the change's subject and
// never its value (D1570) — a setting edited twice before either apply leaves
// two changes that read the same in every member but the stamp Add gives them.
// Without it the second change is the first entry again, and the run that read
// it drops it as the step it answered: the change is never published and the
// record reads as settled.
func TestPendingAddStampsEveryQueue(t *testing.T) {
	p := EmptyPending()
	queued := PendingStep{
		Step: initflow.Policy, Project: "workspace-a", GCPProject: "proj-1234",
		Change: Change{Kind: Setting, Key: "budget.per_run_usd"},
	}
	p.Add(queued)
	read := EmptyPending()
	read.Steps = slices.Clone(p.Steps)

	// The same setting, changed again while the run was going: the entry the
	// run reads when it ends is the one it read the members of, with a stamp of
	// its own.
	p.Add(queued)
	if len(p.Steps) != 1 {
		t.Fatalf("two changes owing %s left %d entries, want one", initflow.Policy, len(p.Steps))
	}
	if p.Steps[0] == read.Steps[0] {
		t.Fatalf("the re-queued entry is the entry that was read, stamp and all: %+v", p.Steps[0])
	}
	if p.Steps[0].Queued <= read.Steps[0].Queued {
		t.Errorf("the re-queued entry carries sequence %d, want one after the entry it replaced (%d)",
			p.Steps[0].Queued, read.Steps[0].Queued)
	}

	// The run settles: the entry that was read is dropped, the re-queue is not.
	if got := p.Names(); !slices.Equal(got, []string{initflow.Policy}) {
		t.Errorf("the run's own settle left %v, want the step queued while it was going", got)
	}
	settled := EmptyPending()
	settled.Steps = slices.Clone(read.Steps)
	settled.ClearUnchanged(read, initflow.Policy)
	if got := settled.Names(); len(got) != 0 {
		t.Errorf("an entry nothing re-queued survived the run: %v", got)
	}
}

// TestPendingClearDropsOnlyTheNamedSteps: `fugaro update` clears the stages it
// ran successfully and leaves the rest (D1567), so a clear that dropped every
// entry, or one that dropped a step it was not asked about, would lose an owed
// step silently. The entry that matters most is the catalog build: `fugaro
// update` never runs it, so it is the one that has to survive every clear the
// update makes — dropping it leaves a billable build that nothing will run.
func TestPendingClearDropsOnlyTheNamedSteps(t *testing.T) {
	p := EmptyPending()
	for _, step := range []string{CatalogBuild, initflow.Repository, initflow.Policy} {
		p.Add(PendingStep{
			Step: step, Project: "workspace-a", GCPProject: "proj-1234",
			Change: Change{Kind: Resource, Key: ResourceImage},
		})
	}
	p.Clear(initflow.Policy)
	if got, want := p.Names(), []string{CatalogBuild, initflow.Repository}; !slices.Equal(got, want) {
		t.Errorf("after clearing %s the document owes %v, want %v", initflow.Policy, got, want)
	}
	// Clearing no step is not clearing every step.
	p.Clear()
	if got, want := p.Names(), []string{CatalogBuild, initflow.Repository}; !slices.Equal(got, want) {
		t.Errorf("a clear of no step left %v, want %v", got, want)
	}
	p.Clear(CatalogBuild, initflow.Repository)
	if got := p.Names(); len(got) != 0 {
		t.Errorf("clearing both remaining steps left %v, want none", got)
	}
}

// TestPendingClearUnchangedKeepsWhatWasQueuedMeanwhile: a run clears the entries
// it read and no others (D1563). The step it answered may have been queued again
// while it was going — the same step, a change made after its stage ran — and
// that entry is a new thing to do: dropping it leaves the later change unrun
// while the record reads as settled. An entry for a step the caller read nothing
// about is not its to drop either, whatever the step.
func TestPendingClearUnchangedKeepsWhatWasQueuedMeanwhile(t *testing.T) {
	read := EmptyPending()
	for _, step := range []string{initflow.Policy, initflow.Repository} {
		read.Add(PendingStep{
			Step: step, Project: "workspace-a", GCPProject: "proj-1234",
			Change: Change{Kind: Setting, Key: "layer.defaults.agent.model"},
		})
	}
	// What the run finds when it ends: the entry it read for the policy step was
	// replaced by a later change, the repository step is as it was read, and a
	// step the run never had was queued while it ran.
	now := EmptyPending()
	now.Add(PendingStep{
		Step: initflow.Policy, Project: "workspace-a", GCPProject: "proj-1234",
		Change: Change{Kind: Setting, Key: "budget.per_run_usd"},
	})
	// The repository entry goes in exactly as it was read — not through Add,
	// which would stamp a fresh queue and make it a change of its own.
	now.Steps = append(now.Steps, read.Steps[1])
	now.Add(PendingStep{
		Step: initflow.Layer, Project: "workspace-a", GCPProject: "proj-1234",
		Change: Change{Kind: Setting, Key: "layer.defaults.agent.model"},
	})
	now.ClearUnchanged(read, initflow.Policy, initflow.Repository)
	want := []string{initflow.Policy, initflow.Layer}
	if got := now.Names(); !slices.Equal(got, want) {
		t.Errorf("after the run the document owes %v, want %v: the entry queued meanwhile, and never one the run did not read", got, want)
	}
	// The policy entry that survived is the later change and not the one read.
	for _, s := range now.Steps {
		if s.Step == initflow.Policy && s.Change.Key != "budget.per_run_usd" {
			t.Errorf("the policy entry after the run names %q, want the change queued while the run was going", s.Change.Key)
		}
	}
	// A step the caller read nothing about is kept even when it is named: there
	// is no entry of its to have answered.
	now.ClearUnchanged(read, initflow.Layer)
	if got := now.Names(); !slices.Equal(got, want) {
		t.Errorf("clearing a step the caller never read left %v, want %v", got, want)
	}
}

// TestPendingNamesAreDedupedAndOrdered: Names is what `fugaro apply` runs and
// what its `--status` prints, so it is the document read through initflow — the
// steps deduped, in initflow's order, with the one non-stage step first, and a
// name this build cannot run kept last rather than dropped. A document may hold
// a step twice (a hand edit, or a writer this build does not know), so the
// dedupe is Names' and not only Add's; the order is initflow's, and is asserted
// here as the literal list rather than recomputed from Order, which would make
// the test agree with whatever Order does.
func TestPendingNamesAreDedupedAndOrdered(t *testing.T) {
	p := EmptyPending()
	p.Steps = []PendingStep{
		{Step: initflow.Workspace},
		{Step: "zzz-unknown"},
		{Step: initflow.Policy},
		{Step: CatalogBuild},
		{Step: initflow.Repository},
		{Step: "aaa-unknown"},
		{Step: initflow.Policy},
	}
	want := []string{
		initflow.Policy, CatalogBuild, initflow.Repository, initflow.Workspace,
		"aaa-unknown", "zzz-unknown",
	}
	if got := p.Names(); !slices.Equal(got, want) {
		t.Errorf("Names() = %v, want %v: deduped, in initflow's order, the policy and %s first and a step this build cannot run last", got, want, CatalogBuild)
	}
}

// jsonMembers is the JSON member names of a document struct, sorted.
func jsonMembers(t *testing.T, v any) []string {
	t.Helper()
	typ := reflect.TypeOf(v)
	names := make([]string, 0, typ.NumField())
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		if name == "" {
			t.Fatalf("%s.%s has no JSON member name", typ.Name(), typ.Field(i).Name)
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// readSchema is schemas/pending-steps.schema.json as a document.
func readSchema(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "schemas", "pending-steps.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// schemaVersion is the version the schema declares for the document: the const
// at properties.version, which is what a document of another version is refused
// on.
func schemaVersion(t *testing.T, doc map[string]any) int {
	t.Helper()
	constV, ok := schemaAt(t, doc, "properties", "version")["const"].(float64)
	if !ok {
		t.Fatalf("the schema declares no version const")
	}
	return int(constV)
}

// schemaMembers walks the schema down path and returns the member names the
// closed object at its end declares, sorted.
func schemaMembers(t *testing.T, doc map[string]any, path ...string) []string {
	t.Helper()
	node := schemaAt(t, doc, path...)
	props, ok := node["properties"].(map[string]any)
	if !ok {
		t.Fatalf("%s declares no properties", schemaPath(path))
	}
	names := make([]string, 0, len(props))
	for name := range props {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// schemaClosed reports whether the object the schema declares at path refuses a
// member it does not name.
func schemaClosed(t *testing.T, doc map[string]any, path ...string) bool {
	t.Helper()
	node := schemaAt(t, doc, path...)
	closed, ok := node["additionalProperties"].(bool)
	return ok && !closed
}

// schemaAt is the schema node at path, which is a list of member names to walk
// through.
func schemaAt(t *testing.T, doc map[string]any, path ...string) map[string]any {
	t.Helper()
	node := doc
	for _, key := range path {
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("%s: the schema has no object there", schemaPath(path))
		}
		node = next
	}
	return node
}

// fileMode is a file's permission bits.
func fileMode(path string) (os.FileMode, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return info.Mode().Perm(), nil
}

func schemaPath(path []string) string {
	if len(path) == 0 {
		return "the schema"
	}
	return strings.Join(path, ".")
}
