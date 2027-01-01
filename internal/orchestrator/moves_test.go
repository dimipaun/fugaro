package orchestrator_test

//fugaro:labels orchestrator

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// stalledPR is a draft with every fact known and every move open to it.
func stalledPR() orchestrator.Situation {
	return orchestrator.Situation{
		Class: failure.ReviewNotConverged, HasPR: new(true),
		TestsPassed: true, NoOpenBlocker: true, NoSecurityPath: true, LandingPolicy: "signed-sensitive",
		CapReached: new(false), RunsLeft: new(3), InfraRetries: new(0),
		Strengths: map[string]int{"small": 1, "big": 2}, Engine: "small",
		ReworkedSame: new(false), RestartedSame: new(false), WasSplit: new(false),
		Footprint: []string{"internal/**"},
	}
}

func noPR() orchestrator.Situation {
	s := stalledPR()
	s.HasPR = new(false)
	return s
}

func offersText(offers []runstore.MoveOffer) string {
	var out []string
	for _, o := range offers {
		s := string(o.Move)
		for _, e := range o.Engines {
			s += ":" + string(e)
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

type movesCase struct {
	name  string
	base  func() orchestrator.Situation
	edit  func(*orchestrator.Situation)
	judge bool
	want  string
}

func runMoves(t *testing.T, cases []movesCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := c.base()
			if c.edit != nil {
				c.edit(&s)
			}
			offers, judge := orchestrator.Moves(s)
			if got := offersText(offers); got != c.want || judge != c.judge {
				t.Errorf("Moves = %q judge %v, want %q judge %v", got, judge, c.want, c.judge)
			}
		})
	}
}

const allMoves = "land rework:same:higher restart:same:higher split ask_person"

