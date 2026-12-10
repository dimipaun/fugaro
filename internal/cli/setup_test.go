package cli

//fugaro:labels setup

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// setup_test.go pins the two front doors task W1.2 of
// docs/setup-wizard/implementation-plan.md registers: `fugaro setup` is the
// interactive first-time wizard and `fugaro update` is the re-converge after a
// CLI upgrade, both built by the one shared converge-command constructor
// (init.go's newInitCmdWith), and each taking the flags that belong to it. A
// flag that only makes sense in one door is refused in the other, naming the
// door that owns it — which is the whole of what "the flags that belong to
// them" means, and it is a table here rather than a sentence in the help.
//
// The stage sets, the wizard's questions and update's refusals are later
// tasks' (W1.3 and W5.1); what this file owns is that the two doors exist,
// that neither is the other, and that neither one's flags leak into it.

// doorCommands is the two front doors by the name a user types, and the
// constructor the command tree has to have registered.
var doorCommands = map[string]func() *cobra.Command{
	"setup":  newSetupCmd,
	"update": newUpdateCmd,
}

// TestSetupAndUpdateAreRegistered: both doors are top-level commands of the
// real tree, both are visible (unlike the tombstone), and each is the command
// its own constructor builds.
func TestSetupAndUpdateAreRegistered(t *testing.T) {
	root := NewRootCmd()
	for name, build := range doorCommands {
		c, _, err := root.Find([]string{name})
		if err != nil || c == root || c.Name() != name {
			t.Errorf("fugaro %s is not registered: %v", name, err)
			continue
		}
		if c.Hidden {
			t.Errorf("fugaro %s is hidden: it is one of the two front doors", name)
		}
		if c.RunE == nil {
			t.Errorf("fugaro %s has no run", name)
		}
		want := build()
		if c.Use != want.Use || c.Short != want.Short {
			t.Errorf("fugaro %s is not %T's command: %q/%q, want %q/%q", name, want, c.Use, c.Short, want.Use, want.Short)
		}
		if c.Short == "" || c.Long == "" {
			t.Errorf("fugaro %s has no help of its own", name)
		}
	}
	// The two are different commands, with different names: a copy-paste that
	// left both doors with one Use would make `fugaro update` unreachable.
	if setup, update := newSetupCmd(), newUpdateCmd(); setup.Use == update.Use {
		t.Errorf("both doors are %q", setup.Use)
	}
}

// declaredFlags is every flag a door declares, hidden or not: what it takes
// from a command line. The doors differ only in what they *hide* — setup hides
// --forget, update hides the six creating flags, each refused by name — so the
// declared sets are the converge's flags, and they have to be the same set.
func declaredFlags(door string) map[string]bool {
	out := map[string]bool{}
	doorCommands[door]().Flags().VisitAll(func(f *pflag.Flag) { out[f.Name] = true })
	return out
}

// sharedFlagsFloor names flags the converge cannot be without. It is not the
// check below — that one reads the two doors' own flag sets — but the floor
// under it: two doors that lost the same flag at once would leave the two sets
// equal to each other and empty of it. --repo is not here: both doors declare
// it and both hide it since UO4a (D3461), so the floor that holds a flag
// visible is the wrong hold for it, and hiddenSharedFlags carries it below.
var sharedFlagsFloor = []string{
	"firebase-project", "plan-only", "print-vars", "config-only",
	"json", "gcp-project", "region", "name",
}

// hiddenSharedFlags names flags both doors declare and hide: the ones a reader
// is not offered because the command beside them does the job. --repo is the
// first of them (UO4a, D3461): it still works, and `fugaro update` covers every
// repository of the project, so the help sends nobody to the one checkout.
var hiddenSharedFlags = []string{"repo"}

