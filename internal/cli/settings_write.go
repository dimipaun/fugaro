package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// This file is the one write path of the settings commands: the diff, the
// sentence, the coding-agent-session refusal, the backup and the atomic
// write, in one place (settings plan F4, D847). S6–S9 of that plan and the
// rigor design's R4 and R5 call it rather than carrying a copy, so `settings
// set`, `rigor set` and `accounts add` cannot come to ask differently for the
// same kind of change. The bytes are the caller's: an editor (internal/yamledit)
// produces New from Old, and this helper only decides whether writing them is
// allowed and then does it.
//
// backupFile and writeFileAtomic themselves live beside the other writers
// (internal/cli/init.go) and are called here, not duplicated: they were already
// the package's one copy before this file existed.

// settingsEdit is one pending edit of a local document.
type settingsEdit struct {
	// Path is the file the edit lands in.
	Path string
	// Old is the file as it is and New as it would be, both read and produced
	// by the caller. The helper writes nothing when the two are equal.
	Old, New []byte
	// What is the sentence naming what changes. It is printed before the write —
	// the whole of what the y/N confirmation used to show, minus the prompt
	// itself (D1540) — and it is the sentence the one question a write may still
	// ask is built from (announceSettingsWrite, D1544).
	What string
	// Typed marks the widening directions: a loosened ceiling, a floor
	// removed, a followup key turned on. At the owner's own terminal they ask
	// nothing at all and are read by no gate (D1552, D1555; settingsGateReads
	// is where the marks are skipped for one, and D1540 is why no prompt
	// replaces the typed name here). They are no longer a refusal in a coding
	// agent's session by themselves: a caller that lifts its own writes for
	// agents sets AgentWrite below, and AgentRefusal is what is left of the
	// class for the one direction that stays a person's (D3425 as amended).
	Typed bool
	// AgentWrite marks an edit a coding agent's session may make on its own
	// (D3425 as amended): the fence below admits it wherever it lands — the
	// config home included — unless AgentRefusal says why this write is still
	// the owner's. A caller that leaves it false keeps the fence exactly as it
	// was, which is what every command outside the agent's reach does.
	AgentWrite bool
	// AgentRefusal is why a write an agent's session may otherwise make is
	// still the owner's — it raises a budget, widens allow_data_to or widens
	// the A/B sampling — or "". It is the whole of the sentence the refusal
	// prints: the caller's classification computed it, and the managed gate
	// judges the same sentence under its own rule, so the two doors refuse in
	// one voice.
	AgentRefusal string
	// AgentAimed is whether the edit is aimed at the installation's own config
	// file (settingsConfigIsTheProjects). The lift above is the project's: a
	// session that named another config with --config or $FUGARO_CONFIG named
	// another installation, whose marks are the session's to choose and are
	// read about nobody's project, so the write keeps the fence as it was. It
	// is the caller's fact because only the caller read the selection, and the
	// file this write lands in cannot say it: the layer file is the
	// installation's own whoever the selected config belongs to.
	AgentAimed bool
	// TypedWhy is the sentence saying what this form widens: it is printed
	// before the write, and it is the sentence the coding-agent refusal above
	// carries beside the marker and the command.
	TypedWhy string
	// Ask is the owner's --ask: the confirmations this write would have been
	// given in a project that is not managed, asked here instead of being
	// replaced by the gate's verdict (initflow.Conditions.Ask, and the rule of
	// 2026-11-04 that makes it --yes's symmetric half). It never touches the
	// gate above: the read, the judgement and the admission are made exactly
	// where they were, and the flag answers only the question of what this
	// write is confirmed BY.
	Ask bool
	// Kind is the document Path is: the local project config, the local project
	// layer file, or a repository's fugaro.yaml. It is one fact and not two,
	// because both things it decides must agree: the reader of the
	// compare-and-swap (a checkout's file and the layer file are read through
	// config.ReadRegular, the local config as the person's own dotfile) and
	// whether an agent session may write the file at all — it may write one it
	// could edit anyway, a repository's, unless the edit is Typed.
	Kind settingsDocKind
	// Command is the command a refusal in a coding agent's session prints for
	// the person to run at their own terminal. It is the whole of what the
	// refusal may produce beside the diff.
	Command string
	// Yes is --yes. The confirmations it used to answer are gone (D1540), so
	// nothing in this path reads it as an answer any more: it stands in the
	// conditions the fence and the gate are decided under, and the flag itself
	// is T11's to remove.
	Yes bool
	// Managed is the managed gate's answer for the step this edit is (D1012): a
	// caller that read the gate passes what it answered, and every caller that
	// did not passes the zero value, whose meaning is "not managed" — the
	// refusal below exactly as it was before the gate existed. It can only ever
	// lift that refusal, for a step of a class the gate covers, in a project the
	// marks say is managed, whose document the gate admitted (D1026: a Typed
	// edit is never admitted, whatever a plan looked like). A caller that hands
	// in a value it did not read from a gate is lying about a read, which no
	// field here can prevent — the tests that pin the wiring are what catch it.
	Managed initflow.Managed
	// DryRun, when it is not nil, is the classification the caller made: this
	// edit is never confirmed, never backed up and never written, and what
	// would have happened is printed as the dry run's document instead
	// (D1106). It comes after the coding-agent-session refusal below, so a dry
	// run is refused exactly where the write it describes would be.
	DryRun *settingsDryRun
	// Collect, when it is not nil, is where a caller that goes on to publish
	// takes this write's detail lines (the bare path, the diff, the backup
	// line), so its screen says what changed and where it is saved and the
	// rest goes to the run's log. A widening, and an edit of more than one key
	// or a removal, still print their diff, and then the diff is not collected.
	// A caller that does not reach its hook prints the lines with
	// printSettingsDetails.
	Collect *[]string
}

