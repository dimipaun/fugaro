package cli

//fugaro:labels update

import (
	"context"
	"io"
	"regexp"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/report"
)

// TestPrintedPlanTakesTheSpinnerDown: a stage that prints its plan from Plan
// takes the step in flight down first and draws it again after.
func TestPrintedPlanTakesTheSpinnerDown(t *testing.T) {
	type planner interface {
		Plan(context.Context, initflow.Env) (initflow.Plan, error)
	}
	for _, c := range []struct {
		name string
		rig  func(t *testing.T) (*initRun, planner)
	}{
		{"policy", func(t *testing.T) (*initRun, planner) {
			f := newProjectFixture(t, "")
			f.db.Set(projectpolicy.PathShared(), v3Node(nil))
			h := newMigrationRig(t, f, &initOptions{})
			return h.s.e.r, h.s
		}},
		{"keys", func(t *testing.T) (*initRun, planner) {
			h := newCopyRig(t, nil, credsValue(t, "operator"))
			return h.s.e.r, h.s
		}},
		{"route", func(t *testing.T) (*initRun, planner) {
			h := newRouteRig(t, "")
			routeSeedBundle(t, h.sm, config.ReviewSigningKeySecret("alice")+": "+credsValue(t, "review"))
			routeSeedPolicy(t, h.f, map[string][]string{config.AnthropicKeyAccount: {"github/acme/app"}},
				[]string{"bitbucket/acme/other", "github/acme/app"}, nil)
			return h.s.e.r, h.s
		}},
		{"workspace", func(t *testing.T) (*initRun, planner) {
			h := newWSUpdateRig(t, newWSUpdateHome(t, wsOwnerTable+wsOwnerCap))
			return h.s.e.r, h.s
		}},
		{"version stamp", func(t *testing.T) (*initRun, planner) {
			r, _ := stampRig(t)
			publishedSeam(t, true)
			s := newVersionStampStage(stampEngine(t, r, &initOptions{door: updateDoor.name, yes: true}))
			return s.e.r, s
		}},
		{"image map retire", func(t *testing.T) (*initRun, planner) {
			rg := newMapRetireRig(t)
			e := rg.engine(t, &initOptions{yes: true})
			rg.node(t, withBothMembers())
			return e.r, newImageMapRetireStage(e)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			run, s := c.rig(t)
			out := &syncBuf{}
			run.cmd.SetOut(out)
			run.rep = report.New(report.Options{Out: out, IsTerminal: func(io.Writer) bool { return true }})
			step := run.rep.Step("Checking")
			defer step.Abandon()
			if _, err := s.Plan(t.Context(), initflow.Env{Yes: true}); err != nil {
				t.Fatal(err)
			}
			got := out.String()
			// A frame ends where the next write begins: on its erase, never on text.
			if regexp.MustCompile(`Checking \(\d+s\)[^\r]`).MatchString(got) {
				t.Errorf("the plan is printed on the spinner's line:\n%q", got)
			}
			if !strings.Contains(got, "\n") {
				t.Fatalf("no plan was printed: %q", got)
			}
			if last := got[strings.LastIndex(got, "\r")+1:]; !strings.Contains(last, "Checking (") {
				t.Errorf("the step is not drawn again after the plan: %q", got)
			}
		})
	}
}
