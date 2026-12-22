package cli

//fugaro:labels setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

const resumeMember = "user:dev@example.com"

// pendingEngine is a creating first run's engine at the installation stage:
// no config yet, the project created by this run, a spec holding the members.
func pendingEngine(t *testing.T, r *initRig) *initEngine {
	t.Helper()
	e := rigEngine(t, r, &initOptions{door: setupDoor.name, createProject: true, operators: []string{resumeMember}, admins: []string{resumeMember}, operatorsChanged: true, adminsChanged: true})
	e.old = nil
	e.path = filepath.Join(t.TempDir(), "projects", initProjectName+".yaml")
	e.r.res.Created = e.lc.GCPProject
	spec, err := installOptions(e.r.o, e.lc)
	if err != nil {
		t.Fatal(err)
	}
	e.spec = spec
	return e
}

func TestSetupResumeWithNoPause(t *testing.T) {
	e := pendingEngine(t, newInitRig(t))
	e.writeFirstApplyPending()
	if e.r.beforeFirstApply == nil {
		t.Fatal("a creating first run armed no write before its apply")
	}
	if err := e.r.beforeFirstApply(); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(e.path)
	if err != nil {
		t.Fatal(err)
	}
	if lc.SetupPending != "installation" || len(lc.Terraform.Operators) != 1 || len(lc.Terraform.Admins) != 1 {
		t.Errorf("the pre-apply config holds setup_pending=%q operators=%v admins=%v", lc.SetupPending, lc.Terraform.Operators, lc.Terraform.Admins)
	}
}

func TestSetupPlanOnlyWritesNoPending(t *testing.T) {
	for name, tc := range map[string]func(*initEngine){
		"a config already there": func(e *initEngine) { e.old = []byte("name: x\n") },
		"a project not created":  func(e *initEngine) { e.r.res.Created = "" },
	} {
		e := pendingEngine(t, newInitRig(t))
		tc(e)
		e.writeFirstApplyPending()
		if e.r.beforeFirstApply != nil {
			t.Errorf("%s: a write is armed before the apply", name)
		}
	}
}

func TestSetupResumeDecidesByTheMarks(t *testing.T) {
	ctx := t.Context()
	pending := func(t *testing.T, r *initRig, door string) *initEngine {
		e := rigEngine(t, r, &initOptions{door: door})
		e.lc.SetupPending = "installation"
		e.old = []byte("setup_pending: installation\n")
		if err := e.setupCloud(ctx); err != nil {
			t.Fatal(err)
		}
		return e
	}
	t.Run("an unmarked project with the created label resumes", func(t *testing.T) {
		e := pending(t, forgetRig(t), setupDoor.name)
		e.r.resumedCreation = "true"
		if ok, err := e.resumesFirstApply(ctx); err != nil || !ok {
			t.Errorf("resumes = %v, %v", ok, err)
		}
	})
	t.Run("no label is the new-machine path", func(t *testing.T) {
		e := pending(t, forgetRig(t), setupDoor.name)
		if ok, err := e.resumesFirstApply(ctx); err != nil || ok {
			t.Errorf("resumes = %v, %v", ok, err)
		}
	})
	t.Run("update names setup", func(t *testing.T) {
		e := pending(t, forgetRig(t), updateDoor.name)
		e.r.resumedCreation = "true"
		if _, err := e.resumesFirstApply(ctx); err == nil || !strings.Contains(err.Error(), "fugaro setup") {
			t.Errorf("update over a pending config: %v", err)
		}
	})
	t.Run("a managed project drops the stale mark", func(t *testing.T) {
		e := pending(t, newInitRig(t), setupDoor.name)
		e.path = filepath.Join(t.TempDir(), "p.yaml")
		if err := os.WriteFile(e.path, e.old, 0o600); err != nil {
			t.Fatal(err)
		}
		e.r.resumedCreation = "true"
		if ok, err := e.resumesFirstApply(ctx); err != nil || !ok || e.lc.SetupPending != "" {
			t.Fatalf("resumes = %v, %v, pending %q", ok, err, e.lc.SetupPending)
		}
		if b, _ := os.ReadFile(e.path); strings.Contains(string(b), "setup_pending") {
			t.Errorf("the stale mark is still in the file:\n%s", b)
		}
	})
}