// settingsEditDiff is the line diff every settings write prints. It is built here
// rather than at each caller so every settings write prints the same shape.
func settingsEditDiff(old, new []byte) string {
	return lineDiff(string(old), string(new))
}

// applySettingsEdit shows, confirms, backs up and writes one edit. It returns
// nil only when the edit was written or when there was nothing to write; every
// refusal leaves the file byte-identical and says why.
func applySettingsEdit(cmd *cobra.Command, lc *localcfg.Config, e settingsEdit) error {
	out := cmd.OutOrStdout()
	changed := yamledit.Changed(e.Old, e.New)
	if !changed && e.DryRun == nil {
		fmt.Fprintf(out, "%s: no change\n", e.Path)
		return nil
	}
	diff := settingsEditDiff(e.Old, e.New)

	// The refusal comes before the sentence and before anything is written
	// (SD9). The bytes are the caller's — it read them to build the
	// diff this prints — so what is refused here is the write and the sentence,
	// never the read. A caller that lifts its own writes for a coding agent's
	// session (AgentWrite, D3425 as amended) is refused only by AgentRefusal,
	// the class the agent's reach does not cover, and only while the write is
	// aimed at the installation's own config (AgentAimed): the lift is the
	// project's, so a session that aimed the write at a config it named itself
	// keeps the fence below. Every other caller keeps the fence as it was: a
	// session outside a repository writes nothing at all, `--yes` included, and
	// a session inside one writes the file it could edit anyway, except when
	// the edit is the widening one.
	//
	// The other thing that lifts the refusal is the managed gate's answer
	// (D1012): a caller that read the gate and was admitted for THIS edit passes
	// it in e.Managed, and the step proceeds as it would for a person. Every
	// other value — the zero value every other caller passes, a verdict that
	// refused, an inventory that fell back — keeps the refusal exactly as it
	// was, and a caller that passes nothing changes nothing. Everything the
	// gate does not stand in for keeps the refusal beside it: --ask puts this
	// step's own question back (GateStandsIn answers false under it), and a
	// marker is asked for one, which is the refusal here.
	conds := settingsEditConditions(cmd, e)
	if marker := conds.Agent; marker != "" {
		switch {
		case e.AgentWrite && e.AgentRefusal != "":
			fmt.Fprintf(out, "%s\n%s", e.Path, diff)
			return userErr("%s", e.AgentRefusal)
		case e.AgentWrite && e.AgentAimed:
			// An edit this command's own classification says a session may
			// make, aimed at this installation's own config: the fence has
			// nothing to add, and the managed gate has already been asked
			// where it was the one to ask. A write the session aimed
			// elsewhere falls through to the refusal below.
		case (!e.insideRepo() || e.Typed) && (e.Typed || !initflow.GateStandsIn(conds, e.Managed)):
			fmt.Fprintf(out, "%s\n%s", e.Path, diff)
			return userErr("refusing to write %s in a coding agent's session (%s is set): %s; run this yourself at your own terminal: %s; nothing was written",
				e.Path, marker, e.What, e.Command)
		}
	}

	// The dry run stops here: the classification is the caller's, and what is
	// left of this function is the sentence, the backup and the write,
	// none of which a dry run does (D1106). It is after the refusal above on
	// purpose — a dry run answers for the write, so it is refused wherever the
	// write would be, and the fence stays the first thing either path meets.
	if e.DryRun != nil {
		doc := e.DryRun.document(e, changed)
		// A run of several writes answers with one document, and this is where
		// its own document is handed over rather than printed: the caller that
		// knows the run prints it once, after every write of it has been
		// classified.
		if e.DryRun.collect != nil {
			*e.DryRun.collect = append(*e.DryRun.collect, doc)
			return nil
		}
		return writeSettingsWriteDoc(out, doc, e.DryRun.jsonOut)
	}

	// Anything the person reads before the write — a widening, a question, a
	// refusal's reason — keeps its diff on screen: a collector is only for the
	// plain one-key change whose sentence and saved line say it all.
	diffShown := e.Collect == nil || e.Typed || e.AgentRefusal != "" || e.Ask || settingsEditIsBroad(e.Old, e.New)
	// A failure after the diff was collected prints what was collected first,
	// so a refusal shows its path and diff as it did before there was a collector.
	fail := func(err error) error {
		if e.Collect != nil {
			if !diffShown {
				printSettingsDetails(out, *e.Collect)
			}
			// Printed here, so the caller that returns this error has nothing
			// left to print.
			*e.Collect = nil
		}
		return err
	}
	if diffShown {
		fmt.Fprintf(out, "%s\n%s", e.Path, diff)
	} else {
		*e.Collect = append(*e.Collect, e.Path+"\n"+diff)
	}
	// No write asks anything (D1540), so what a person reads is one of three
	// things. A managed project's own terminal reads the gate's sentence (the
	// ruling of 2026-11-01): the gate read this edit's document, admitted it, and
	// its verdict IS what the write proceeds on — the diff above is the whole of
	// what the owner reads. A widening reads what it widens (D1552, D1555):
	// the gate's sentence is not read for one whatever the verdict was (D1026,
	// through the e.Typed below). Every other edit reads the sentence naming
	// it, and the one question a write may still ask is the one --ask puts back
	// (D1544). A project that is not managed, a mark that did not answer and an
	// edit the gate refused all arrive here as the zero value every fence reads
	// exactly as it did before the gate existed.
	//
	// Which sentence that is read as is the session's own, and nothing else in
	// this path is: a coding agent's session reads AgentProceeded, which names
	// the marker this step proceeds under, and the owner's own terminal reads
	// no sentence at all — the diff above and the step's own line are the whole
	// of what a step nobody is asked about prints (the owner's run of
	// 2026-11-27/28). gateSentence is the one place that choice is made
	// (update_managed.go), so this surface cannot be the one that prints the
	// owner's line to a session.
	if !e.Yes && !e.Typed && initflow.GateStandsIn(conds, e.Managed) {
		if !diffShown {
			fmt.Fprintln(out, e.What)
		}
		gateNote(out, gateSentence(conds.Agent))
	} else if e.Typed {
		// A widening is the owner's own step, and the owner's own terminal
		// asks nothing for it (D1552, D1555): a coding agent's session was
		// refused above, whatever --yes said, and what is left here is the
		// sentence saying what this write widens and the sentence saying what
		// it writes — the whole of what the typed name's confirmation used to
		// show, minus the prompt itself. The typed name this branch used to ask for
		// was the last prompt of a raise form, and it is gone with D1540: no
		// command waits on stdin, and a question a session can answer is not a
		// fence.
		fmt.Fprintf(out, "%s\n%s\n", e.TypedWhy, e.What)
	} else if err := announceSettingsWrite(cmd, e.Managed.Managed, e.What); err != nil {
		return fail(err)
	}

	// The file may have moved since the caller read it — another writer, or
	// this same person in another terminal — and writing the bytes built from
	// the older read would silently discard that edit. The comparison is the
	// whole of the compare-and-swap: a file that changed is a refusal with
	// nothing written, so the person repeats the edit against what is there.
	// The re-read is the reader the caller's own read used — config.ReadRegular
	// for a checkout's file and for the project layer file, os.ReadFile for the
	// local config — so a swap for a symlink is refused here too rather than
	// written through.
	current, err := readSettingsCurrent(e)
	if err != nil {
		return fail(userErr("re-reading %s before writing it: %v", e.Path, err))
	}
	if !bytes.Equal(current, e.Old) {
		return fail(userErr("%s changed since it was read: nothing was written; read it again and repeat the edit", e.Path))
	}

	var backup string
	if e.Kind == settingsDocLocal {
		backup, err = backupConfigFile(e.Path, time.Now())
	} else {
		backup, err = backupFile(e.Path, e.Old, time.Now())
	}
	if err != nil {
		return fail(userErr("backing up %s before writing it: %v", e.Path, err))
	}
	if e.Kind == settingsDocLayer {
		if err := recordEqualLayer(cmd.Context(), lc, e.Old); err != nil {
			return fail(err)
		}
	}
	write := writeFileAtomic
	if e.Kind == settingsDocLocal {
		write = localcfg.WriteConfigFile
	}
	if err := write(e.Path, e.New); err != nil {
		return fail(userErr("writing %s: %v", e.Path, err))
	}
	wrote := fmt.Sprintf("wrote %s (backup at %s)\n", e.Path, backup)
	if e.Collect == nil {
		fmt.Fprint(out, wrote)
		return nil
	}
	*e.Collect = append(*e.Collect, wrote)
	fmt.Fprintf(out, "  %s saved      %s\n", questionStyle(cmd, out).Mark(report.KindDone), tildePath(e.Path))
	return nil
}