// TestBothDoorsTakeTheSharedFlags: the flags that belong to the converge are
// on both doors, and the ones the converge offers are *declared* there rather
// than hidden: a user reading `fugaro update --help` has to find
// --firebase-project. --repo is the exception both doors keep the same way,
// hidden on each (hiddenSharedFlags).
//
// The two doors' declared sets are read off the commands and held to each
// other rather than compared against a list written here. A list cannot say
// this: a flag missing from it is a flag nothing checks, which is how --base,
// --expect-digest, --image-source and --replace-image — all four declared by
// both doors — went unchecked, so a door that dropped one passed.
func TestBothDoorsTakeTheSharedFlags(t *testing.T) {
	setup, update := declaredFlags("setup"), declaredFlags("update")
	for _, d := range []struct {
		door, other string
		has, lacks  map[string]bool
	}{{"setup", "update", setup, update}, {"update", "setup", update, setup}} {
		for flag := range d.has {
			if !d.lacks[flag] {
				t.Errorf("fugaro %s declares --%s and fugaro %s does not: they are two doors of one converge, and a flag lost from one of them converges something else", d.door, flag, d.other)
			}
		}
	}
	for _, flag := range sharedFlagsFloor {
		for name, build := range doorCommands {
			f := build().Flags().Lookup(flag)
			if f == nil {
				t.Errorf("fugaro %s has no --%s", name, flag)
				continue
			}
			if f.Hidden {
				t.Errorf("fugaro %s hides --%s, which it takes", name, flag)
			}
		}
	}
	for _, flag := range hiddenSharedFlags {
		for name, build := range doorCommands {
			f := build().Flags().Lookup(flag)
			if f == nil {
				t.Errorf("fugaro %s has no --%s", name, flag)
				continue
			}
			if !f.Hidden {
				t.Errorf("fugaro %s offers --%s in its help, and the command beside it covers every repository of the project", name, flag)
			}
		}
	}
}

// TestAForeignFlagIsHiddenFromItsDoorsHelp: the flag a door refuses is
// *declared* on it — so a run that passes one gets the door's sentence naming
// the door that owns it, and not cobra's bare "unknown flag" — and hidden, so
// neither the help nor the flag list offers a flag the door will not take.
// Both halves matter and they pull in opposite directions: without the
// declaration the refusal cannot name anything, and without the hiding
// `fugaro update --help` advertises --create-project on the command that
// refuses it.
func TestAForeignFlagIsHiddenFromItsDoorsHelp(t *testing.T) {
	for _, tc := range []struct{ door, flag string }{
		{"setup", "forget"},
		{"update", "create-project"},
		{"update", "display-name"},
		{"update", "parent"},
		{"update", "link-billing"},
		{"update", "provision-batch"},
	} {
		t.Run(tc.door+" --"+tc.flag, func(t *testing.T) {
			cmd := doorCommands[tc.door]()
			f := cmd.Flags().Lookup(tc.flag)
			if f == nil {
				t.Fatalf("fugaro %s declares no --%s: the refusal would be cobra's, which names no door", tc.door, tc.flag)
			}
			if !f.Hidden {
				t.Errorf("fugaro %s's --%s is not hidden, and the door refuses it", tc.door, tc.flag)
			}
			// The flag list, not the whole help: a line that *is* the flag is
			// the offer, where a mention of it inside another flag's usage
			// text is not (--non-interactive's says what it does "with
			// --forget and --config-only").
			for _, line := range strings.Split(cmd.Flags().FlagUsages(), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "--"+tc.flag+" ") {
					t.Errorf("fugaro %s's flag list offers --%s, which it refuses:\n%s", tc.door, tc.flag, strings.TrimSpace(line))
				}
			}
			// The Long as well, which the flag list cannot speak for: setup's
			// help went on telling the reader what --forget does — twice —
			// after the flag itself was hidden, so the generated reference
			// printed the refusal and the offer side by side, and nothing here
			// noticed.
			//
			// A paragraph that *begins* with the flag is a paragraph about it,
			// which is the offer in prose. A door may still name a flag it
			// refuses inside a sentence — update's Long lists the creating
			// flags as the ones it refuses by name, which is the sentence that
			// says it will not take them — so only the paragraph's opening
			// counts.
			for _, para := range strings.Split(cmd.Long, "\n\n") {
				if strings.HasPrefix(strings.TrimSpace(para), "--"+tc.flag+" ") {
					t.Errorf("fugaro %s's help has a paragraph documenting --%s, which it refuses:\n%s", tc.door, tc.flag, strings.TrimSpace(para))
				}
			}
		})
	}
}

