package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

func TestUpdatePrintsOneProjectHeader(t *testing.T) {
	var buf bytes.Buffer
	lc := &localcfg.Config{Name: "aurora", GCPProject: "proj-1"}
	printProjectHeader(&buf, lc)
	printProjectHeader(&buf, lc)
	if n := strings.Count(buf.String(), "project: aurora (GCP proj-1)"); n != 1 {
		t.Fatalf("header printed %d times on one stream:\n%s", n, buf.String())
	}
	printProjectHeader(&buf, &localcfg.Config{Name: "delta", GCPProject: "proj-2"})
	if !strings.Contains(buf.String(), "project: delta (GCP proj-2)") {
		t.Fatalf("another project's header is not printed:\n%s", buf.String())
	}

	r := newConvergeRig(t, v7Node())
	currentRelease(t)
	isolateState(t)
	_ = r
	fakeTerminal(t)
	out, err := executeConsole(t, "update")
	if err != nil {
		t.Fatalf("fugaro update failed (exit %d): %v\n%s", ExitCode(err), err, out)
	}
	header := regexp.MustCompile(`project: [a-z0-9-]+ \(GCP [a-z0-9-]+\)`)
	if n := len(header.FindAllString(out, -1)); n != 1 {
		t.Fatalf("update printed the project header %d times, want 1:\n%s", n, out)
	}
}

func TestNestedRefreshIsQuiet(t *testing.T) {
	_, _ = upgradeRig(t)
	old := newRefreshSteps
	newRefreshSteps = func(r *initRun, e *initEngine, p *refreshPlan) refreshSteps {
		return refreshSteps{
			base:     func(context.Context) error { return nil },
			reload:   func(context.Context) (*refreshTarget, error) { return &refreshTarget{lc: p.lc, cfg: p.cfg}, nil },
			checkJob: func(context.Context, *refreshTarget) error { return nil },
			builds:   func(context.Context, *refreshTarget) error { return nil },
		}
	}
	t.Cleanup(func() { newRefreshSteps = old })
	fakeTerminal(t)

	out, log := &syncBuf{}, &syncBuf{}
	o := &initOptions{}
	cmd := newUpdateCmdWith(o)
	cmd.SetContext(context.Background())
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(out)
	cmd.SetErr(&syncBuf{})
	loc, ok := pluginwire.Locate(".")
	if !ok {
		t.Fatal("not in a checkout")
	}
	u := &stepCtx{cmd: cmd, w: out, loc: loc,
		o: stepOptions{refresh: refreshOptions{
			imageSource: o.imageSource, expectDigests: o.expectDigests, cloud: o.cloud,
			in: cmd.InOrStdin(), out: out, detail: log}},
		agent: agentMarker(func(string) string { return "" }, true)}
	if r := cloudStep(context.Background(), u); r.state == stepFailed {
		t.Fatalf("cloud step failed: %s", r.reason)
	}
	for _, s := range []string{"step 2, base:", "step 3, the daily image check job:", "step 4, builds:", "image refresh of", "is done"} {
		if strings.Contains(out.String(), s) {
			t.Errorf("the screen has %q:\n%s", s, out.String())
		}
		if !strings.Contains(log.String(), s) {
			t.Errorf("the log lacks %q:\n%s", s, log.String())
		}
	}
}
