package cli

//fugaro:labels update

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
)

// rereadFailureRun registers the checks in order, moves the service and
// applies the reread stage.
func rereadFailureRun(t *testing.T, ctx context.Context, checks map[string]func(context.Context, []repoView) error, order ...string) (*initEngine, initflow.Outcome, error) {
	t.Helper()
	rereadReads(t)
	e := rereadEngine(t)
	e.repos(context.Background())
	for _, n := range order {
		e.afterServiceMoves(n, checks[n])
	}
	e.serviceMoves()
	out, err := newRereadStage(e).Apply(ctx, initflow.Env{})
	return e, out, err
}

func TestRereadFailingRecheckWarnsAndOthersRun(t *testing.T) {
	var ran []string
	mk := func(n string, err error) func(context.Context, []repoView) error {
		return func(context.Context, []repoView) error { ran = append(ran, n); return err }
	}
	e, out, err := rereadFailureRun(t, t.Context(), map[string]func(context.Context, []repoView) error{
		"a": mk("a", nil), "b": mk("b", errors.New("the service refused the read")), "c": mk("c", nil),
	}, "a", "b", "c")
	if err != nil {
		t.Fatalf("stage failed: %v", err)
	}
	if strings.Join(ran, "") != "abc" {
		t.Errorf("ran %v, want every re-check", ran)
	}
	if !out.Warned {
		t.Error("the stage should end warned")
	}
	w := e.r.res.Warnings
	if len(w) != 1 || !strings.Contains(w[0], "b re-check") || !strings.Contains(w[0], "refused the read") || len(w[0]) > 140 {
		t.Errorf("warnings = %q, want one short line naming b and its cause", w)
	}
}

func TestRereadRetirementHoldStaysNeedsYou(t *testing.T) {
	ran := false
	_, _, err := rereadFailureRun(t, t.Context(), map[string]func(context.Context, []repoView) error{
		"retire-roots": func(context.Context, []repoView) error {
			return &initflow.NeedsYouError{Left: initflow.Left{Stage: initflow.Reread, Text: "held"}}
		},
		"b": func(context.Context, []repoView) error { ran = true; return nil },
	}, "retire-roots", "b")
	var needs *initflow.NeedsYouError
	if !errors.As(err, &needs) {
		t.Fatalf("err = %v, want a needs-you", err)
	}
	if !ran {
		t.Error("later re-checks should still run before the hold is reported")
	}
}

func TestRereadCancellationStillStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	ran := false
	_, _, err := rereadFailureRun(t, ctx, map[string]func(context.Context, []repoView) error{
		"a": func(context.Context, []repoView) error { cancel(); return context.Canceled },
		"b": func(context.Context, []repoView) error { ran = true; return nil },
	}, "a", "b")
	if !errors.Is(err, context.Canceled) || ran {
		t.Errorf("err = %v, ran b = %v; want the cancellation to stop the stage", err, ran)
	}
}

func TestRereadDefaultEntryWithNoPolicyWarnsOnce(t *testing.T) {
	e, out, err := rereadFailureRun(t, t.Context(), map[string]func(context.Context, []repoView) error{
		"a": func(context.Context, []repoView) error {
			return errors.New("entry not published: policy gate refused it")
		},
	}, "a")
	if err != nil || !out.Warned || len(e.r.res.Warnings) != 1 {
		t.Fatalf("err=%v warned=%v warnings=%q", err, out.Warned, e.r.res.Warnings)
	}
	if !strings.Contains(e.r.res.Warnings[0], "not published") {
		t.Errorf("warning %q does not say what stayed unsaid", e.r.res.Warnings[0])
	}
}

func TestRereadGatedAndAgentRefusalsStop(t *testing.T) {
	for name, refusal := range map[string]error{
		"gated": fmt.Errorf("wrapped: %w", &initflow.GatedError{Reason: "refused"}),
		"agent": &initflow.AgentError{Marker: "CLAUDECODE"},
	} {
		t.Run(name, func(t *testing.T) {
			ran := false
			e, _, err := rereadFailureRun(t, t.Context(), map[string]func(context.Context, []repoView) error{
				"a": func(context.Context, []repoView) error { return refusal },
				"b": func(context.Context, []repoView) error { ran = true; return nil },
			}, "a", "b")
			if err == nil || ran || len(e.r.res.Warnings) != 0 {
				t.Errorf("err=%v ran b=%v warnings=%q; want the refusal returned and no warning", err, ran, e.r.res.Warnings)
			}
		})
	}
}

func TestRereadBillingPauseIsKeptAsFirstHold(t *testing.T) {
	ran := false
	first := &initflow.BillingPausedError{Left: initflow.Left{Text: "first"}}
	_, _, err := rereadFailureRun(t, t.Context(), map[string]func(context.Context, []repoView) error{
		"a": func(context.Context, []repoView) error { return fmt.Errorf("wrapped: %w", first) },
		"b": func(context.Context, []repoView) error {
			return &initflow.NeedsYouError{Left: initflow.Left{Text: "second"}}
		},
		"c": func(context.Context, []repoView) error { ran = true; return nil },
	}, "a", "b", "c")
	if !errors.Is(err, first) && !errors.As(err, new(*initflow.BillingPausedError)) {
		t.Fatalf("err = %v, want the first hold", err)
	}
	if !ran {
		t.Error("later re-checks should still run")
	}
}