func TestMoves(t *testing.T) {
	type S = orchestrator.Situation
	noLand := strings.TrimPrefix(allMoves, "land ")
	cases := []movesCase{
		{"every move", stalledPR, nil, true, allMoves},
		{"ready", stalledPR, func(s *S) { s.Class, s.Ready = "", true }, false, "land"},
		{"ready at the cap still goes to the gates", stalledPR, func(s *S) { s.Class, s.Ready, s.CapReached = "", true, new(true) }, false, "land"},
		{"conflict", stalledPR, func(s *S) { s.Conflict = true }, false, "rebase"},
		{"ready with a conflict", stalledPR, func(s *S) { s.Class, s.Ready, s.Conflict = "", true, true }, false, "rebase"},
		{"conflict with no runs", stalledPR, func(s *S) { s.Conflict, s.RunsLeft = true, new(0) }, false, "ask_person"},
		{"a rebase that failed on infrastructure", stalledPR, func(s *S) { s.Conflict, s.Class, s.RunsLeft = true, failure.InfraError, new(1) }, false, "rebase"},
		{"the same with no runs", stalledPR, func(s *S) { s.Conflict, s.Class, s.RunsLeft = true, failure.InfraError, new(0) }, false, "ask_person"},
		{"conflict with runs unknown", stalledPR, func(s *S) { s.Conflict, s.RunsLeft = true, nil }, false, "ask_person"},
		{"infrastructure", stalledPR, func(s *S) { s.Class = failure.TransportFailed }, false, "retry:same"},
		{"infrastructure, one retry spent", stalledPR, func(s *S) { s.Class, s.InfraRetries = failure.InfraError, new(1) }, false, "retry:same"},
		{"infrastructure, both retries spent", stalledPR, func(s *S) { s.Class, s.InfraRetries = failure.Crash, new(2) }, false, "ask_person"},
		{"infrastructure, retries unknown", stalledPR, func(s *S) { s.Class, s.InfraRetries = failure.Crash, nil }, false, "ask_person"},
		{"infrastructure at the cap", stalledPR, func(s *S) { s.Class, s.CapReached = failure.StageNoResult, new(true) }, false, "ask_person"},
		{"stage timeout is the work's", stalledPR, func(s *S) { s.Class = failure.StageTimeout }, true, allMoves},
		{"unclassified", stalledPR, func(s *S) { s.Class = failure.Unclassified }, false, "ask_person"},
		{"a class of a newer release", stalledPR, func(s *S) { s.Class = "from_the_future" }, false, "ask_person"},
		{"pull request unknown", stalledPR, func(s *S) { s.HasPR = nil }, false, "ask_person"},
		{"ready with no pull request known", stalledPR, func(s *S) { s.HasPR, s.Ready = nil, true }, false, "ask_person"},

		{"tests not passed", stalledPR, func(s *S) { s.TestsPassed = false }, true, noLand},
		{"an open blocker", stalledPR, func(s *S) { s.NoOpenBlocker = false }, true, noLand},
		{"a security path", stalledPR, func(s *S) { s.NoSecurityPath = false }, true, noLand},
		{"manual landing", stalledPR, func(s *S) { s.LandingPolicy = "manual" }, true, noLand},
		{"landing policy unknown", stalledPR, func(s *S) { s.LandingPolicy = "" }, true, noLand},
		{"a landing policy of a newer release", stalledPR, func(s *S) { s.LandingPolicy = "signed-by-two" }, true, noLand},
		{"in-job landing", stalledPR, func(s *S) { s.LandingPolicy = "in-job" }, true, allMoves},
		{"signed-all landing", stalledPR, func(s *S) { s.LandingPolicy = "signed-all" }, true, allMoves},

		{"no runs left", stalledPR, func(s *S) { s.RunsLeft = new(0) }, false, "ask_person"},
		{"a reached cap", stalledPR, func(s *S) { s.CapReached = new(true) }, false, "ask_person"},
		{"runs unknown", stalledPR, func(s *S) { s.RunsLeft = nil }, true, "land ask_person"},
		{"cap unknown", stalledPR, func(s *S) { s.CapReached = nil }, true, "land ask_person"},
		{"nothing but a person is not judged", stalledPR, func(s *S) { s.RunsLeft, s.TestsPassed = nil, false }, false, "ask_person"},

		{"reworked on this engine", stalledPR, func(s *S) { s.ReworkedSame = new(true) }, true, "land rework:higher restart:same:higher split ask_person"},
		{"restarted on this engine", stalledPR, func(s *S) { s.RestartedSame = new(true) }, true, "land rework:same:higher restart:higher split ask_person"},
		{"history unknown", stalledPR, func(s *S) { s.ReworkedSame, s.RestartedSame = nil, nil }, true, "land rework:higher restart:higher split ask_person"},
		{"already on the highest", stalledPR, func(s *S) { s.Engine = "big" }, true, "land rework:same restart:same split ask_person"},
		{"highest and both spent", stalledPR, func(s *S) { s.Engine, s.ReworkedSame, s.RestartedSame = "big", new(true), new(true) }, true, "land split ask_person"},

		{"two runs left still split", stalledPR, func(s *S) { s.RunsLeft = new(2) }, true, allMoves},
		{"one run left is no split", stalledPR, func(s *S) { s.RunsLeft = new(1) }, true, strings.Replace(allMoves, "split ", "", 1)},
		{"split already", stalledPR, func(s *S) { s.WasSplit = new(true) }, true, strings.Replace(allMoves, "split ", "", 1)},
		{"split history unknown", stalledPR, func(s *S) { s.WasSplit = nil }, true, strings.Replace(allMoves, "split ", "", 1)},
		{"a piece", stalledPR, func(s *S) { s.SplitFrom = "parent" }, true, strings.Replace(allMoves, "split ", "", 1)},
		{"no footprint", stalledPR, func(s *S) { s.Footprint = nil }, true, strings.Replace(allMoves, "split ", "", 1)},
	}
	for _, c := range []failure.Class{
		failure.HaltedBudget, failure.HaltedGovernance, failure.TimeBudgetExhausted, failure.HaltedCredential,
		failure.NoCredential, failure.NoClaudeToken, failure.HaltedKillSwitch, failure.ProviderAuthRefused,
		failure.Cancelled, failure.Environment, failure.ConfigInvalid,
	} {
		cases = append(cases, movesCase{fmt.Sprintf("stop %s", c), stalledPR, func(s *S) { s.Class, s.Conflict = c, true }, false, "ask_person"})
	}
	runMoves(t, cases)
}

