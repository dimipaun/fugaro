package cli

//fugaro:labels sharedcfg,layer,config

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/infra"
)

func (m *cfgMachine) history(args ...string) configHistoryDoc {
	m.r.t.Helper()
	out, err := m.run(append([]string{"config", "history", "--json"}, args...)...)
	if err != nil {
		m.r.t.Fatalf("history: %v\n%s", err, out)
	}
	var doc configHistoryDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		m.r.t.Fatalf("history document: %v\n%s", err, out)
	}
	return doc
}

func (d configHistoryDoc) of(name string) historyDocument {
	for _, x := range d.Documents {
		if x.Document == name {
			return x
		}
	}
	return historyDocument{}
}

func TestHistoryNewestFirst(t *testing.T) {
	a, _ := newCfgMachines(t)
	a.use()
	a.r.edit("max_parallel: 20", "max_parallel: 25")
	if _, err := publishProjectConfig(withPublishMessage(context.Background(), "more parallel"), a.r.lc(), projectPublishOptions{}); err != nil {
		t.Fatal(err)
	}
	gens := a.history("--document", "project").of(docProject).Generations
	if len(gens) != 2 {
		t.Fatalf("generations = %+v, want two", gens)
	}
	if gens[0].Generation <= gens[1].Generation || gens[0].Message != "more parallel" || gens[0].User == "" || gens[0].Host == "" || gens[0].Version == "" {
		t.Errorf("history = %+v, want the newest first with its metadata", gens)
	}
	if got := a.history("--limit", "1").of(docProject).Generations; len(got) != 1 || got[0].Generation != gens[0].Generation {
		t.Errorf("--limit 1 = %+v", got)
	}
	if len(a.history().Documents) != 2 {
		t.Error("no --document should list both documents")
	}
	out, err := a.run("config", "history")
	if err != nil || !strings.Contains(out, "more parallel") {
		t.Errorf("text answer = %q, %v", out, err)
	}
}

func TestHistorySummarisesChangedKeys(t *testing.T) {
	a, _ := newCfgMachines(t)
	a.use()
	a.r.edit("max_parallel: 20", "max_parallel: 25")
	a.r.mustPublish()
	gens := a.history("--document", "project").of(docProject).Generations
	if !strings.Contains(gens[0].Summary, "changed max_parallel") {
		t.Errorf("summary = %q, want the changed key", gens[0].Summary)
	}
	if gens[1].Summary != "first generation" {
		t.Errorf("first summary = %q", gens[1].Summary)
	}
	if strings.Contains(gens[0].Summary, "25") {
		t.Errorf("summary shows a value: %q", gens[0].Summary)
	}
}

func TestHistoryOlderGenerationHasNoAuthor(t *testing.T) {
	a, _ := newCfgMachines(t)
	a.use()
	data, _ := a.r.object()
	if err := a.r.bucket().Put(context.Background(), infra.ProjectConfigObject, data, "application/yaml"); err != nil {
		t.Fatal(err)
	}
	gens := a.history("--document", "project").of(docProject).Generations
	if len(gens) != 2 || gens[0].User != "" || gens[0].Host != "" || gens[0].Version != "" || gens[1].User == "" {
		t.Errorf("generations = %+v, want the newer one blank and the older one attributed", gens)
	}
}

func TestHistoryNeutralisesHostileMetadata(t *testing.T) {
	a, _ := newCfgMachines(t)
	a.use()
	data, _ := a.r.object()
	ctx := blobx.WithMetadata(context.Background(), map[string]string{"fugaro-user": "al‮ice", "fugaro-message": "x​y\x1b[2J"})
	if err := a.r.bucket().Put(ctx, infra.ProjectConfigObject, data, "application/yaml"); err != nil {
		t.Skipf("the bucket refuses the value itself: %v", err)
	}
	out, err := a.run("config", "history")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"‮", "​", "\x1b"} {
		if strings.Contains(out, bad) {
			t.Errorf("output holds %q: %q", bad, out)
		}
	}
}

func TestHistoryWritesNothing(t *testing.T) {
	a, _ := newCfgMachines(t)
	a.use()
	before, layerBefore, versions := a.fileText(), a.layerText(), a.r.versions()
	for _, args := range [][]string{{"config", "history"}, {"config", "history", "--json", "--limit", "1"}} {
		if out, err := a.run(args...); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
	if a.fileText() != before || a.layerText() != layerBefore || a.r.versions() != versions {
		t.Error("history wrote a file or the bucket")
	}
}