// The three flags UO4a removed (D3420, D3431) are gone from both doors: not
// declared, so neither the help nor the flag list can offer them, and each one
// answered by name when a reader types it — cobra's bare "unknown flag" would
// send them looking for the flag that replaced it. They are gone rather than
// hidden: --repo is the flag that stays behind for the two releases U12 leaves
// it (D3461) and it is the one hidden.
func TestUpdateHasNoRetireFlags(t *testing.T) {
	for _, name := range []string{retiredNoBuildFlag, retiredAllowJobDeleteFlag, retiredRetireFlag} {
		for door, build := range doorCommands {
			cmd := build()
			if f := cmd.Flags().Lookup(name); f != nil {
				t.Errorf("fugaro %s declares --%s, which the update no longer has: %+v", door, name, f)
			}
			for _, line := range strings.Split(cmd.Flags().FlagUsages(), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "--"+name+" ") {
					t.Errorf("fugaro %s's flag list offers --%s:\n%s", door, name, strings.TrimSpace(line))
				}
			}
			out, errOut, err := executeStdin(t, "", door, "--"+name)
			if err == nil || !strings.Contains(err.Error(), "--"+name+" is gone") {
				t.Errorf("fugaro %s --%s: err %v, want the sentence naming the removed flag\n%s%s", door, name, err, out, errOut)
			}
		}
	}
}

// TestNoDoorsHelpOffersAFlagItRefuses: the flag list is not the whole help. A
// usage string that says what a flag *does* may not name a flag the door
// refuses — `fugaro setup --help` went on saying, on the flag that asked for no
// terminal, what it does "with --forget and --config-only", on the door that
// rejects --forget by name and hides it from the list beside it. Neither
// of the checks above can see that: the flag list is not prose, and the Long's
// rule is about a paragraph that *begins* with the flag.
//
// That flag is gone (T11, docs/no-prompt-policy), and with it the one usage
// string that described what the flag it named does, so the rule is held over
// every flag each door still prints instead. A flag that names another among
// the flags it *excludes* is allowed: that is a statement about the flag itself
// and true of the converge on either door (--provision-batch and --coordinator
// name --forget that way), so the mention has to stand inside the clause saying
// what the flag excludes.
func TestNoDoorsHelpOffersAFlagItRefuses(t *testing.T) {
	for _, tc := range []struct {
		door string
		d    convergeDoor
	}{{"setup", setupDoor}, {"update", updateDoor}} {
		t.Run(tc.door, func(t *testing.T) {
			doorCommands[tc.door]().Flags().VisitAll(func(f *pflag.Flag) {
				if f.Hidden {
					// The other door's flag: its usage is never printed, and the
					// exclusion its own text may carry is not this door's offer.
					return
				}
				for _, ff := range tc.d.foreign {
					name := "--" + ff.name
					for off, rest := 0, f.Usage; ; {
						i := strings.Index(rest, name)
						if i < 0 {
							break
						}
						at, end := off+i, off+i+len(name)
						next := byte(' ')
						if end < len(f.Usage) {
							next = f.Usage[end]
						}
						// A longer flag's name is not this one's mention: the
						// update door's --check must not answer for --check-github-app.
						if strings.ContainsRune(" ,).", rune(next)) && !strings.Contains(f.Usage[:at], "xcludes") {
							t.Errorf("fugaro %s's --%s help names %s, which the door refuses, outside the clause naming what it excludes:\n%s", tc.door, f.Name, name, f.Usage)
						}
						off, rest = end, f.Usage[end:]
					}
				}
			})
		})
	}
}