// printSettingsDetails prints collected detail lines as the write would have, for
// a caller whose path does not reach the after-write hook.
func printSettingsDetails(w io.Writer, lines []string) {
	for _, l := range lines {
		fmt.Fprint(w, l)
	}
}

// tildePath shows the home directory as ~, so a saved line stays short.
func tildePath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if rel, err := filepath.Rel(home, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.Join("~", rel)
	}
	return p
}

// settingsEditIsBroad is whether an edit changes more than one key or removes
// one: the diff then says more than the one-line account does. A document that
// does not parse counts as broad, so nothing is hidden on a guess.
func settingsEditIsBroad(old, new []byte) bool {
	a, okA := settingsLeaves(old)
	b, okB := settingsLeaves(new)
	if !okA || !okB {
		return true
	}
	changed := 0
	for k, v := range a {
		w, ok := b[k]
		if !ok {
			return true
		}
		if !reflect.DeepEqual(v, w) {
			changed++
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			changed++
		}
	}
	return changed > 1
}

// settingsLeaves flattens a document to its scalar and list values, keyed by
// settingsLeafKey of their path: a key with a dot in it stays one segment, so
// a hand-written "a.b" key cannot pass for the a: { b } a write set.
func settingsLeaves(doc []byte) (map[string]any, bool) {
	var tree map[string]any
	if yaml.Unmarshal(doc, &tree) != nil {
		return nil, false
	}
	out := map[string]any{}
	var walk func(path []string, v any)
	walk = func(path []string, v any) {
		if m, ok := v.(map[string]any); ok && len(m) > 0 {
			for k, c := range m {
				walk(append(slices.Clip(path), k), c)
			}
			return
		}
		out[settingsLeafKey(path)] = v
	}
	walk(nil, tree)
	return out, true
}

