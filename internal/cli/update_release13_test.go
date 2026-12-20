package cli

//fugaro:labels update

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// update_release13_test.go holds plan task T1 of docs/credsrv-on-exhausted/:
// policy version 13 retires the pause block's `mode` switch, and `fugaro update`
// is the whole of the upgrade, so the installation that carries the switch
// reaches this release with one run — the file the switch was written in and
// the published node both stop saying it, and a repeat run republishes nothing.
//
// The three facts the tests below rest on are the ones the task states: the
// migration is an at-version step in projectpolicy's own manner (migrate.go,
// beside the dropped budget word's migrateRemovedMode); the local config is read
// as the member that replaced the switch (localcfg's foldRetiredPauseSwitch) so
// the publish compares the node's own block; and the update's own step takes the
// member out of the file, in place and said aloud (update_release13.go, the
// dropped budget word's step one member over).

// offPauseBlock is the pause block a release-12 installation's own config
// carries: the switch that release wrote, in the block spelling every writer of
// this file writes.
const offPauseBlock = "pause:\n  mode: off\n"

// offPauseFlowBlock is the same switch in the one-line spelling a person may
// have written by hand, and holding nothing else — the shape the update's own
// editor has to open before it can write the list into it.
const offPauseFlowBlock = "pause: {mode: off}\n"

// offPauseFlowBlockWithWaits is that one-line block with the durations beside
// the switch: the shape the editor cannot splice a sequence into at all, and so
// the one the reader's own fold of the switch is what keeps right.
const offPauseFlowBlockWithWaits = "pause: {mode: off, wait_in_job: 2m, min_pause: 40m, max_pause: 8h}\n"

// version12Rig is an installation whose published node is the one the release
// before this wrote (version 12, the switch and the durations in its pause
// block) and whose own config still says the switch. It is the state
// `fugaro update` has to carry, and both halves of it are the release behind's
// own: the node is what that release published, the file what it wrote here.
func version12Rig(t *testing.T, block string) *convergeRig {
	t.Helper()
	node := currentNode()
	node["version"] = 12
	node["pause"] = map[string]any{
		"mode": "off", "wait_in_job": "2m", "min_pause": "40m", "max_pause": "8h",
	}
	r := newConvergeRig(t, node)
	r.appendConfig(t, block)
	registerInstallation(t, r.initRig)
	return r
}