// TestNoDoorsFlagHelpNamesTheOtherDoor: W2.1's rule — a line names the door
// the reader is at — on the *flag help* of both doors, which nothing else
// reads. A usage string is printed by both doors from the one flag set, so a
// sentence inside it that names a command has to name the door the reader is
// at, or it tells half its readers to switch commands for no reason.
//
// `--yes` is where this went wrong: one sentence interpolated the door for its
// first half ("fugaro setup applies nothing, --yes included") and hardcoded
// "update" for the second ("except the anchor flag"), so setup's own help
// contradicted setup's Long two paragraphs above it, on the same screen. That
// sentence named the wrong door, and both are gone now — the sentence with the
// prompt (T11, docs/no-prompt-policy) and the flag itself with the anchor's move
// into `fugaro project repos add` (U9b) — so the positive half is held
// door-independently now:
// a usage string that names a door at all names the one the reader is at, and
// none is left naming a command it should not.
func TestNoDoorsFlagHelpNamesTheOtherDoor(t *testing.T) {
	other := map[string]string{"setup": "update", "update": "setup"}
	own := 0
	for door, build := range doorCommands {
		cmd := build()
		cmd.Flags().VisitAll(func(f *pflag.Flag) {
			if f.Hidden {
				// A hidden flag is the other door's, and its usage text is
				// never printed: the refusal that names it is the door's own
				// sentence, not this.
				return
			}
			for _, name := range []string{door, other[door]} {
				for _, pattern := range []string{"fugaro " + name, name + " --"} {
					if !strings.Contains(f.Usage, pattern) {
						continue
					}
					if name == other[door] {
						t.Errorf("fugaro %s's --%s help names the other door (%q), and the reader is at %s:\n%s", door, f.Name, pattern, door, f.Usage)
						continue
					}
					own++
				}
			}
		})
	}
	// The rule has something to hold: a usage string that names a door names
	// this one. The update door's --check is the one that does ("the checkout
	// is PATH (update --check [PATH])"), and a tree where no flag named its own
	// door would leave the half above saying nothing (the sentence that used to
	// carry it was --yes's).
	if own == 0 {
		t.Error("no flag's help names the door the reader is at: nothing here holds the rule this test is about")
	}
}

// TestTheDoorIndependentRefusalsNameTheReadersDoor: the refusals in
// initOptions.check live outside any door branch -- it runs for both doors, and
// the flags they speak about are declared on both (setupDoor.foreign is
// --forget alone). What those flags want is --firebase-project, which both
// doors take, so the sentence has to name the door the reader is at: a first
// run told to type `fugaro update --firebase-project` is sent to the other door
// for a command its own would have run. This is the check() half of
// TestNoDoorsFlagHelpNamesTheOtherDoor, on the strings rather than the help.
//
// check() is called directly, not through the command line: it is pure, it runs
// before any input is gathered or any client built, so a regression here fails
// as a wrong sentence rather than as a test that reaches for the cloud.
func TestTheDoorIndependentRefusalsNameTheReadersDoor(t *testing.T) {
	other := map[string]string{"setup": "update", "update": "setup"}
	for _, tc := range []struct {
		name string
		flag string
		o    *initOptions
	}{{
		name: "--budget-mode",
		flag: "--budget-mode",
		o:    &initOptions{budgetMode: "observe"},
	}, {
		name: "--budget-admin",
		flag: "--budget-admin",
		o:    &initOptions{budgetAdmins: []string{"user:someone@example.com"}, budgetAdminsChanged: true},
	}} {
		for door := range other {
			o := *tc.o
			o.door = door
			err := o.check()
			if err == nil {
				t.Errorf("fugaro %s %s: check() accepted it, want a refusal naming the door", door, tc.flag)
				continue
			}
			got := err.Error()
			if !strings.Contains(got, tc.flag) {
				t.Errorf("fugaro %s %s: the refusal does not name the flag:\n%s", door, tc.flag, got)
			}
			if !strings.Contains(got, "fugaro "+door+" ") {
				t.Errorf("fugaro %s %s: the refusal does not name the reader's door:\n%s", door, tc.flag, got)
			}
			if strings.Contains(got, "fugaro "+other[door]+" ") {
				t.Errorf("fugaro %s %s: the refusal names the other door:\n%s", door, tc.flag, got)
			}
		}
	}
}

