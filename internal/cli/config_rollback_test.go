package cli

//fugaro:labels sharedcfg,layer,config

import (
	"bytes"
	"context"
	"os"
	"strconv"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/task"
)

// rollbackRig has the project document at two generations: the first as the
// rig publishes it, the second with max_parallel 25.
func rollbackRig(t *testing.T) (a *cfgMachine, first string, firstDoc []byte) {
	t.Helper()
	noAgentSession(t)
	a, _ = newCfgMachines(t)
	a.use()
	firstDoc, gen := a.r.object()
	first = itoa64(gen)
	a.r.edit("max_parallel: 20", "max_parallel: 25")
	a.r.mustPublish()
	return a, first, firstDoc
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }

func TestRollbackPublishesTheOldContent(t *testing.T) {
	a, first, firstDoc := rollbackRig(t)
	before := a.r.versions()
	out, err := a.run("config", "rollback", first, "--document", "project", "-m", "back to twenty")
	if err != nil {
		t.Fatalf("rollback: %v\n%s", err, out)
	}
	got, gen := a.r.object()
	if !bytes.Equal(got, firstDoc) || a.r.versions() != before+1 {
		t.Errorf("object = %q (versions %d -> %d), want the first generation's bytes as a new generation", got, before, a.r.versions())
	}
	if gens := a.history("--document", "project").of(docProject).Generations; gens[0].Message != "back to twenty" || gens[0].Generation != itoa64(gen) {
		t.Errorf("history head = %+v, want the rollback's message", gens[0])
	}
	if f := a.fileText(); !strings.Contains(f, "max_parallel: 20") || !strings.Contains(f, "project_config_generation: "+itoa64(gen)) {
		t.Errorf("working copy = %s, want max_parallel 20 at the new generation", f)
	}
}

func TestRollbackLeavesPersonalKeys(t *testing.T) {
	a, first, _ := rollbackRig(t)
	a.r.edit("commit_name: Me", "commit_name: Someone Else")
	if out, err := a.run("config", "rollback", first, "--document", "project"); err != nil {
		t.Fatalf("rollback: %v\n%s", err, out)
	}
	doc, _ := a.r.object()
	if strings.Contains(string(doc), "commit_name") || strings.Contains(string(doc), "user:") {
		t.Errorf("published document holds a personal key:\n%s", doc)
	}
	if f := a.fileText(); !strings.Contains(f, "commit_name: Someone Else") || !strings.Contains(f, "user: me@example.com") {
		t.Errorf("working copy lost a personal key:\n%s", f)
	}
}

func TestRollbackIsValidated(t *testing.T) {
	a, _, _ := rollbackRig(t)
	for name, doc := range map[string]string{"invalid": "max_parallel: [1]\n", "newer": "version: 999\nmax_parallel: 3\n"} {
		a.r.put(doc)
		bad := a.history("--document", "project").of(docProject).Generations[0].Generation
		a.r.put(string(mustObject(a.r)) + "\n# later\n")
		before := a.r.versions()
		out, err := a.run("config", "rollback", bad, "--document", "project")
		if err == nil || !strings.Contains(err.Error(), "nothing was published") || a.r.versions() != before {
			t.Errorf("%s: rollback = %v (versions %d -> %d)\n%s", name, err, before, a.r.versions(), out)
		}
	}
}

func TestRollbackUnknownGenerationRefused(t *testing.T) {
	a, _, _ := rollbackRig(t)
	before := a.r.versions()
	for _, gen := range []string{"99999999999", "0", "-1", "1;rm -rf", "../x", "", "1e3", "0x10"} {
		out, err := a.run("config", "rollback", gen, "--document", "project")
		if err == nil || a.r.versions() != before {
			t.Errorf("rollback %q = %v (versions %d -> %d)\n%s", gen, err, before, a.r.versions(), out)
		}
	}
	if _, err := a.run("config", "rollback", "1", "--document", "other"); err == nil {
		t.Error("--document other was accepted")
	}
}

func TestRollbackOfTheCurrentGenerationWritesNothing(t *testing.T) {
	a, _, _ := rollbackRig(t)
	_, cur := a.r.object()
	before := a.r.versions()
	out, err := a.run("config", "rollback", itoa64(cur), "--document", "project")
	if err != nil || a.r.versions() != before || !strings.Contains(out, "already") {
		t.Errorf("rollback to the current generation = %v, versions %d -> %d\n%s", err, before, a.r.versions(), out)
	}
}

func TestRollbackOfAMovedBucketWritesNothing(t *testing.T) {
	a, first, _ := rollbackRig(t)
	old := projectPublishRace
	projectPublishRace = func(ctx context.Context, b *blobx.Bucket) {
		data, gen, _ := b.Read(ctx, infra.ProjectConfigObject)
		_, _ = b.ReplaceIfType(ctx, infra.ProjectConfigObject, append(data, "# moved\n"...), "application/yaml", gen, data)
	}
	t.Cleanup(func() { projectPublishRace = old })
	moved := a.r.versions() + 1
	out, err := a.run("config", "rollback", first, "--document", "project")
	if err == nil || !strings.Contains(err.Error(), "another publisher") || a.r.versions() != moved {
		t.Errorf("rollback = %v (versions now %d, want %d)\n%s", err, a.r.versions(), moved, out)
	}
}

func TestRollbackOfTheProjectDocumentRefusedInAgentSession(t *testing.T) {
	a, first, _ := rollbackRig(t)
	t.Setenv("CLAUDECODE", "1")
	before := a.r.versions()
	out, err := a.run("config", "rollback", first, "--document", "project")
	if err == nil || a.r.versions() != before || !strings.Contains(err.Error()+out, "CLAUDECODE") || len(err.Error()) > 140 {
		t.Errorf("rollback in an agent session = %v (versions %d -> %d)\n%s", err, before, a.r.versions(), out)
	}
}

