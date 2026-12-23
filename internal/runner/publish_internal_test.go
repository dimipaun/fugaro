package runner

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"gocloud.dev/blob/memblob"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	jobfence "github.com/dimipaun/fugaro/internal/fence"
	"github.com/dimipaun/fugaro/internal/procgroup"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// publishRun is a local run that has just ended ready, with one publication
// whose secret is exposed as a file.
func publishRun(t *testing.T) *run {
	t.Helper()
	bucket := memblob.OpenBucket(nil)
	t.Cleanup(func() { bucket.Close() })
	r := &run{
		d: Deps{Local: true, WorkDir: t.TempDir(), Log: slog.New(slog.DiscardHandler), Now: time.Now,
			Store: runstore.Open(bucket, "acme-app", "run-2"), Env: []string{"DEPLOY=file-secret-value-19"}},
		spec: &task.Spec{Publish: []string{"lib"}},
		rec:  &runstore.Record{Outcome: runstore.OutcomeReady, PushedHead: "abc"},
		env:  []string{"PATH=" + os.Getenv("PATH"), "DEPLOY=must-not-reach-version"},
	}
	r.wf.Publications = []config.Publication{{
		Names:   []string{"lib"},
		Build:   []string{`cat "$DEPLOY" > built; printf %s "$DEPLOY" > path`},
		Version: []string{`test -z "$DEPLOY" && echo noise && echo 2.0.0`},
		Secrets: []config.Secret{{Name: "deploy", Env: "DEPLOY", File: true}},
	}}
	return r
}

func TestPublishFileSecretAndReused(t *testing.T) {
	r := publishRun(t)
	t.Cleanup(r.removeSecretFiles)
	r.publish(context.Background())
	if len(r.rec.Publications) != 1 || r.rec.Publications[0].Status != runstore.PublicationPublished || r.rec.Publications[0].Version != "2.0.0" {
		t.Fatalf("publications = %+v", r.rec.Publications)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(r.d.WorkDir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if read("built") != "file-secret-value-19" {
		t.Errorf("the build read %q", read("built"))
	}
	if _, err := os.Stat(read("path")); err == nil {
		t.Error("the secret's file outlived the build")
	}
	if !slices.Equal(r.d.Env, []string{"DEPLOY=file-secret-value-19"}) || !slices.Contains(r.secretList(), "file-secret-value-19") {
		t.Errorf("env = %v", r.d.Env)
	}

	// The same commit after it: the chain's record answers, nothing is built.
	prev := r.d.Store.Sibling("run-1")
	if err := prev.WriteRecord(context.Background(), &runstore.Record{Version: 1, RunID: "run-1", Publications: r.rec.Publications}); err != nil {
		t.Fatal(err)
	}
	again := publishRun(t)
	again.d.Store, again.spec.PreviousRun = r.d.Store, "run-1"
	again.publish(context.Background())
	if len(again.rec.Publications) != 1 || again.rec.Publications[0].Status != runstore.PublicationReused {
		t.Fatalf("publications = %+v", again.rec.Publications)
	}
	if _, err := os.Stat(filepath.Join(again.d.WorkDir, "built")); err == nil {
		t.Error("a reused version was built again")
	}
}

// TestPublishUnfencedRefused: a cloud run whose agent ran unfenced runs no
// command of the publication at all.
func TestPublishUnfencedRefused(t *testing.T) {
	prev := IsolationOff
	IsolationOff = false
	defer func() { IsolationOff = prev }()
	r := publishRun(t)
	r.d.Local = false
	r.publish(context.Background())
	if p := r.rec.Publications; len(p) != 1 || p[0].Status != runstore.PublicationFailed || !strings.Contains(p[0].Reason, "unfenced") || p[0].Version != "" {
		t.Fatalf("publications = %+v", p)
	}

	// Through the gateway, but one stage ran on an account of its own.
	mixed := publishRun(t)
	mixed.d.Local, mixed.gwAgent = false, &agent.Gateway{}
	mixed.mixedStages = map[string]string{"review": "team-a"}
	mixed.publish(context.Background())
	if p := mixed.rec.Publications; len(p) != 1 || p[0].Status != runstore.PublicationFailed || !strings.Contains(p[0].Reason, "account of its own") {
		t.Fatalf("publications = %+v", p)
	}
}

// TestFencedStageLeavesNoProcess (U1): a process a fenced stage detached into
// a session of its own is gone when the stage's command returns, so none is
// left to watch `publish`.
func TestFencedStageLeavesNoProcess(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the fence is Linux's")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := jobfence.Probe(ctx); err != nil {
		t.Skipf("this kernel cannot give the fence: %v", err)
	}
	marker := filepath.Join(t.TempDir(), "survived")
	code, err := procgroup.Run(ctx, procgroup.Cmd{Name: "sh", Fence: jobfence.Argv(jobfence.Options{}),
		Args: []string{"-c", `setsid sh -c 'sleep 2; touch ` + marker + `' >/dev/null 2>&1 & sleep 0.5`}})
	if code != 0 || err != nil {
		t.Fatalf("the fenced command: %d %v", code, err)
	}
	time.Sleep(3 * time.Second)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the detached process outlived its fence")
	}
}