// settingsLeafKey is one map key for a path of segments, quoted so no two
// paths share one.
func settingsLeafKey(path []string) string {
	q := make([]string, len(path))
	for i, seg := range path {
		q[i] = strconv.Quote(seg)
	}
	return strings.Join(q, ".")
}

// insideRepo reports whether the edit lands in a repository's own fugaro.yaml
// (`--layer repo`), the document an agent session may write without its caller
// having said so (AgentWrite is the other door, and the narrower one).
func (e settingsEdit) insideRepo() bool { return e.Kind == settingsDocRepo }

// readSettingsCurrent re-reads the file one edit is about to overwrite, for
// the comparison that refuses an edit built on bytes that have moved. It reads
// the document the way the caller's own read read it: a checkout's fugaro.yaml
// and the project layer file through config.ReadRegular, which refuses a
// symlink, a FIFO or an oversized file, so the swap it guards against cannot be
// made with one; the local project config through os.ReadFile, as every other
// reader of that file in this package reads the person's own dotfile.
func readSettingsCurrent(e settingsEdit) ([]byte, error) {
	if e.Kind == settingsDocLocal {
		return localcfg.ReadConfigFile(e.Path)
	}
	return config.ReadRegular(e.Path, config.ReposMaxBytes)
}

// settingsEditConditions is who is there for one edit, in initflow's own terms:
// the command's own stdin, the edit's own --yes and the marker of the session
// it runs in. It is read once per edit, so the fence above and the gate below
// are decided under one struct rather than two readings that could disagree.
func settingsEditConditions(cmd *cobra.Command, e settingsEdit) initflow.Conditions {
	return initflow.Conditions{Terminal: stdinIsTerminal(cmd.InOrStdin()), Agent: agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())), Ask: e.Ask}
}

