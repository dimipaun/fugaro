package initflow

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/report"
)

// summaryStage is a stage whose apply answers a fixed Outcome.
type summaryStage struct {
	name string
	out  Outcome
}

func (s *summaryStage) Name() string                          { return s.name }
func (s *summaryStage) Check(context.Context) (Status, error) { return Status{State: Todo}, nil }
func (s *summaryStage) Plan(context.Context, Env) (Plan, error) {
	return Plan{Detail: "x"}, nil
}
func (s *summaryStage) Apply(context.Context, Env) (Outcome, error) { return s.out, nil }
func (s *summaryStage) Verify(context.Context) error                { return nil }
func (s *summaryStage) Left() Left                                  { return Left{Stage: s.name, Text: "x"} }

func runSummary(t *testing.T, out Outcome, redact ...string) (*Result, string) {
	res, screen, _ := runSummaryLog(t, &summaryStage{name: Preflight, out: out}, redact...)
	return res, screen
}

type sumSink struct{ bytes.Buffer }

func (*sumSink) Path() string { return "test.log" }
func (*sumSink) Close() error { return nil }

func runSummaryLog(t *testing.T, st Stage, redact ...string) (*Result, string, string) {
	t.Helper()
	var buf bytes.Buffer
	var sink sumSink
	opts := yesOpts()
	opts.Out, opts.Redact = &buf, redact
	opts.Report = reporterTo(&buf, report.Options{Brief: true, Sink: &sink})
	res, err := Run(context.Background(), []Stage{st}, opts)
	if err != nil {
		t.Fatal(err)
	}
	return res, buf.String(), sink.String()
}

func TestEveryStepHasAGroup(t *testing.T) {
	stages := Names()
	six := map[string]bool{GroupPreflight: true, GroupInfrastructure: true, GroupImages: true,
		GroupCredentials: true, GroupRepositories: true, GroupMachine: true}
	for _, n := range stages {
		if g := Group(n); !six[g] {
			t.Errorf("stage %q has group %q, want one of the six", n, g)
		}
	}
	if g := Group("no such step"); g != "" {
		t.Errorf("an unknown name has group %q, want none", g)
	}
}

func TestScreenLineShowsSummaryOrName(t *testing.T) {
	long := "4 resources changed, then a long account that a cut would leave ending mid-sentence, with more after it"
	_, got := runSummary(t, Outcome{Changed: true, Detail: long, Summary: "4 resources updated"})
	if !strings.Contains(got, "4 resources updated") || strings.Contains(got, "mid-sentence") {
		t.Errorf("a step with a summary draws:\n%s", got)
	}
	_, got = runSummary(t, Outcome{Changed: true, Detail: long})
	if want := report.Short(long); want == long || !strings.Contains(got, DisplayName(Preflight)+" "+want) {
		t.Errorf("a step with no summary draws Short(Detail) %q:\n%s", want, got)
	}
}

func TestSummaryIsRedacted(t *testing.T) {
	res, got := runSummary(t, Outcome{Changed: true, Summary: "used hunter2", Todo: []string{"set hunter2\x1b[31m\nnext"}}, "hunter2")
	st := res.Stages[0]
	if strings.Contains(st.Summary+strings.Join(st.Todo, "")+got, "hunter2") {
		t.Errorf("a redacted value reached the result or the screen: %+v\n%s", st, got)
	}
	if st.Summary != "used [redacted]" || len(st.Todo) != 1 || strings.ContainsAny(st.Todo[0], "\x1b\n") || !strings.HasPrefix(st.Todo[0], "set [redacted]") {
		t.Errorf("summary and todo = %q, %q", st.Summary, st.Todo)
	}
}

func TestScreenLineKeepsDetailWhereItIsTheReason(t *testing.T) {
	_, got := runSummary(t, Outcome{Changed: true, Detail: "reason-left-behind", Summary: "ignored",
		Left: &Left{Stage: Preflight, Kind: LeftPrompt, Text: "do the rest"}})
	if !strings.Contains(got, "reason-left-behind") && !strings.Contains(got, "do the rest") {
		t.Errorf("a step with a Left lost its text:\n%s", got)
	}
	if strings.Contains(got, "ignored") {
		t.Errorf("a step with a Left shows its summary:\n%s", got)
	}
	_, got, _ = runSummaryLog(t, &skipStage{summaryStage{name: Preflight}})
	if !strings.Contains(got, DisplayName(Preflight)+" skip-reason") {
		t.Errorf("a skipped step lost its reason:\n%s", got)
	}
}

type skipStage struct{ summaryStage }

func (*skipStage) Check(context.Context) (Status, error) {
	return Status{State: Skipped, Detail: "skip-reason"}, nil
}

func TestLogKeepsTheWholeDetail(t *testing.T) {
	_, _, log := runSummaryLog(t, &summaryStage{name: Preflight, out: Outcome{Changed: true,
		Detail: "the whole account, which the screen never shows", Summary: "short"}})
	if !strings.Contains(log, "the whole account, which the screen never shows") {
		t.Errorf("the log lost Detail:\n%s", log)
	}
}
