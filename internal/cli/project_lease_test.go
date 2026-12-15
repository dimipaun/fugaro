package cli

//fugaro:labels update

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/infra"
)

var leaseTestHolder = infra.UpdateLeaseHolder{Host: "builder-7", PID: 4211, Command: "fugaro update"}

func leaseCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out, errOut lockedBuffer
	cmd := NewRootCmd()
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(NormalizeArgs(append([]string{"project", "lease"}, args...)))
	err := cmd.Execute()
	return out.String() + errOut.String(), err
}

func TestLeaseShowsHolderAndPin(t *testing.T) {
	r := updateRig(t)
	r.installationState(t)
	held := otherMachine(t, r, leaseTestHolder)
	if err := held.Pin(t.Context(), map[string]int64{"layer": 12, "project": 34}); err != nil {
		t.Fatal(err)
	}
	out, err := leaseCmd(t)
	if err != nil {
		t.Fatal(err, out)
	}
	for _, want := range []string{"another fugaro update on builder-7 (pid 4211)", "layer=12, project=34"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	j, err := leaseCmd(t, "--json")
	if err != nil || !strings.Contains(j, `"held": true`) || !strings.Contains(j, `"host": "builder-7"`) {
		t.Errorf("json %q %v", j, err)
	}
}

func TestLeaseShowsNone(t *testing.T) {
	r := updateRig(t)
	r.installationState(t)
	out, err := leaseCmd(t)
	if err != nil || !strings.Contains(out, "no update lease is held") {
		t.Errorf("%q %v", out, err)
	}
}

func TestLeaseBreakAsksNothing(t *testing.T) {
	r := updateRig(t)
	r.installationState(t)
	otherMachine(t, r, leaseTestHolder)
	out, err := leaseCmd(t, "break")
	if err != nil {
		t.Fatal(err, out)
	}
	if !strings.Contains(out, "builder-7") || strings.Contains(out, "?") {
		t.Errorf("break output %q", out)
	}
	if _, _, held := leaseOf(t, r); held {
		t.Error("the lease is still held")
	}
}

func TestLeaseBreakRefusedInAgentSession(t *testing.T) {
	r := updateRig(t)
	r.installationState(t)
	otherMachine(t, r, leaseTestHolder)
	t.Setenv("CLAUDECODE", "1")
	out, err := leaseCmd(t, "break")
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("break ran in an agent session: %q %v", out, err)
	}
	if _, _, held := leaseOf(t, r); !held {
		t.Error("the refused break removed the lease")
	}
}

func TestLeaseBreakByGeneration(t *testing.T) {
	r := updateRig(t)
	r.installationState(t)
	otherMachine(t, r, leaseTestHolder)
	s := leaseStore(t, r)
	read, err := s.Inspect(t.Context())
	if err != nil || read == nil {
		t.Fatal(read, err)
	}
	if err := s.Break(t.Context(), read); err != nil {
		t.Fatal(err)
	}
	taken, err := infra.AcquireUpdateLease(t.Context(), s, initProject, infra.UpdateLeaseHolder{Host: "b", PID: 2, Command: "fugaro update"}, updateLeaseWait, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = taken.Release(t.Context()) })
	if err := s.Break(t.Context(), read); err == nil {
		t.Error("a break by a stale generation deleted the newer lease")
	}
	if _, _, held := leaseOf(t, r); !held {
		t.Error("the newer lease is gone")
	}
}

func TestBrokenHolderStops(t *testing.T) {
	r := updateRig(t)
	r.installationState(t)
	held := otherMachine(t, r, leaseTestHolder)
	if out, err := leaseCmd(t, "break"); err != nil {
		t.Fatal(err, out)
	}
	if err := held.Held(t.Context()); err == nil {
		t.Error("the holder of a broken lease still reads it as its own")
	}
}
