package cli

//fugaro:labels update,apply

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// TestEveryLockWorkdirsCallerTakesTheLease: lockRoots is the one caller of
// lockWorkdirs, so a door that locks the workdirs cannot skip the lease (R22).
func TestEveryLockWorkdirsCallerTakesTheLease(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi fs.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range pkgs {
		for _, f := range pkg.Files {
			for _, d := range f.Decls {
				fn, ok := d.(*ast.FuncDecl)
				if !ok || fn.Body == nil || fn.Name.Name == "lockRoots" {
					continue
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					if c, ok := n.(*ast.CallExpr); ok {
						if s, ok := c.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "lockWorkdirs" {
							t.Errorf("%s calls lockWorkdirs outside lockRoots", fset.Position(c.Pos()))
						}
					}
					return true
				})
			}
		}
	}
}

// TestChainApplyTakesTheLeaseByItsSteps: a management command whose change owes
// a step off R14's list is refused beside another machine's update, and one
// that owes only publish steps goes on beside it (R14, R22).
func TestChainApplyTakesTheLeaseByItsSteps(t *testing.T) {
	r, _ := applyWorld(t)
	fakeTerminal(t)
	otherMachine(t, r, heldBy)
	sel, lc, err := settingsAimedSelection(settingsWriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cmd, _ := afterWriteCmd(t, "settings", "set")
	cmd.SetContext(t.Context())

	rules := []apply.Change{{Kind: apply.Resource, Key: apply.ResourceRepo}}
	err = chainApply(t.Context(), cmd, lc, sel, "settings set", rules, false)
	if err == nil || !strings.Contains(ErrorText(err), "builder-7 (pid 4211) holds the update lease") {
		t.Errorf("a chain owing a converge step beside an update ended %v", err)
	}
	// The catalog build runs ahead of the stage loop, so only the door's own
	// lease keeps it from running beside the update: its step stays owed.
	catalog := []apply.Change{{Kind: apply.Resource, Key: apply.ResourceImage}}
	err = chainApply(t.Context(), cmd, lc, sel, "settings set", catalog, false)
	if err == nil || !strings.Contains(ErrorText(err), "builder-7 (pid 4211) holds the update lease") {
		t.Errorf("a chain owing a catalog build beside an update ended %v", err)
	}
	if !slices.Contains(record(t).Names(), apply.CatalogBuild) {
		t.Errorf("the catalog build left the record: %v", record(t).Names())
	}
	policy := []apply.Change{{Kind: apply.Setting, Key: "orchestrator.max_running"}}
	if err := chainApply(t.Context(), cmd, lc, sel, "settings set", policy, false); err != nil {
		t.Errorf("a publish-only chain was refused: %v", err)
	}
	if holder, _, ok := leaseOf(t, r); !ok || holder != heldBy {
		t.Errorf("the lease is %+v (there=%v), want the update's own", holder, ok)
	}
}

// TestImageRefreshTakesTheLease: the command's own refresh is refused while
// another machine's update holds the lease (R22).
func TestImageRefreshTakesTheLease(t *testing.T) {
	r, _ := applyWorld(t)
	fakeTerminal(t)
	otherMachine(t, r, heldBy)
	e := rigEngine(t, r, &initOptions{yes: true})
	if unlock, err := e.r.lockRefreshDoor(t.Context(), e.lc, refreshOptions{}); err == nil {
		unlock()
		t.Fatal("the refresh took its locks beside another machine's update")
	}
}

// TestImageRefreshStageTakesNoSecondLease: a refresh a converge drives (it
// hands its writer) takes no lease of its own and gives none back (F25).
func TestImageRefreshStageTakesNoSecondLease(t *testing.T) {
	r, _ := applyWorld(t)
	fakeTerminal(t)
	e := rigEngine(t, r, &initOptions{yes: true})
	if err := e.r.holdUpdateLease(t.Context(), e.lc); err != nil {
		t.Fatal(err)
	}
	defer e.r.releaseUpdateLease(t.Context())
	unlock, err := e.r.lockRefreshDoor(t.Context(), e.lc, refreshOptions{out: &syncBuf{}})
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if _, _, ok := leaseOf(t, r); !ok {
		t.Error("the stage's unlock gave back the run's lease")
	}
}

// TestApplyTakesTheLeaseForAStepTheRunReadsLate: the door judged the record it
// read first; a step that landed before the run's own read takes the lease too, the
// catalog build above all, which no stage loop would ask the lease for.
func TestApplyTakesTheLeaseForAStepTheRunReadsLate(t *testing.T) {
	r, _ := applyWorld(t)
	fakeTerminal(t)
	otherMachine(t, r, heldBy)
	owed(t, initflow.Policy, apply.Change{Kind: apply.Setting, Key: "orchestrator.max_running"})
	late := record(t)
	late.Add(apply.PendingStep{Step: apply.CatalogBuild, Project: initProjectName, GCPProject: initProject,
		Change: apply.Change{Kind: apply.Resource, Key: apply.ResourceRepo}})
	old := applyRecordRead
	t.Cleanup(func() { applyRecordRead = old })
	applyRecordRead = func(*localcfg.Config) (*apply.Pending, bool, error) { return late, true, nil }
	_, errOut, err := executeStdin(t, "", "apply", "--json")
	if err == nil || !strings.Contains(ErrorText(err), "builder-7 (pid 4211) holds the update lease") {
		t.Fatalf("apply ran a late converge step beside an update: %v\n%s", err, errOut)
	}
}

// TestAnAgentsManagedRefreshTakesTheLease: an agent's refresh is gated by the
// refresh's own read, so it takes the lease at the door like a person's.
func TestAnAgentsManagedRefreshTakesTheLease(t *testing.T) {
	r, _ := applyWorld(t)
	t.Setenv(agentMarkers[0], "1")
	otherMachine(t, r, heldBy)
	e := rigEngine(t, r, &initOptions{yes: true})
	e.r.refresh = &refreshManaged{}
	if unlock, err := e.r.lockRefreshDoor(t.Context(), e.lc, refreshOptions{}); err == nil {
		unlock()
		t.Fatal("an agent's managed refresh took its locks beside another machine's update")
	}
}

// TestImageRefreshNamesItselfAsTheLeaseHolder: `project lease` shows the
// command that holds the lease, not the door's default name.
func TestImageRefreshNamesItselfAsTheLeaseHolder(t *testing.T) {
	r, _ := applyWorld(t)
	fakeTerminal(t)
	e := rigEngine(t, r, &initOptions{yes: true})
	unlock, err := e.r.lockRefreshDoor(t.Context(), e.lc, refreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if h, _, ok := leaseOf(t, r); !ok || h.Command != "fugaro image refresh" {
		t.Errorf("the lease holder is %+v (there=%v)", h, ok)
	}
}
