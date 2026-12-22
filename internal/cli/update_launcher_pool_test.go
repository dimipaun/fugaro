package cli

//fugaro:labels update

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/routing"
)

func lpEngine(t *testing.T, localMode string, table routing.Table) (*initEngine, *gcpfake.RTDB) {
	t.Helper()
	e, db, _ := poolBudgetRig(t, localMode, true)
	e.r.o = &initOptions{}
	e.r.o.door = updateDoor.name
	e.lc.ModelRouting = table
	return e, db
}

func kinds(c []routing.Source) []routing.Kind {
	var k []routing.Kind
	for _, s := range c {
		k = append(k, s.Kind)
	}
	return k
}

var claudePaid = routing.Entry{Match: "claude-*", Chain: []routing.Source{{Kind: routing.KindPool, Pool: "team"}, {Kind: routing.KindAnthropic}}}

func TestLauncherPoolGoesFirstInClaudeChains(t *testing.T) {
	e, db := lpEngine(t, "", routing.Table{claudePaid})
	e.putLauncherPoolFirst(context.Background())
	got := kinds(e.lc.ModelRouting[0].Chain)
	if len(got) != 3 || got[0] != routing.KindLauncherPool {
		t.Errorf("chain = %v, want launcher-pool first", got)
	}
	if db.Value(budget.PathMode) != budget.ModeEnforce || !e.launcherPoolInserted {
		t.Errorf("a chain that pays needs the budget enforced: mode %v", db.Value(budget.PathMode))
	}
}

func TestLauncherPoolLeavesNonClaudeChains(t *testing.T) {
	table := routing.Table{
		{Match: "gpt-*", Chain: []routing.Source{{Kind: routing.KindPool, Pool: "team"}}},
		{Match: "claude-*", Chain: []routing.Source{{Kind: routing.KindProvider, Provider: "x"}}},
		{Match: "*", Chain: []routing.Source{{Kind: routing.KindPool, Pool: "team"}}},
	}
	e, _ := lpEngine(t, "", table)
	e.putLauncherPoolFirst(context.Background())
	for i, en := range e.lc.ModelRouting {
		if len(en.Chain) != len(table[i].Chain) || en.Chain[0].Kind == routing.KindLauncherPool {
			t.Errorf("entry %s changed: %v", en.Match, kinds(en.Chain))
		}
	}
}

func TestLauncherPoolInsertKeepsAnOwnersMode(t *testing.T) {
	e, db := lpEngine(t, "", routing.Table{claudePaid})
	db.Set(budget.PathModeSet, budget.ChosenByOwner)
	e.putLauncherPoolFirst(context.Background())
	if len(e.lc.ModelRouting[0].Chain) != 2 {
		t.Errorf("inserted over an owner's mode: %v", kinds(e.lc.ModelRouting[0].Chain))
	}
	if db.Value(budget.PathMode) != budget.ModeObserve {
		t.Errorf("mode = %v, an owner's mode is kept", db.Value(budget.PathMode))
	}
}

func TestLauncherPoolInsertIsIdempotent(t *testing.T) {
	e, _ := lpEngine(t, "", routing.Table{claudePaid})
	e.putLauncherPoolFirst(context.Background())
	e.putLauncherPoolFirst(context.Background())
	if n := len(e.lc.ModelRouting[0].Chain); n != 3 {
		t.Errorf("chain has %d sources after two runs, want 3", n)
	}
}

func TestLauncherPoolInsertEnablesNoVertex(t *testing.T) {
	table := routing.Table{{Match: "claude-*", Chain: []routing.Source{{Kind: routing.KindPool, Pool: "team"}}}}
	e, _ := lpEngine(t, "", table)
	e.putLauncherPoolFirst(context.Background())
	for _, s := range e.lc.ModelRouting[0].Chain {
		if s.Kind == routing.KindVertex {
			t.Errorf("a vertex source appeared: %v", kinds(e.lc.ModelRouting[0].Chain))
		}
	}
}

// TestUpdateConvergesAPreviousInstallationOnLauncherPool is the HARD RULE's test:
// an installation of the release behind gets the budget and the table in one
// update, and a second changes nothing.
func TestUpdateConvergesAPreviousInstallationOnLauncherPool(t *testing.T) {
	noAgentSession(t)
	noRunSession(t)
	r := updateRig(t)
	r.managedRuns(t, initProjectName, initProject)
	isolateGateCredentials(t)
	db := gcpfake.NewRTDB(t)
	r.appendConfig(t, "budget: { firebase_project: "+initProject+", rtdb_url: "+db.URL+" }\n"+
		"model_routing:\n  - match: claude-*\n    chain:\n      - kind: anthropic\n        admit: [acme/app]\n")
	db.Set(budget.PathMark, auroraMark())
	db.Set(budget.PathProject, initProjectName)
	db.Set(budget.PathMode, budget.ModeObserve)
	fakeTerminal(t)
	out, errOut, err := executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("fugaro update: %v\n%s\n%s", err, out, errOut)
	}
	if db.Value(budget.PathMode) != budget.ModeEnforce {
		t.Errorf("mode = %v after one update, want enforce\n%s%s", db.Value(budget.PathMode), out, errOut)
	}
	c := parseLocalConfigBytes(t, []byte(readFileString(t, r.cfg)))
	if len(c.ModelRouting) != 1 || c.ModelRouting[0].Chain[0].Kind != routing.KindLauncherPool {
		t.Fatalf("table = %+v, want launcher-pool first", c.ModelRouting)
	}
	out, errOut, err = executeStdin(t, "", "update")
	if err != nil {
		t.Fatalf("second update: %v\n%s\n%s", err, out, errOut)
	}
	if c := parseLocalConfigBytes(t, []byte(readFileString(t, r.cfg))); len(c.ModelRouting[0].Chain) != 2 {
		t.Errorf("second update changed the chain: %v", kinds(c.ModelRouting[0].Chain))
	}
	if strings.Contains(out+errOut, "launcher-pool not put first") {
		t.Errorf("second update skipped an entry:\n%s%s", out, errOut)
	}
}
