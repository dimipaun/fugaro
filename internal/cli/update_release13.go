package cli

import (
	"fmt"
	"time"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// update_release13.go is the write policy version 13 owes this machine's local
// config (T1 of docs/credsrv-on-exhausted/): the pause block's `mode` switch
// leaves it, and a switch that said `off` leaves the `on_exhausted: [halt]` the
// credentials service reads in its place. It is the dropped budget word's own
// step one member over (update_budget_off.go, AB8b of
// docs/always-a-budget/implementation-plan.md), and it holds the same rules:
// the local config is this machine's own file, written by `fugaro update` on
// every installation and never committed, so the migration is that write and
// the run says what it did; the repository's own fugaro.yaml is untouched.
//
// Neither door may fail the update (CLAUDE.md's HARD RULE): every state that
// leaves the file as it is prints what it is and carries on.

// rewriteLocalPauseMode rewrites the retired switch out of this machine's local
// config, in place, and says so.
//
// It runs before the loop's first stage, beside the dropped budget word's own
// step, for the reason that step does: the config every stage of this run reads
// is the one this run writes. What makes a repeat `fugaro update` republish
// nothing is the pair of this write and the loader's own read of the block
// (localcfg's foldRetiredPauseSwitch): the file says the list after this step,
// and a file this step could not splice into — a flow mapping holding more than
// the switch, which the editor refuses to write a sequence into — still reads
// as the list, so the drift row the policy stage compares is the node's own
// block either way. The run's own copy needs no edit here, unlike the budget
// word's: the loader has already read the block as the member that replaced the
// switch.
//
// It is the update door's alone: `fugaro setup` creates an installation rather
// than moving one, and the switch is one only a release behind this one wrote.
func (e *initEngine) rewriteLocalPauseMode() {
	r, o := e.r, e.r.o
	if o.doorName() != updateDoor.name || e.lc == nil || e.path == "" {
		return
	}
	// The file's bytes as they stand, and not the copy the run read at boot:
	// the steps before this one may have rewritten them, and an edit built on
	// the stale copy would put their edits back.
	cur, err := localcfg.ReadConfigFile(e.path)
	if err != nil {
		r.warn(fmt.Sprintf("pause: %s could not be read (%s): a pause.mode left there is not rewritten by this run", e.path, oneLineCLI(err.Error())))
		return
	}
	word, listed, ok := localcfg.WrittenPauseSwitch(cur)
	if !ok {
		return
	}
	halt := word == projectpolicy.PauseModeOff && !listed
	if o.planOnly {
		if halt {
			r.warn(fmt.Sprintf("pause.mode: %s says off, which is retired; this run would write on_exhausted: [halt] in its place (--plan-only writes nothing)", e.path))
		} else {
			r.warn(fmt.Sprintf("pause.mode: %s says on, which is the default; this run would drop it (--plan-only writes nothing)", e.path))
		}
		return
	}
	out := cur
	if halt {
		// The halt is a sequence, so it needs a block mapping to be written
		// under: a one-line `pause: {mode: off}` — a file a person wrote, since
		// every writer of this file writes block style — is opened first, the
		// way `settings set` opens an empty block (RemoveKey leaves the empty
		// mapping, whose shape the first member written into it would decide,
		// and ExpandEmptyMapping writes the block spelling a member can be
		// written under). A block that states the list already keeps it: the
		// switch beside it was written when the two spellings were one policy,
		// and this step writes the member only where the halt has nowhere else
		// to live.
		next, err := yamledit.RemoveKey(cur, []string{"pause", "mode"})
		if err == nil {
			next, err = yamledit.ExpandEmptyMapping(next, []string{"pause"})
		}
		if err == nil {
			next, err = yamledit.AddListItem(next, []string{"pause", "on_exhausted"}, projectpolicy.PauseStepHalt)
		}
		if err != nil {
			r.warn(fmt.Sprintf("pause.mode: %s says off, which is retired, and this run could not write the halt in its place (%s): write on_exhausted: [halt] by hand", e.path, oneLineCLI(err.Error())))
			return
		}
		out = next
	} else {
		next, err := yamledit.RemoveKey(cur, []string{"pause", "mode"})
		if err != nil || !yamledit.Changed(cur, next) {
			why := "the edit changed nothing"
			if err != nil {
				why = oneLineCLI(err.Error())
			}
			r.warn(fmt.Sprintf("pause.mode: %s says on, which is the default, and this run could not drop the line (%s): delete it by hand", e.path, why))
			return
		}
		out = next
	}
	// A write that fails leaves the whole block as it stands: taking the switch
	// out alone would leave a block that halts by nothing.
	backup, err := backupConfigFile(e.path, time.Now())
	if err != nil {
		r.warn(fmt.Sprintf("pause.mode: %s is retired, and the file could not be backed up (%s): change the block by hand", e.path, oneLineCLI(err.Error())))
		return
	}
	if err := localcfg.WriteConfigFile(e.path, out); err != nil {
		r.warn(fmt.Sprintf("pause.mode: %s is retired, and the file could not be written (%s): change the block by hand", e.path, oneLineCLI(err.Error())))
		return
	}
	e.reloadOld()
	if halt {
		fmt.Fprintf(r.w, "pause.mode: %s said off; it now writes on_exhausted: [halt] (the file this run replaced is at %s). Review it with git diff and commit it.\n", e.path, backup)
		return
	}
	fmt.Fprintf(r.w, "pause.mode: %s said on, which is the default; it is gone (the file this run replaced is at %s). Review it with git diff and commit it.\n", e.path, backup)
}