func TestRollbackOfTheLayerRefusesAnAgentAndNeedsTheExecutableFlag(t *testing.T) {
	noAgentSession(t)
	a, _ := newCfgMachines(t)
	a.use()
	vs, err := a.r.bucket().ListVersions(context.Background(), config.ReposKey)
	if err != nil || len(vs) != 1 {
		t.Fatalf("layer versions = %v, %v", vs, err)
	}
	first := itoa64(vs[0].Generation)
	a.writeLayer(strings.Replace(a.layerText(), "sh build.sh", "sh other.sh", 1))
	if err := a.publishReposFile(); err != nil {
		t.Fatal(err)
	}
	versions := func() int {
		v, _ := a.r.bucket().ListVersions(context.Background(), config.ReposKey)
		return len(v)
	}
	before := versions()
	if out, err := a.run("config", "rollback", first, "--document", "layer"); err == nil || !strings.Contains(err.Error(), "--executable-changes") || versions() != before {
		t.Errorf("an executable rollback without the flag = %v\n%s", err, out)
	}
	t.Setenv("CLAUDECODE", "1")
	if out, err := a.run("config", "rollback", first, "--document", "layer", "--executable-changes"); err == nil || versions() != before {
		t.Errorf("an agent session with --executable-changes = %v\n%s", err, out)
	}
	noAgentSession(t)
	if out, err := a.run("config", "rollback", first, "--document", "layer", "--executable-changes", "-m", "undo"); err != nil || versions() != before+1 {
		t.Fatalf("the owner's rollback = %v\n%s", err, out)
	}
	if !strings.Contains(a.layerText(), "sh build.sh") {
		t.Errorf("the local repo settings file was not rolled back:\n%s", a.layerText())
	}
}

// layerRollbackRig has the layer at two generations, the second with another
// build command, and returns the first one's generation and bytes.
func layerRollbackRig(t *testing.T) (a *cfgMachine, first string, firstDoc string) {
	t.Helper()
	noAgentSession(t)
	a, _ = newCfgMachines(t)
	a.use()
	vs, err := a.r.bucket().ListVersions(context.Background(), config.ReposKey)
	if err != nil || len(vs) != 1 {
		t.Fatalf("layer versions = %v, %v", vs, err)
	}
	firstDoc = a.layerText()
	a.writeLayer(strings.Replace(firstDoc, "sh build.sh", "sh other.sh", 1))
	if err := a.publishReposFile(); err != nil {
		t.Fatal(err)
	}
	return a, itoa64(vs[0].Generation), firstDoc
}

func TestRollbackRefreshesTheRepositoryCopies(t *testing.T) {
	a, first, firstDoc := layerRollbackRig(t)
	f, err := os.OpenFile(a.cfg, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("repos:\n  owner/repo-a: { provider: github }\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	slug, err := task.Slug("github", "owner/repo-a")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := a.run("config", "rollback", first, "--document", "layer", "--executable-changes"); err != nil {
		t.Fatalf("rollback: %v\n%s", err, out)
	}
	got, _, err := a.r.bucket().Read(context.Background(), config.ReposCopyKey(slug))
	if err != nil || string(got) != firstDoc {
		t.Errorf("the repository copy = %q, %v; want the restored layer", got, err)
	}
}

func TestRollbackOfTheLayerRefusesABucketThatMovedMeanwhile(t *testing.T) {
	a, first, _ := layerRollbackRig(t)
	versions := func() int {
		v, _ := a.r.bucket().ListVersions(context.Background(), config.ReposKey)
		return len(v)
	}
	before := versions()
	old := layerPublishRace
	layerPublishRace = func(ctx context.Context, b *blobx.Bucket) {
		data, gen, _ := b.Read(ctx, config.ReposKey)
		_, _ = b.ReplaceIfType(ctx, config.ReposKey, append(data, "# moved\n"...), "application/yaml", gen, data)
	}
	t.Cleanup(func() { layerPublishRace = old })
	out, err := a.run("config", "rollback", first, "--document", "layer", "--executable-changes")
	if err == nil || !strings.Contains(err.Error(), "another publisher") || versions() != before+1 {
		t.Errorf("rollback = %v (layer versions %d, want %d)\n%s", err, versions(), before+1, out)
	}
}

func TestRollbackAsksTheAccessGate(t *testing.T) {
	a, first, _ := rollbackRig(t)
	db := gcpfake.NewRTDB(t)
	db.Set(budget.PathProject, "belong")
	db.Set(budget.PathMark, installMark("belong", "fugaro-belong"))
	db.Set(accesslib.PathNode, accessNodeDoc(userStored(t, settingsAccessRepoUser, accesslib.RoleAdmin, "bitbucket/acme/sandbox")))
	a.r.edit("max_parallel: 25", "max_parallel: 25\nbudget: { mode: enforce, per_run_usd: 5, firebase_project: "+initProject+", rtdb_url: "+db.URL+" }")
	userPairAs(t, settingsAccessRepoUser)
	before := a.r.versions()
	out, err := a.run("config", "rollback", first, "--document", "project")
	if err == nil || !strings.Contains(err.Error(), "admin at project scope") || a.r.versions() != before {
		t.Errorf("a repository-scoped admin's rollback = %v (versions %d -> %d)\n%s", err, before, a.r.versions(), out)
	}
}