// announceSettingsWrite says what one settings write does and asks whether to
// make it — a question only --ask in a project the marks answered managed ever
// raises (D1540, D1544). Without the flag it prints the sentence, writes
// nothing of its own and returns nil: the run proceeds, which is the policy's
// answer to a step that used to ask, and the fence, the compare-and-swap and
// the backup are what bound it. With the flag the sentence is followed by the
// one question the flag is for, asked by the one sanctioned reader
// (askConfirm), which refuses where nobody can answer it instead of letting a
// silent proceed stand in.
//
// It is the one place a settings write says its sentence and asks, so the
// callers that write outside applySettingsEdit — `accounts add` and `secrets rm`
// on the paths where that helper returns before it announces anything — ask in
// the same words as the helper does. A "no" is an answer and not an error: every
// caller here answers it the same way, because every one of them leaves the same
// thing behind, a document byte-identical to the one it read.
//
// managed is the gate's own answer for this write (initflow.Managed.Managed,
// the same value askDecide decides the flag's line and refusal under), and it
// is what makes the question the flag's question. In a project the marks did
// not answer "managed" for there is nothing for --ask to restore — that is the
// line initflow.AskUnmanaged prints — so the flag asks nothing here, and a
// question would be the one path where it changed a step in a project it says
// it leaves alone: a y/N at the owner's terminal, and, where nobody can answer,
// a refusal naming a managed project that is not this one. A command that
// registers no --ask passes false, which is the same answer askConfirm gives
// the flag it does not have.
func announceSettingsWrite(cmd *cobra.Command, managed bool, what string) error {
	fmt.Fprintln(cmd.OutOrStdout(), what)
	if !managed {
		return nil
	}
	ok, err := askConfirm(cmd, "make this change?")
	if err != nil {
		return err
	}
	if !ok {
		return userErr("not confirmed; nothing was written")
	}
	return nil
}

// settingsLocalFile is the selected local project config and the file it lives
// in: what every family that edits the person's own dotfile writes — `models
// add` and `models rm`, `workspace add`, `project job-shape` and `project
// routing`. A project selected from a layer and with no file of its own has
// nothing to edit, which is a refusal and not an empty edit. what names the
// commands in that refusal, so each family's sentence names its own commands
// rather than another family's.
func settingsLocalFile(what string) (localcfg.Selection, *localcfg.Config, error) {
	return settingsAimedLocalFile(settingsWriteOptions{}, what)
}

