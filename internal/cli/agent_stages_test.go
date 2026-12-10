package cli

//fugaro:labels unplaced

import (
	"context"
	"go/ast"
	"go/token"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/initflow"
)

// lineSaying is the one line of text that says everything in wants, or a
// failure: a skip that scatters what it has to say over two lines is not the
// one line a person is given here. The result's detail and the run's account
// are read together because the account is where a person reads it and a row
// carries the detail it was composed from.
func lineSaying(t *testing.T, text string, wants ...string) string {
	t.Helper()
	for _, l := range strings.Split(text, "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		if slices.ContainsFunc(wants, func(w string) bool { return !strings.Contains(l, w) }) {
			continue
		}
		return l
	}
	t.Fatalf("no one line the run said carries %q:\n%s", wants, text)
	return ""
}

// TestAgentSecretsStageSkipsWithLine: a coding agent's session takes no secret
// value (D3347: a value is nobody else's to type), and since D3425 it is not a
// step the run stops on either. The stage answers with one line naming what is
// missing and the command that stores it, and the update goes on past the
// stage -- a person reads the line afterwards and runs the commands.
//
// Both doors answer that way: the checkout door's Check, which is the door a
// `fugaro setup` in a coding agent's session reaches, and the update door's
// checkList, whose lines name the repository of the list each missing name
// belongs to. The line is the stage's own in the result on one door and in the
// run's account on the other -- the list door reports one line per repository,
// and the loop composes the result's detail from those -- so the test reads
// both, which is where a person reads it either way. Neither line names the
// marker the session was recognised by: what a person does about it is the same
// whatever the session is.
func TestAgentSecretsStageSkipsWithLine(t *testing.T) {
	for _, tc := range []struct {
		name string
		door string
		want []string
	}{
		{"the checkout door", "", []string{"no value stored for bitbucket-token", "fugaro secrets set bitbucket-token"}},
		// The list door's own lines say what each repository is missing, one
		// line each, so the skip's line is the command that stores it -- which
		// names the repository and the secret both.
		{"the update door", updateDoor.name, []string{"fugaro secrets set bitbucket-token --repo acme/app"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeTerminal(t) // a real terminal opens no prompt for a session either
			noAgentSession(t)
			var opts []func(*initOptions)
			if tc.door != "" {
				opts = append(opts, func(o *initOptions) { o.door = tc.door })
			}
			r := newSecretsRig(t, bitbucketOrigin, strings.NewReader("value\n"), opts...)
			// The other name these jobs mount is stored, so the line is about
			// the one that is not.
			r.store.seedProject(r.e.lc.Name, "claude-oauth-token", "stored-already-0001")
			r.store.seed(bitbucketSlug, "claude-oauth-token", "stored-already-0001")
			agentSession(t)
			lr := waitLoop(t, r.start(context.Background()))
			if lr.err != nil {
				t.Fatalf("the run stopped where it may take no value: %v", lr.err)
			}
			if got := stateOf(lr.res, initflow.Secrets); got != initflow.Skipped {
				t.Fatalf("state = %q, want skipped: the update goes on past the stage", got)
			}
			if len(lr.res.Left) != 0 {
				t.Fatalf("the stage left a step for the user: %+v", lr.res.Left)
			}
			line := lineSaying(t, stageDetailOf(lr.res, initflow.Secrets)+"\n"+r.out.String(), tc.want...)
			if strings.Contains(line, "CLAUDECODE") {
				t.Errorf("the line names the marker this session was recognised by, which a person reading it has no use for: %q", line)
			}
			if n := len([]rune(line)); n > maxMessageChars {
				t.Errorf("the skip is %d characters for one missing name, and a line a person reads is at most %d: %q", n, maxMessageChars, line)
			}
			if r.store.setCalls() != 0 {
				t.Error("a value was stored where none may be taken")
			}
		})
	}
}

// TestAgentStagesHaveNoOwnRefusal is AG2b's pin on D3425 for the four stages
// that carried a refusal of their own: `fugaro update` runs every stage in a
// coding agent's session, and a stage no longer decides that by the session it
// is in. The fences that keep a step out of such a session are the run's --
// init.go's confirmation for a step that is money or permanent, and the gate
// for a root only an opted-in installation applies -- so no stage of these four
// writes an AgentError or an AgentRefusal, and none reaches for a refusal of
// the session's own either.
//
// The walk is over the syntax tree rather than the text, so a comment saying
// "the loop refuses it" satisfies nothing here: only a call or a composite
// literal does. init_layer_stage.go, whose stage keeps its refusal (it is
// SelfConfirming and already on the keep list), is the control: the same walk
// finds a refusal there, so a pass on the four files is the stages' doing and
// not a scan that reads nothing.
//
// Mutations (verified, run and restored): put the compute stage's Apply fence
// back (`return initflow.Outcome{}, &initflow.AgentError{Marker: m}`) and the
// walk fails naming init_compute.go; make it write `userErr(...,
// initflow.AgentRefusal(m))` instead and the walk fails naming the call.
func TestAgentStagesHaveNoOwnRefusal(t *testing.T) {
	const why = "D3425: an agent's session runs update's stages, and what keeps a step out of one is the run's fence -- the confirmation of a money-or-permanent step, or the gate -- and never the stage's own refusal"
	src := parseCensusSource(t)
	refusals := func(file string) []token.Position {
		f := src.files[file]
		if f == nil {
			t.Fatalf("%s is not one of this package's sources, so its half of D3425 is unchecked here", file)
		}
		var out []token.Position
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CompositeLit:
				if strings.HasSuffix(calleeName(x.Type), "AgentError") {
					out = append(out, src.fset.Position(x.Pos()))
				}
			case *ast.CallExpr:
				// calleeName spells a call through a package or a receiver,
				// so a stage's own helper ending in AgentRefusal and
				// initflow.AgentRefusal(m) are both found, and the literals
				// above cover both a plain AgentError and an
				// &initflow.AgentError{}.
				if strings.HasSuffix(calleeName(x.Fun), "AgentRefusal") {
					out = append(out, src.fset.Position(x.Pos()))
				}
			}
			return true
		})
		return out
	}
	stages := []string{"initsecrets.go", "init_compute.go", "init_orchestrator_stage.go", "init_checkout_upgrade.go"}
	for _, file := range stages {
		if at := refusals(file); len(at) > 0 {
			t.Errorf("%s still decides on the session it runs in: %v; %s", file, at, why)
		}
	}
	keep := "init_layer_stage.go"
	if at := refusals(keep); len(at) == 0 {
		t.Errorf("the walk finds no agent refusal in %s either, and that stage keeps its own: %s is not a control, so the pass above proves nothing", keep, keep)
	}
}
