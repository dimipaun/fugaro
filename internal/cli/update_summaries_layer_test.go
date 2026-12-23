package cli

//fugaro:labels update

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rigor"
)

func TestStageSummariesLayer(t *testing.T) {
	fakeTerminal(t)
	cases := []struct {
		name                        string
		published, local, gen, want string
	}{
		{"seed", testProjectLayer, "", "", "seeded the layer file"},
		{"reseed", testProjectLayer, localEdit, "3", "re-seeded the layer file"},
		{"publish", testProjectLayer, localEdit, "0", "published the project layer (generation 0)"},
		{"record", testProjectLayer, testProjectLayer, "7", "recorded the layer generation"},
		{"shell", "", "", "", "wrote the minimal layer file"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newLayerStageRig(t, c.published, c.local, c.gen)
			out, err := r.s.Apply(context.Background(), initflow.Env{Yes: true})
			if err != nil {
				t.Fatalf("%v\n%s", err, r.out)
			}
			if !out.Changed || out.Summary != c.want {
				t.Errorf("outcome = %+v, want Summary %q", out, c.want)
			}
		})
	}
}

// A publish the roles refuse carries a warning, and a Summary would hide it.
func TestStageSummariesLayerKeepsAWarnedArm(t *testing.T) {
	r := newRigorStageRig(t, testProjectLayer, "", "", string(rigor.Critical))
	layerGateRoles(r)
	userPairAs(t, layerGateOperator)
	out, err := r.s.Apply(context.Background(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Changed || out.Summary != "" || !strings.Contains(r.out.String(), "warning: ") {
		t.Errorf("outcome = %+v\n%s", out, r.out)
	}
}

// The answer is written and the layer left unpublished: the line saying so
// must not be replaced by a Summary.
func TestStageSummariesLayerKeepsTheUnpublishedArm(t *testing.T) {
	r := newRigorStageRig(t, "", "", "", string(rigor.Critical))
	read := layerPublishedRead
	t.Cleanup(func() { layerPublishedRead = read })
	layerPublishedRead = func(context.Context, *localcfg.Config, string) ([]byte, int64, bool, error) {
		return nil, 0, false, errors.New("the bucket is not there")
	}
	out, err := r.s.Apply(context.Background(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Changed || out.Summary != "" || !strings.Contains(out.Detail, "left unpublished") || !strings.Contains(r.out.String(), "left unpublished") {
		t.Errorf("outcome = %+v\n%s", out, r.out)
	}
}

func TestStageSummariesLayerSkipHasNone(t *testing.T) {
	r := newLayerStageRig(t, testProjectLayer, testProjectLayer, "0")
	out, err := r.s.Apply(context.Background(), initflow.Env{Yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if out.Changed || out.Summary != "" {
		t.Errorf("outcome = %+v", out)
	}
}

func TestStageSummariesStamp(t *testing.T) {
	r, _ := stampRig(t)
	publishedSeam(t, true)
	res, out, err := runStampStage(t, r, &initOptions{door: updateDoor.name, yes: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := res.Stages[0].Summary; got != "required CLI 0.2.0" {
		t.Errorf("Summary = %q", got)
	}
	// Current: nothing moved, the line stays.
	res, out, err = runStampStage(t, r, &initOptions{door: updateDoor.name, yes: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if st := res.Stages[0]; st.Summary != "" || st.Detail != stampCurrentLine {
		t.Errorf("current stage = %+v", st)
	}
	// A raise names both releases.
	r, db := stampRig(t)
	seedUpdateStamp(t, db, "0.1.0")
	res, out, err = runStampStage(t, r, &initOptions{door: updateDoor.name, yes: true})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := res.Stages[0].Summary; got != "required CLI 0.1.0 → 0.2.0" {
		t.Errorf("Summary = %q", got)
	}
}

func TestStageSummariesWorkspace(t *testing.T) {
	h := newWSUpdateHome(t, wsOwnerTable+wsOwnerCap)
	r := newWSUpdateRig(t, h)
	fakeTerminal(t)
	oc, out, err := r.apply(t, false)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if want := "published the workspace record and credentials"; oc.Summary != want {
		t.Errorf("first publish Summary = %q, want %q", oc.Summary, want)
	}
	for _, c := range []struct {
		p    workspacePublication
		want string
	}{
		{workspacePublication{body: []byte("x")}, "published the workspace record"},
		{workspacePublication{body: []byte("x"), changes: make([]projectpolicy.WorkspaceChange, 1)}, "migrated the workspace record"},
		{workspacePublication{}, "published the workspace credentials"},
		{workspacePublication{body: []byte("x"), creds: &workspaceCredentialsPublication{body: []byte("y")}}, "published the workspace record and credentials"},
	} {
		if got := c.p.summary(); got != c.want {
			t.Errorf("summary = %q, want %q", got, c.want)
		}
	}
}

func TestStageSummariesReread(t *testing.T) {
	rereadReads(t)
	e := rereadEngine(t)
	e.repos(context.Background())
	e.afterServiceMoves("a", func(context.Context, []repoView) error { return nil })
	e.serviceMoves()
	out, err := newRereadStage(e).Apply(context.Background(), initflow.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if want := "read 1 repository after the move"; out.Summary != want {
		t.Errorf("Summary = %q, want %q", out.Summary, want)
	}
	// A warned re-check keeps its Detail beside the warning.
	_, out, err = rereadFailureRun(t, t.Context(), map[string]func(context.Context, []repoView) error{
		"b": func(context.Context, []repoView) error { return errors.New("refused") },
	}, "b")
	if err != nil || !out.Warned || out.Summary != "" {
		t.Errorf("warned outcome = %+v, %v", out, err)
	}
}

func TestEveryPolicyStageHasAGroup(t *testing.T) {
	for _, n := range []string{initflow.Layer, initflow.VersionStamp, initflow.Reread, initflow.Workspace} {
		if initflow.Group(n) != initflow.GroupCredentials {
			t.Errorf("group of %q = %q", n, initflow.Group(n))
		}
	}
}