// settingsAimedLocalFile is settingsLocalFile for the commands that can aim the
// selection with --config and --project (settingsAimedSelection), so the same
// refusal and the same file are reached either way rather than a second copy of
// the rule living in the family that gained the flags.
func settingsAimedLocalFile(o settingsWriteOptions, what string) (localcfg.Selection, *localcfg.Config, error) {
	sel, lc, err := settingsAimedSelection(o)
	if err != nil {
		return sel, nil, err
	}
	if sel.Path == "" {
		return sel, nil, userErr("no local project config file is selected: %s edit the selected project's own config file, and this project has none; run fugaro setup, or pass --config", what)
	}
	return sel, lc, nil
}

// settingsSetList makes the sequence at path hold the values want names: the
// items the file carries and want does not are removed, the ones want names and
// the file does not carry are appended, and an item both name keeps the place
// the file gave it. have is the sequence as the caller read it — the config it
// already parsed — so this composes the editor's own item operations rather
// than re-reading the document to find them.
//
// The one shape yamledit refuses is a member of a flow sequence, which is a
// shape an operator's own hand writes (docs/git-providers.md teaches one), so
// the fallback is the same one `secrets allow` makes: the key is written again
// in the block style this program writes a list in, and the diff shows it.
func settingsSetList(src []byte, path []string, have, want []string) ([]byte, error) {
	next := src
	for _, item := range have {
		if slices.Contains(want, item) {
			continue
		}
		out, err := yamledit.RemoveListItemWithOptions(next, path, item, yamledit.RemoveOptions{DropEmptyParents: true})
		if err != nil {
			return settingsSetListFallback(src, path, want, err)
		}
		next = out
	}
	for _, item := range want {
		if slices.Contains(have, item) {
			continue
		}
		out, err := yamledit.AddListItem(next, path, item)
		if err != nil {
			return settingsSetListFallback(src, path, want, err)
		}
		next = out
	}
	return next, nil
}

// settingsSetListFallback is what a list edit does when the editor refused it:
// a flow sequence is the one refusal this rewrites, and anything else is the
// caller's to report.
func settingsSetListFallback(src []byte, path []string, want []string, err error) ([]byte, error) {
	if yamledit.ReasonOf(err) != yamledit.ReasonFlowCollection {
		return nil, err
	}
	next, err := yamledit.RemoveKeyWithOptions(src, path, yamledit.RemoveOptions{DropEmptyParents: true})
	if err != nil {
		return nil, err
	}
	for _, item := range want {
		if next, err = yamledit.AddListItem(next, path, item); err != nil {
			return nil, err
		}
	}
	return next, nil
}

// settingsRewriteList writes one allow-list entry again in the block style this
// program writes a list in — values under allow_data_to, and the Bitbucket
// token's proxy written back exactly as the entry stated it, absence included:
// the switch is tri-state (S6's fix), and a `proxy: false` an operator wrote as
// the hold is not the reformat's to drop — and is the second
// half of every edit of the two lists that share it: `project_secrets`/
// `workflow_secrets` and `claude_accounts`.
//
// The flow collection, the entry's own or its list's, is cleared and written
// again under its key, so the comments and the entry's place in the file stay. A
// member cannot be spliced into one, which is the one shape the editor's item
// operations refuse (yamledit.ReasonFlowCollection) and the shape
// docs/git-providers.md teaches the operator to write the Bitbucket allow-list
// in. The values come from the parsed entry rather than from the command line,
// so a repository the entry already named is not lost with the shape it was
// spelled in, and the caller's own diff shows the reformatting beside the edit.
//
// The flow collection this cannot clear is the entry itself being a member of a
// flow mapping — project_secrets: { bitbucket-token: { ... } }, the whole-file
// line that page teaches — and no edit of this program reaches one. Every step
// below, the clearing included, means the same thing by its error
// (workspaceEditResult).
func settingsRewriteList(old []byte, block, name string, values []string, proxy *bool) ([]byte, error) {
	path := block + "." + name
	next := old
	var err error
	for _, at := range [][]string{{block, name}, {block, name, "allow_data_to"}} {
		cleared, clearErr := yamledit.ClearFlow(next, at)
		if yamledit.ReasonOf(clearErr) == yamledit.ReasonFlowCollection {
			// A list written across lines: the entry can still go whole.
			cleared, clearErr = yamledit.RemoveKeyWithOptions(next, []string{block, name}, yamledit.RemoveOptions{DropEmptyParents: true})
		}
		if next, err = workspaceEditResult(path, cleared, clearErr); err != nil {
			return nil, err
		}
	}
	for _, v := range values {
		added, addErr := yamledit.AddListItem(next, []string{block, name, "allow_data_to"}, v)
		if next, err = workspaceEditResult(path, added, addErr); err != nil {
			return nil, err
		}
	}
	if proxy != nil {
		scaled, setErr := yamledit.SetScalar(next, []string{block, name, "proxy"}, strconv.FormatBool(*proxy))
		if next, err = workspaceEditResult(path, scaled, setErr); err != nil {
			return nil, err
		}
	}
	return next, nil
}