func TestMovesWithNoPullRequest(t *testing.T) {
	type S = orchestrator.Situation
	runMoves(t, []movesCase{
		{"next engine", noPR, nil, false, "restart:higher"},
		{"stage timeout too", noPR, func(s *S) { s.Class = failure.StageTimeout }, false, "restart:higher"},
		{"on the highest", noPR, func(s *S) { s.Engine = "big" }, false, "restart:same"},
		{"no engines", noPR, func(s *S) { s.Strengths, s.Engine = nil, "" }, false, "restart:same"},
		{"the same one again while the limit allows", noPR, func(s *S) { s.Engine, s.RestartedSame = "big", new(true) }, false, "restart:same"},
		{"no runs left", noPR, func(s *S) { s.RunsLeft = new(0) }, false, "ask_person"},
		{"runs unknown", noPR, func(s *S) { s.RunsLeft = nil }, false, "ask_person"},
		{"cap unknown", noPR, func(s *S) { s.CapReached = nil }, false, "ask_person"},
		{"nothing failed", noPR, func(s *S) { s.Class = "" }, false, "ask_person"},
		{"infrastructure retries first", noPR, func(s *S) { s.Class = failure.GitProviderError }, false, "retry:same"},
	})
}

// A class added to internal/failure needs a row here: without a decision it
// would fall through to a paid restart.
func TestMovesDecideEveryClass(t *testing.T) {
	const person, retry, restart = "ask_person", "retry:same", "restart:higher"
	want := map[failure.Class]string{
		failure.ReviewNotConverged: restart, failure.ReviewUnread: restart, failure.TestsFailed: restart,
		failure.VerifyTimeout: restart, failure.UnverifiedFinalCommit: restart, failure.NoCommits: restart,
		failure.StageTimeout: restart, failure.BranchMoved: restart,

		failure.StageErrorUnexplained: retry, failure.TransportFailed: retry, failure.StageNoResult: retry, failure.Crash: retry,
		failure.PreflightFailed: retry, failure.GitProviderError: retry, failure.InfraError: retry,

		failure.HaltedBudget: person, failure.HaltedGovernance: person, failure.TimeBudgetExhausted: person,
		failure.HaltedCredential: person, failure.NoCredential: person, failure.NoClaudeToken: person,
		failure.HaltedKillSwitch: person, failure.ProviderAuthRefused: person, failure.Cancelled: person,
		failure.Environment: person, failure.ConfigInvalid: person, failure.Unclassified: person,
	}
	for _, c := range failure.Classes() {
		s := noPR()
		s.Class = c
		offers, judge := orchestrator.Moves(s)
		if got := offersText(offers); want[c] == "" || got != want[c] || judge {
			t.Errorf("%s: Moves = %q judge %v, want %q", c, got, judge, want[c])
		}
	}
}

func TestMovesNoEngineIsBelowTheLowest(t *testing.T) {
	type S = orchestrator.Situation
	runMoves(t, []movesCase{
		{"no engine", stalledPR, func(s *S) { s.Engine = "" }, true, allMoves},
		{"one with no strength", stalledPR, func(s *S) { s.Engine = "unranked" }, true, allMoves},
		{"no engine defined", stalledPR, func(s *S) { s.Strengths, s.Engine = nil, "" }, true, "land rework:same restart:same split ask_person"},
	})
}

// A move names what to do and on which engine step: there is nowhere for a
// rigor to change.
func TestMovesNeverChangeRigor(t *testing.T) {
	var members []string
	for f := range reflect.TypeFor[runstore.MoveOffer]().Fields() {
		members = append(members, f.Name)
	}
	if !slices.Equal(members, []string{"Move", "Engines"}) {
		t.Fatalf("MoveOffer has %v: a move must not carry a rigor", members)
	}
}