// configPathFor finds this machine's own config file, the one both doors read
// and the update rewrites.
func configPathFor(t *testing.T) string {
	t.Helper()
	cfg, err := localcfg.ProjectPath(os.Getenv, initProjectName)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// TestUpdateConvergesFromVersion12: one `fugaro update` over the installation
// the release before this left. The node the walk carries to this version stops
// saying the switch and says the halt instead, this machine's own file stops
// saying it too, and the run says what it rewrote and where the file it
// replaced is. Nothing here is a second command: this is the whole of the
// upgrade's pause half (CLAUDE.md's HARD RULE).
func TestUpdateConvergesFromVersion12(t *testing.T) {
	r := version12Rig(t, offPauseBlock)
	cfg := configPathFor(t)
	before, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	t.Run("the node stops saying the switch", func(t *testing.T) {
		p := convergeNode(t, r)
		if p.Version != projectpolicy.Version {
			t.Fatalf("after one fugaro update, the node is version %d, want %d: the walk did not carry the installation the release before this left", p.Version, projectpolicy.Version)
		}
		if p.Pause == nil || !p.Pause.HaltsOnExhaustion() {
			t.Fatalf("after one fugaro update, the node's pause block = %+v, want the halt the switch meant", p.Pause)
		}
		if p.Pause.Mode != "" {
			t.Errorf("after one fugaro update, the node's pause.mode = %q, want the retired member gone: this release writes no switch", p.Pause.Mode)
		}
		// The durations the switch was accepted with are the node's own and
		// nothing here has an answer of its own to replace them with: the
		// migration takes the member out and moves nothing else.
		for _, tc := range []struct {
			member string
			got    string
			want   string
		}{
			{"wait_in_job", p.Pause.WaitInJob, "2m"},
			{"min_pause", p.Pause.MinPause, "40m"},
			{"max_pause", p.Pause.MaxPause, "8h"},
		} {
			if tc.got != tc.want {
				t.Errorf("after one fugaro update, the node's pause.%s = %q, want %q: the step that takes the switch out must move nothing else", tc.member, tc.got, tc.want)
			}
		}
	})

	t.Run("the file stops saying the switch", func(t *testing.T) {
		got := readFileString(t, cfg)
		// The block the file is left with is the halt and not the switch. The
		// word is looked for in the member's own spelling, because the same
		// file writes the budget's mode one key up.
		if strings.Contains(got, "mode: off") || !strings.Contains(got, "on_exhausted") {
			t.Errorf("this machine's config after the update does not read as the halt:\n%s", got)
		}
		lc, err := localcfg.Load(cfg)
		if err != nil {
			t.Fatalf("the rewritten local config does not load: %v", err)
		}
		if lc.Pause == nil || !lc.Pause.HaltsOnExhaustion() {
			t.Fatalf("the config the update left reads %+v, want the halt the switch meant", lc.Pause)
		}
		if lc.Pause.Mode != "" {
			t.Errorf("the config the update left still carries pause.mode = %q", lc.Pause.Mode)
		}
		// And the run said what it did, naming the file it replaced: the backup
		// holds exactly the file the run found, which is what the person reads
		// the change in.
		const said = "it now writes on_exhausted: [halt]"
		i := strings.Index(out, said)
		if i < 0 {
			t.Fatalf("the update did not say it rewrote this machine's config:\n%s", out)
		}
		const at = "the file this run replaced is at "
		j := strings.Index(out[i:], at)
		if j < 0 {
			t.Fatalf("the sentence about %s does not name the file it replaced:\n%s", cfg, out[i:])
		}
		backup := strings.SplitN(out[i+j+len(at):], ")", 2)[0]
		saved, err := os.ReadFile(backup)
		if err != nil {
			t.Fatalf("the file the run says it replaced is not there (%s): %v", backup, err)
		}
		if string(saved) != string(before) {
			t.Errorf("the backup %s does not hold the file the run found:\ngot  %q\nwant %q", backup, saved, before)
		}
	})
}

// TestUpdateStopsRepublishingMode: the second half of the task's acceptance —
// a repeat `fugaro update` republishes nothing, and the pause block is where
// that is read. The node is the test's own evidence: a publish would carry this
// machine's block onto it, and no repeat may move it. What makes that true is
// the pair the task names — the file states the list after the first run, and a
// file whose shape the update's own step cannot splice still loads as the list
// (localcfg's foldRetiredPauseSwitch), so the block the stage compares with the
// node's is the node's own either way.
func TestUpdateStopsRepublishingMode(t *testing.T) {
	t.Run("a repeat leaves the pause block where the first run put it", func(t *testing.T) {
		r := version12Rig(t, offPauseBlock)
		out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
		first := convergeNode(t, r)
		if first.Pause == nil || !first.Pause.HaltsOnExhaustion() {
			t.Fatalf("after the first fugaro update, the node's pause block = %+v, want the halt the switch meant", first.Pause)
		}
		if strings.Contains(out, "\n  pause:") {
			t.Errorf("the first fugaro update reported this machine's pause block as a difference the publish had to close:\n%s", out)
		}

		currentRelease(t)
		fakeTerminal(t)
		out2, errOut2, err := executeStdin(t, "aurora\n", "update")
		if err != nil {
			t.Fatalf("a repeat fugaro update over the installation the first one converged failed (exit %d):\n%s\n%s",
				ExitCode(err), out2, errOut2)
		}
		second := convergeNode(t, r)
		if !reflect.DeepEqual(first.Pause, second.Pause) {
			t.Errorf("a repeat fugaro update moved the published pause block:\ngot  %+v\nwant %+v", second.Pause, first.Pause)
		}
		if strings.Contains(out2+errOut2, "\n  pause:") {
			t.Errorf("a repeat fugaro update reported this machine's pause block as a difference the publish had to close:\n%s%s", out2, errOut2)
		}
		if strings.Contains(out2+errOut2, "pause.mode") {
			t.Errorf("a repeat fugaro update found the retired switch still to rewrite:\n%s%s", out2, errOut2)
		}

		// The whole node, one repeat later. A version-12 node is migrated in
		// place by the first run, and the publish the drift asked for behind
		// that migration is the run after it: the project's default profiles,
		// which the first run's installation stage wrote into this machine's
		// config after the policy stage had read it. The row that asks for them
		// is the profiles' own and not the switch's — a node at this version
		// whose file never said the switch publishes them on its first run —
		// and it is why the assertion that the node as a whole does not move is
		// read a repeat later, from the installation the two runs have settled.
		before, err := json.Marshal(r.db.Value(projectpolicy.PathShared()))
		if err != nil {
			t.Fatal(err)
		}
		out3, errOut3, err := executeStdin(t, "aurora\n", "update")
		if err != nil {
			t.Fatalf("a third fugaro update over the settled installation failed (exit %d):\n%s\n%s",
				ExitCode(err), out3, errOut3)
		}
		after, err := json.Marshal(r.db.Value(projectpolicy.PathShared()))
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Errorf("a third fugaro update republished the node the second one had already converged:\ngot  %s\nwant %s", after, before)
		}
		if strings.Contains(out3+errOut3, "the local config states what the node does not carry") {
			t.Errorf("a third fugaro update still found a difference to publish:\n%s%s", out3, errOut3)
		}
	})

	t.Run("the block the step could not splice still converges", func(t *testing.T) {
		// One shape is left where the update's own editor cannot reach: a
		// one-line block that holds more than the switch, which yamledit refuses
		// to write a sequence into (ReasonFlowCollection). The step leaves the
		// block alone and says so, and the run still converges, because the
		// stage's comparison is not the file's spelling but the policy it
		// states: the loader reads the switch as the halt it means
		// (localcfg's foldRetiredPauseSwitch), so the block the publish would
		// write and the node's own are one document and no difference is
		// reported. Without the fold the row would fire, and the publish would
		// put the retired member back on the node this release exists to take
		// it off.
		r := version12Rig(t, offPauseFlowBlockWithWaits)
		out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})
		if strings.Contains(out, "\n  pause:") {
			t.Errorf("the update reported this machine's pause block as a difference the publish had to close:\n%s", out)
		}
		p := convergeNode(t, r)
		if p.Pause == nil || !p.Pause.HaltsOnExhaustion() || p.Pause.Mode != "" {
			t.Fatalf("after the update, the node's pause block = %+v, want the halt and no switch", p.Pause)
		}
		for _, tc := range []struct {
			member string
			got    string
			want   string
		}{
			{"wait_in_job", p.Pause.WaitInJob, "2m"},
			{"min_pause", p.Pause.MinPause, "40m"},
			{"max_pause", p.Pause.MaxPause, "8h"},
		} {
			if tc.got != tc.want {
				t.Errorf("after the update, the node's pause.%s = %q, want %q: the merge the fold makes must keep the node's own members", tc.member, tc.got, tc.want)
			}
		}
		// And the file the person is left reads as the halt: the update's own
		// step could not write the list into this shape, and the run's own
		// write of the config is what does.
		got := readFileString(t, configPathFor(t))
		if strings.Contains(got, "mode: off") || !strings.Contains(got, "on_exhausted") {
			t.Errorf("this machine's config after the update does not read as the halt:\n%s", got)
		}
	})
}