// settingsCommandKeys are the keys of a commands: block whose value is a
// command — a list at version 2, a string at version 1 — mirroring
// config.commandKeys. The block's other two keys (rerun_failed, reports) keep
// the shapes R2 leaves them, so they are not commands: the read prints them as
// the text they are.
var settingsCommandKeys = map[string]bool{
	"build": true, "test": true, "lint": true, "fix": true, "render": true, "probe": true,
	"preflight": true,
}

// settingsCommandLeaf is the command a path names, and whether it names one: the
// keys R5 gives the list form — a workflow's commands and a template's, in the
// two spellings a path has (workflows.<name>.commands.<key> in a
// repository's file, templates.<name>.commands.<key> in the project layer, which
// a registry row spells layer.templates.<key>). The key is the answer and not a
// membership of settingsGenericKeys: that allowlist also holds rerun_failed and
// reports, which are keys of this block and not commands of it.
func settingsCommandLeaf(path []string) (string, bool) {
	if len(path) != 4 || path[2] != "commands" || !settingsCommandKeys[path[3]] {
		return "", false
	}
	switch path[0] {
	case "workflows", "templates":
		return path[3], true
	}
	return "", false
}

// settingsCommandWrite writes one value at path: the list a version-2 command
// takes (R5), and the scalar every other write takes — a version-1 file's
// command among them, which is the string it always was (R3). The version is
// the document's own, read from the bytes the write was handed rather than from
// a parsed config: the file's version rule is judged on its own tree before any
// merge (F9), and what a file can be read back as is what this write has to
// leave it as.
func settingsCommandWrite(doc []byte, path []string, value string) ([]byte, error) {
	if _, ok := settingsCommandLeaf(path); !ok {
		return yamledit.SetScalar(doc, path, value)
	}
	if v, ok := config.VersionOf(doc); !ok || v < 2 {
		return yamledit.SetScalar(doc, path, value)
	}
	return yamledit.SetSequence(doc, path, settingsCommandItems(value))
}

// settingsCommandItems is the list a version-2 command is set to (R5): a JSON
// array of strings is that list, in order with repeats kept, and any other text
// is a one-item list — a single command, and bracket text that is not a JSON
// array at all, such as `[ -f x ] && make`, which is a shell test and the
// command a person meant rather than a list of one word.
func settingsCommandItems(value string) []string {
	var items []string
	if err := json.Unmarshal([]byte(value), &items); err == nil && items != nil {
		return items
	}
	return []string{value}
}

// settingsShardedTest reports whether the document holds a sharded test or build at
// path: a sequence whose items are mappings, the shape R1 gives a sharded
// commands.test or build and the one `settings set` writes no value over (R9, D3972).
// The test is a structural one because the write holds the file's raw bytes and
// not a decoded workflow, and because the shape is the whole question — a list
// of lines is the list this path does write, and a scalar is the version-1
// string it always wrote.
func settingsShardedTest(data []byte, path []string) bool {
	items, ok := settingsNodeIn(data, path).([]any)
	if !ok {
		return false
	}
	for _, item := range items {
		if _, ok := item.(map[string]any); ok {
			return true
		}
	}
	return false
}