// TestSetupRefusesAnUpdateOnlyFlag: a flag that only makes sense once an
// installation exists is `fugaro update`'s, and `fugaro setup` — the first
// run — refuses it by name rather than ignoring it. `--forget` is that flag:
// it unwinds log isolation and registry cleanup and takes every address out of
// Terraform's state, which a first run has nothing to do.
func TestSetupRefusesAnUpdateOnlyFlag(t *testing.T) {
	firstRunEnv(t)
	out, errOut, err := executeStdin(t, "", "setup", "--forget")
	if err == nil {
		t.Fatal("fugaro setup --forget exited 0")
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Errorf("exit %d, want %d", got, ExitUserError)
	}
	got := out + errOut + ErrorText(err)
	if !strings.Contains(got, "--forget") || !strings.Contains(got, "fugaro update") {
		t.Errorf("the refusal does not name the flag and the door that owns it: %q", got)
	}
	if strings.Contains(got, "fugaro setup --forget") {
		t.Errorf("the refusal offers the flag on the door that refuses it: %q", got)
	}
}

// TestUpdateRefusesASetupOnlyFlag is the mirror: everything that creates is
// `fugaro setup`'s — the project, its display name and parent, the billing
// link, and the Batch backend's provisioning, which rides a stage `update`
// does not register. `fugaro update` creates nothing, so each is refused by
// name. --managed, the other creating flag, went with the flag (T2c, D2214),
// so it is refused by the removal's own sentence on both doors
// (TestUpdateManagedFlagIsGone) and is not a row here. Each flag is passed
// the way its own type takes it, so the refusal under test is the door's and
// not cobra's "invalid argument".
func TestUpdateRefusesASetupOnlyFlag(t *testing.T) {
	firstRunEnv(t)
	for _, tc := range []struct{ name, arg string }{
		{"create-project", "--create-project"},
		{"display-name", "--display-name=acme"},
		{"parent", "--parent=folders/123"},
		{"link-billing", "--link-billing=0123AB-4567CD-89EF01"},
		{"provision-batch", "--provision-batch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, errOut, err := executeStdin(t, "", "update", tc.arg)
			if err == nil {
				t.Fatalf("fugaro update %s exited 0", tc.arg)
			}
			if got := ExitCode(err); got != ExitUserError {
				t.Errorf("exit %d, want %d", got, ExitUserError)
			}
			got := out + errOut + ErrorText(err)
			if !strings.Contains(got, "--"+tc.name) || !strings.Contains(got, "fugaro setup") {
				t.Errorf("the refusal does not name the flag and the door that owns it: %q", got)
			}
		})
	}
}

// TestUpdateRefusesAnArgument: `update` takes no path, unlike `upgrade
// [PATH...]`, whose argument is a checkout to pin and refresh. The converge
// works from the selected project and the current directory, so an argument is
// a typo (or the wrong command) and must be refused rather than ignored.
func TestUpdateRefusesAnArgument(t *testing.T) {
	firstRunEnv(t)
	dir := t.TempDir()
	_, _, err := executeStdin(t, "", "update", dir)
	if err == nil {
		t.Fatal("fugaro update <path> exited 0")
	}
	if got := ExitCode(err); got != ExitUserError {
		t.Errorf("exit %d, want %d", got, ExitUserError)
	}
	if !strings.Contains(ErrorText(err), "update") {
		t.Errorf("the refusal does not name the command: %v", err)
	}
	// `setup` does take one: with --repo, the checkout to onboard.
	if _, _, err := executeStdin(t, "", "setup", dir); err == nil {
		t.Error("fugaro setup <path> without --repo exited 0")
	} else if !strings.Contains(ErrorText(err), "--repo") {
		t.Errorf("fugaro setup's argument refusal does not name --repo: %v", err)
	}
}

// TestUpdateHasNoAnchorFlag and TestSetupHasNoAnchorFlag are U9b's red step:
// the gcp_project line is `fugaro project repos add`'s alone (D3345, D3351,
// R14), and neither converge door offers a flag that writes it any more.
func TestUpdateHasNoAnchorFlag(t *testing.T) { assertNoAnchorFlag(t, "update") }

func TestSetupHasNoAnchorFlag(t *testing.T) { assertNoAnchorFlag(t, "setup") }

func assertNoAnchorFlag(t *testing.T, door string) {
	t.Helper()
	if f := doorCommands[door]().Flags().Lookup("anchor"); f != nil {
		t.Errorf("fugaro %s still declares --anchor: the gcp_project line is written by fugaro project repos add alone (R14)", door)
	}
}