// TestThePauseSwitchLeavesTheFileInPlace: the write itself, driven on its own
// so that what it leaves is the step's own and not a converge's: the member
// moves and every other byte of the file stays as it was written — the splice
// the dropped budget word's step is (a re-marshal would drop the file's
// comments and its spelling), it is the update door's alone, and a --plan-only
// run says what it would write and writes nothing.
func TestThePauseSwitchLeavesTheFileInPlace(t *testing.T) {
	t.Run("the splice moves the one member and nothing else", func(t *testing.T) {
		noAgentSession(t)
		r := updateRig(t)
		r.appendConfig(t, "pause:\n  mode: off\n")
		splitConfig(t, r.cfg)
		before, err := os.ReadFile(r.cfg)
		if err != nil {
			t.Fatal(err)
		}
		e := rigEngine(t, r, &initOptions{door: updateDoor.name})
		out := &syncBuf{}
		e.r.w = out
		e.rewriteLocalPauseMode()

		after, err := os.ReadFile(r.cfg)
		if err != nil {
			t.Fatal(err)
		}
		want := strings.Replace(string(before),
			"pause:\n  mode: off\n",
			"pause:\n  on_exhausted:\n    - halt\n", 1)
		if string(after) != want {
			t.Errorf("the rewritten local config is not the one member spliced in place:\ngot  %q\nwant %q", after, want)
		}
		if !strings.Contains(out.String(), "it now writes on_exhausted: [halt]") {
			t.Errorf("the step did not say it rewrote %s:\n%s", r.cfg, out.String())
		}
		cfg, err := localcfg.Load(r.cfg)
		if err != nil {
			t.Fatalf("the rewritten local config does not load: %v", err)
		}
		if cfg.Pause == nil || !cfg.Pause.HaltsOnExhaustion() {
			t.Errorf("the rewritten config reads %+v, want the halt", cfg.Pause)
		}
	})

	t.Run("a one-line block is opened for the list", func(t *testing.T) {
		// The flow spelling a person may have written: the switch is the block's
		// only member, so the editor can open it into the block spelling the
		// list is written under (yamledit's RemoveKey, ExpandEmptyMapping,
		// AddListItem — the order `settings set` writes a first member in).
		noAgentSession(t)
		r := updateRig(t)
		r.appendConfig(t, "pause: {mode: off}\n")
		e := rigEngine(t, r, &initOptions{door: updateDoor.name})
		e.r.w = &syncBuf{}
		e.rewriteLocalPauseMode()

		got := readFileString(t, r.cfg)
		if strings.Contains(got, "mode: off") {
			t.Errorf("the retired switch is still in a one-line block after the step:\n%s", got)
		}
		cfg, err := localcfg.Load(r.cfg)
		if err != nil {
			t.Fatalf("the rewritten local config does not load: %v", err)
		}
		if cfg.Pause == nil || !cfg.Pause.HaltsOnExhaustion() {
			t.Errorf("the rewritten config reads %+v, want the halt", cfg.Pause)
		}
	})

	t.Run("a flow block with other members is left as it stands", func(t *testing.T) {
		// The one shape the editor cannot splice a sequence into (a flow mapping
		// that already holds a member, yamledit's ReasonFlowCollection). The step
		// leaves the whole block alone rather than taking the switch out of a
		// block that would then halt by nothing, and says so; the loader's own
		// read of the switch is what keeps the publish and the node right
		// meanwhile (localcfg's foldRetiredPauseSwitch, whose converge-side test
		// is TestUpdateStopsRepublishingMode).
		noAgentSession(t)
		r := updateRig(t)
		r.appendConfig(t, "pause: {mode: off, wait_in_job: 2m}\n")
		before := readFileString(t, r.cfg)
		e := rigEngine(t, r, &initOptions{door: updateDoor.name})
		out := &syncBuf{}
		e.r.w = out
		e.rewriteLocalPauseMode()

		if after := readFileString(t, r.cfg); after != before {
			t.Errorf("the step rewrote a block it could not write the halt into:\ngot  %q\nwant %q", after, before)
		}
		if !strings.Contains(out.String(), "write on_exhausted: [halt] by hand") {
			t.Errorf("a block the step could not rewrite is not named:\n%s", out.String())
		}
	})

	t.Run("the setup door leaves it alone", func(t *testing.T) {
		r := updateRig(t)
		r.appendConfig(t, "pause:\n  mode: off\n")
		e := rigEngine(t, r, &initOptions{})
		out := &syncBuf{}
		e.r.w = out
		e.rewriteLocalPauseMode()
		if got := readFileString(t, r.cfg); !strings.Contains(got, "mode: off") {
			t.Errorf("fugaro setup rewrote the local config's pause switch:\n%s", got)
		}
		if out.String() != "" {
			t.Errorf("fugaro setup said something about the switch:\n%s", out.String())
		}
	})

	t.Run("a plan-only run writes nothing", func(t *testing.T) {
		r := updateRig(t)
		r.appendConfig(t, offPauseBlock)
		before := readFileString(t, r.cfg)
		e := rigEngine(t, r, &initOptions{door: updateDoor.name, planOnly: true})
		out := &syncBuf{}
		e.r.w = out
		e.rewriteLocalPauseMode()
		if after := readFileString(t, r.cfg); after != before {
			t.Errorf("a --plan-only run rewrote the file:\ngot  %q\nwant %q", after, before)
		}
		if !strings.Contains(out.String(), "--plan-only writes nothing") {
			t.Errorf("a --plan-only run did not say what it would write:\n%s", out.String())
		}
	})
}
