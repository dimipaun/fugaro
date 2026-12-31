package cli

//fugaro:labels update,apply

import (
	"errors"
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

// TestNoCallerLocksWorkdirsOutsideLockRoots: lockRoots is the one caller of
// lockWorkdirs. It says nothing of the lease: a plan and lockDoor(false) reach
// lockRoots without one on purpose (R14).
func TestNoCallerLocksWorkdirsOutsideLockRoots(t *testing.T) {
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
	err = chainApply(t.Context(), cmd, lc, sel, "settings set", rules, nil, nil, false)
	if err == nil || !strings.Contains(ErrorText(err), "builder-7 (pid 4211) holds the update lease") {
		t.Errorf("a chain owing a converge step beside an update ended %v", err)
	}
	// The catalog build runs ahead of the stage loop, so only the door's own
	// lease keeps it from running beside the update: its step stays owed.
	catalog := []apply.Change{{Kind: apply.Resource, Key: apply.ResourceImage}}
	err = chainApply(t.Context(), cmd, lc, sel, "settings set", catalog, nil, nil, false)
	if err == nil || !strings.Contains(ErrorText(err), "builder-7 (pid 4211) holds the update lease") {
		t.Errorf("a chain owing a catalog build beside an update ended %v", err)
	}
	if !slices.Contains(record(t).Names(), apply.CatalogBuild) {
		t.Errorf("the catalog build left the record: %v", record(t).Names())
	}
	policy := []apply.Change{{Kind: apply.Setting, Key: "orchestrator.max_running"}}
	if err := chainApply(t.Context(), cmd, lc, sel, "settings set", policy, nil, nil, false); err != nil {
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

// TestConvergeDoorsAreRefusedAtTheDoorBesideALease: accounts add and rm and
// repos add are refused beside another machine's update before they read the
// catalog or build a spec, and without the "after it ends to apply this change" line a
// lease-free door would print.
func TestConvergeDoorsAreRefusedAtTheDoorBesideALease(t *testing.T) {
	refused := func(t *testing.T, out, errOut string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(ErrorText(err), "builder-7 (pid 4211) holds the update lease") {
			t.Fatalf("the door ran beside an update: %v\n%s%s", err, out, errOut)
		}
		if strings.Contains(out+errOut, "after it ends to apply this change") {
			t.Errorf("the door took no lease and only noted the update:\n%s%s", out, errOut)
		}
	}
	t.Run("accounts add and rm", func(t *testing.T) {
		r := newAddRig(t)
		r.installationState(t)
		r.save(t)
		r.add(t, "team-a")
		otherMachine(t, r.initRig, heldBy)
		ownerAtTheTerminal(t)
		out, errOut, err := executeOwnerStdin(t, addToken()+"\n", "accounts", "add", "--shared", "team-b")
		refused(t, out, errOut, err)
		out, errOut, err = executeStdin(t, "", "accounts", "rm", "team-a")
		refused(t, out, errOut, err)
	})
	t.Run("project repos add", func(t *testing.T) {
		r := enrolRig(t)
		otherMachine(t, r.initRig, heldBy)
		out, errOut, err := r.enrol(t, enrolRepo)
		refused(t, out, errOut, err)
	})
}

// TestRepoDoorTakesTheLeaseExceptForAPlan: --plan-only takes the workdirs and
// no lease, so another machine's update does not refuse it and none is
// written; --forget and a real run are refused beside one.
func TestRepoDoorTakesTheLeaseExceptForAPlan(t *testing.T) {
	r, _ := applyWorld(t)
	fakeTerminal(t)
	other := otherMachine(t, r, heldBy)
	_ = other
	plan := rigEngine(t, r, &initOptions{yes: true, planOnly: true})
	unlock, err := plan.r.repoLock()(t.Context(), plan.lc)
	if err != nil {
		t.Fatalf("a plan was refused beside an update: %v", err)
	}
	unlock()
	if h, _, ok := leaseOf(t, r); !ok || h != heldBy {
		t.Errorf("the plan touched the lease: %+v (there=%v)", h, ok)
	}
	for _, o := range []*initOptions{{yes: true, forget: true}, {yes: true}} {
		e := rigEngine(t, r, o)
		if unlock, err := e.r.repoLock()(t.Context(), e.lc); err == nil {
			unlock()
			t.Errorf("%+v took its locks beside another machine's update", *o)
		}
	}
}

// TestAPlanFromAnAgentWithNoPublishedViewIsRefused: a plan takes no lease and
// still refuses an agent whose published view could not be read.
func TestAPlanFromAnAgentWithNoPublishedViewIsRefused(t *testing.T) {
	r, _ := applyWorld(t)
	e := rigEngine(t, r, &initOptions{yes: true, planOnly: true})
	e.r.agentViewErr = userErr("the published project config could not be read; run fugaro update in your own terminal")
	if unlock, err := e.r.repoLock()(t.Context(), e.lc); err == nil {
		unlock()
		t.Fatal("a plan went on from the agent's own file")
	}
}

// TestImageRefreshLeaseRefusalIsOneShortLine: the refusal is printed as
// written, under 140 characters, with its cause kept.
func TestImageRefreshLeaseRefusalIsOneShortLine(t *testing.T) {
	r, _ := applyWorld(t)
	fakeTerminal(t)
	otherMachine(t, r, heldBy)
	e := rigEngine(t, r, &initOptions{yes: true})
	_, err := e.r.lockRefreshDoor(t.Context(), e.lc, refreshOptions{})
	var as *refusedAsIs
	if !errors.As(err, &as) {
		t.Fatalf("the refusal is %T, want refusedAsIs", err)
	}
	if got := ErrorText(err); len(got) > 140 || !strings.Contains(got, "holds the update lease") {
		t.Errorf("the refusal is %q", got)
	}
}
