package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/yamledit"
	"gopkg.in/yaml.v3"
)

// update_layer_routing.go is X5 of docs/model-credentials-routing: the retired
// routing keys (`agent.auth`, a craft's `access`, a grade's `access`,
// `agent.oauth_token`), which release 1 reads and names and release 2 stops
// reading, taken out of the two documents `fugaro update` owns end to end and
// offered out of every repository's own file.
//
// # The two layer documents
//
// The project layer is not a person's file: it is a published object every
// repository of the project resolves over, and the object and this machine's
// copy of it are the two documents this step rewrites in place. Both and not
// one, because the layer stage compares them on every run: a file still writing
// the key beside an object without it is the difference the stage publishes, so
// stripping the object alone would put the key back on the next update.
//
// # The repositories' files are a diff, not a write
//
// A repository's `fugaro.yaml` is a file a person commits, and `update` writes
// no working tree (docs/update-from-anywhere, spec §Guiding principles; U6a,
// U9b). So what the owner gets for one is the file and the removal the key's
// own sentence names, printed as the diff they apply and commit or do not — the
// notice the pin and `budget.mode: off` already get (repo_notices.go), with the
// lines this removal is made of.
//
// `agent.auth` is the one retired key this offer does not carry: the lift
// step's own removal takes it out of the checkout a machine holds and says
// what its value became (#5124, update_retired_auth_file.go), so offering it
// here would name it a second time on every run.
//
// # Why it cannot fail an update
//
// Every state this step cannot write is a warning naming it: a bucket it cannot
// read, a rewrite that would not validate, a write that did not land. The HARD
// RULE is that `fugaro update` is the whole upgrade and works perfectly, and a
// retired key left where it is is a key this release still reads and names
// (D3063).
//
// It asks nothing, it is the update door's alone — `fugaro setup` creates an
// installation rather than moving one, and a run that only planned wrote
// nothing — and a coding agent's session never rewrites the published object.
// It does strip this machine's own file: that publishes nothing, and the key
// means nothing to this release. The offer is not gated by the session (it
// writes nothing), but a session's enrolled read is refused (D3352), so there
// it has no file to show.

// The step's lines, each a constant because a person reads them and their
// length is pinned (TestMessagesAreLaconic, CLAUDE.md's bound on what a command
// tells someone). Each names the real cause of the state it reports rather than
// a generic one, and none of them reads as a step that skipped (docs/ground-
// rules "a skip or refusal says its real cause").
const (
	// layerRoutingStep is the name this step's per-repository lines are
	// reported under.
	layerRoutingStep = "Retired routing keys"
	// layerRoutingEdit is the edit offered for one repository's file: the
	// sentence over the diff of the removal below it.
	layerRoutingEdit = "delete the retired routing keys below: the project's routing table and pools decide them now"
	// The layer's own two states.
	layerRoutingUnreadableWarn = "the project layer still writes %s: %s could not be read (%s)"
	layerRoutingUnwrittenWarn  = "the project layer still writes %s: the rewrite does not validate (%s)"
	layerRoutingWriteWarn      = "the project layer still writes %s: %s (%s)"
	// And this machine's copy of it. The two lines below name the objects they
	// rewrote and never the word one of the converge's own stages is named by
	// (planRowOf matches a step by any field of its line, init_report_test.go).
	layerRoutingFileWarn   = "%s still writes %s: %s"
	layerRoutingObjectLine = "rewrote %s without %s: no release reads it any more"
	layerRoutingFileLine   = "rewrote %s without %s; backup: %s"
	// And the copies of the object this step wrote: a repository's copy keeps
	// the retired key without one, and doctor reports every one of them. The
	// per-repository lines above it name which.
	layerRoutingCopyWarn = "the project layer was rewritten, but %d repository copy(ies) did not land: doctor reports them until a build writes one"
	// And the session that may neither publish the object nor be asked about it.
	// It names the keys the layer still writes, so it is said only where the
	// read found some (rewriteTheLayer), and the command is interpolated, as it
	// is in the two steps beside this one (update_workflowsecrets.go,
	// update_retire_copies.go): a message's literal naming `fugaro update` as
	// the reader's next move is what AP9's lint refuses, and the %s is what
	// these three share.
	layerRoutingAgentWarn = "the project layer still writes %s: a coding agent's session makes no cloud writes. Run `%s update` in your own terminal"
	// And the rewrite that would touch more than `defaults:`.
	layerRoutingExecutableWarn = "the project layer still writes %s: the rewrite changes more than defaults. Run `%s config publish --executable-changes`"
)

// retiredKeysRemoved is data without every retired key doc still writes, and the
// notes of the ones taken out, in the path order RetiredKeyNotes answers. A
// path in skip is left standing (its note is not answered): the one caller that
// skips is the repository-file offer, which skips `agent.auth` because the lift
// step takes that key out of the checkout itself (#5124,
// update_retired_auth_file.go), so offering it here would name it a second time
// and every run.
//
// It removes one path at a time, so a document writing several loses each of
// them and the block a removal empties goes with it: a layer left as
// `defaults:\n  agent:\n` is a document config.ParseProjectRepos refuses, and
// the emptied parents are exactly what DropEmptyParents takes out. The error is
// the edit's own (an anchored ancestor, a mapping carrying `<<`): a caller that
// cannot make the edit reports it and leaves the document as it is, because a
// half-stripped document is worse than a retired key (D3063).
func retiredKeysRemoved(data []byte, doc config.Scope, skip ...string) ([]byte, []config.RetiredKeyNote, error) {
	all := config.RetiredKeyNotes(data, doc)
	notes := make([]config.RetiredKeyNote, 0, len(all))
	for _, n := range all {
		if slices.Contains(skip, n.Path) {
			continue
		}
		notes = append(notes, n)
	}
	if len(notes) == 0 {
		return data, nil, nil
	}
	out := data
	for _, n := range notes {
		next, err := yamledit.RemoveKeyWithOptions(out, strings.Split(n.Path, "."), yamledit.RemoveOptions{DropEmptyParents: true})
		if err != nil {
			return data, notes, err
		}
		out = next
	}
	return out, notes, nil
}

// layerRemover is a variable so a test can make the rewrite touch more than
// the retired keys, which retiredKeysRemoved never does for a project layer.
var layerRemover = retiredKeysRemoved

// writeStrippedLayer is a seam for the test whose write of the file fails.
var writeStrippedLayer = writeFileAtomic

// sameOutsideDefaults is whether before and after are the same document outside
// `defaults:`. Generic trees, because the original no longer parses as a layer;
// a document that does not decode is an error, not an answer.
func sameOutsideDefaults(before, after []byte) (bool, error) {
	rest := func(data []byte) (map[string]any, error) {
		var m map[string]any
		if err := yaml.Unmarshal(data, &m); err != nil {
			return nil, err
		}
		delete(m, "defaults")
		return m, nil
	}
	a, err := rest(before)
	if err != nil {
		return false, err
	}
	b, err := rest(after)
	if err != nil {
		return false, err
	}
	return reflect.DeepEqual(a, b), nil
}

// retiredKeyNames is the paths of notes as one person reads them, in the order
// they were met.
func retiredKeyNames(notes []config.RetiredKeyNote) string {
	paths := make([]string, 0, len(notes))
	for _, n := range notes {
		paths = append(paths, n.Path)
	}
	return strings.Join(paths, ", ")
}

// projectRetiredKeyNames is every key a project layer may still write that this
// release stops reading, as a person reads them: what a warning names when the
// document itself could not be read, and so cannot be asked.
func projectRetiredKeyNames() string {
	var paths []string
	for _, k := range config.RetiredKeys {
		if k.In == config.InProject {
			paths = append(paths, "defaults."+k.Key)
		}
	}
	return strings.Join(paths, ", ")
}

// rewritesTheLayer is whether this run is one that takes the retired keys out:
// the update door's, and not one that only plans.
func (e *initEngine) rewritesTheLayer() bool {
	return e.r != nil && e.lc != nil && e.r.o.doorName() == updateDoor.name && !e.r.o.planOnly
}

// stripTheLayerFirst takes the retired routing keys out of the published layer
// and this machine's layer file before the first stage: this release refuses a
// layer that writes one, and the images stage's rebuild resolves against it,
// so a tail step would come after the stage that already failed on it.
//
// The file is stripped whatever became of the object: the layer stage refuses
// a file that writes one, also where the object is clean, absent or unread.
//
// An unrecorded file is settled before the object is touched.
func (e *initEngine) stripTheLayerFirst(ctx context.Context) error {
	if !e.rewritesTheLayer() {
		return nil
	}
	if err := e.settleUnrecordedLayer(ctx); err != nil && !errors.Is(err, errReposMoveOwed) {
		return err
	}
	e.rewriteTheLayer(ctx)
	return e.stripTheLocalLayerFile(ctx)
}

// rewriteLayerRouting is the converge's tail step: the removal of the retired
// routing keys offered, as a diff, out of every enrolled repository's file. It
// writes no repository's working tree and it asks nothing. The layer's own two
// documents were rewritten before the first stage (stripTheLayerFirst).
func (e *initEngine) rewriteLayerRouting(ctx context.Context) {
	if e.rewritesTheLayer() {
		e.offerRetiredKeyRemoval(ctx)
	}
}

// offerRetiredKeyRemoval prints, for every enrolled repository whose
// fugaro.yaml still writes a retired routing key, one line naming the file and
// the diff of the removal.
//
// It writes nothing: the edit is the repository's own, which is what makes the
// diff an offer rather than a change. It is read from the view the run already
// took (e.repos) rather than from a second read of the list, and a repository
// the reader could not read earns no line here — its own unread line is where
// that is said (repo_notices.go's rule).
func (e *initEngine) offerRetiredKeyRemoval(ctx context.Context) {
	views, _ := e.repos(ctx)
	var lines []initflow.RepoLine
	type offered struct{ repo, diff string }
	var offers []offered
	for _, v := range views {
		if len(v.YAML) == 0 {
			continue
		}
		// agent.auth is skipped: the lift step's own removal deals with it
		// (#5124), so this offer does not name it every run.
		out, notes, err := retiredKeysRemoved(v.YAML, config.InRepo, retiredAuthKey)
		if err != nil || len(notes) == 0 {
			continue
		}
		detail := repoNoticeYAMLFile + ": " + layerRoutingEdit
		if e.drawsSummary() {
			detail += " (diff in the log)"
		}
		line := newRepoLine(v.Repo, initflow.RepoNeedsYou, detail)
		lines = append(lines, line)
		offers = append(offers, offered{repo: line.Repo, diff: cappedDiffText(string(v.YAML), string(out))})
	}
	if len(lines) == 0 {
		return
	}
	e.reportRepos(layerRoutingStep, lines)
	e.oweRepoLines(lines)
	w := e.r.stageDetail()
	for _, o := range offers {
		fmt.Fprintf(w, "%s: %s\n%s", o.repo, repoNoticeYAMLFile, o.diff)
	}
}

// rewriteTheLayer takes the retired routing keys out of the published layer
// object in place, with the read it makes conditional on (so a publisher that
// landed in between is refused rather than overwritten).
//
// The invariant every write of layer_generation keeps: a recorded generation
// means this machine's file holds that object's content, or was merged with it.
// So the new generation is recorded only over the one the file already records.
// Any other record stays as it is, for the merge that is still owed, and a
// failure or a killed run before that merge leaves nothing the next update
// would read as a current file.
func (e *initEngine) rewriteTheLayer(ctx context.Context) {
	r, lc := e.r, e.lc
	ctx = withConfigPin(ctx, r.pin)
	url := recordReadURL(lc)
	data, gen, exists, err := pinnedLayerRead(ctx, lc, url)
	if err != nil {
		r.warn(fmt.Sprintf(layerRoutingUnreadableWarn, projectRetiredKeyNames(), config.ReposKey, safetext.FieldErr(err)))
		return
	}
	if !exists {
		return
	}
	out, notes, err := layerRemover(data, config.InProject)
	if err != nil {
		r.warn(fmt.Sprintf(layerRoutingWriteWarn, retiredKeyNames(notes), "the rewrite", safetext.FieldErr(err)))
		return
	}
	if len(notes) == 0 {
		return
	}
	names := retiredKeyNames(notes)
	// Executable keys live outside `defaults:`: the publish below passes
	// executable=true, which admits them, so it goes ahead only on proof that
	// none changed.
	same, err := sameOutsideDefaults(data, out)
	if err != nil {
		r.warn(fmt.Sprintf(layerRoutingUnwrittenWarn, names, safetext.FieldErr(err)))
		return
	}
	if !same {
		r.warn(fmt.Sprintf(layerRoutingExecutableWarn, names, selfCommand()))
		return
	}
	// Then the session: this step publishes the object every repository of the
	// project resolves against, so a coding agent's session does not rewrite
	// it — the layer stage's own rule for the same object (its Apply
	// refuses a marker before anything else, and what the gate admits a session
	// to is the converge the marks say has already happened, not a layer write).
	// The read above is what decides whether there is anything to say: a layer
	// with no retired key earns no line, and the key one does write is what the
	// warning names, because this release still reads and names it (D3063).
	if agentMarker(os.Getenv, r.stdinTerminal()) != "" {
		r.warn(fmt.Sprintf(layerRoutingAgentWarn, names, selfCommand()))
		return
	}
	l, ps := projectLayerProblems(out, lc)
	if len(ps) > 0 {
		r.warn(fmt.Sprintf(layerRoutingUnwrittenWarn, names, pluginwire.Printable(layerProblemsText(ps))))
		return
	}
	b, err := openRecordBucket(ctx, url)
	if err != nil {
		r.warn(fmt.Sprintf(layerRoutingWriteWarn, names, url, safetext.FieldErr(err)))
		return
	}
	defer b.Close()
	at := &layerAt{old: data, gen: gen, exists: true}
	rec := layerRecord{path: policyConfigPath(lc), lc: lc}
	if lc.LayerGeneration != strconv.FormatInt(gen, 10) {
		unrecorded := *lc
		unrecorded.LayerGeneration = ""
		rec = layerRecord{lc: &unrecorded}
	}
	// The publish's own account of what it replaces is held rather than printed:
	// this rewrite says the one thing R14 asks it to say, and the held lines
	// belong to the refusal that points at them ("shown above"), which is the
	// only path they are read on.
	var held bytes.Buffer
	// executable is true because sameOutsideDefaults proved no executable key
	// changed, and the object no longer parses, so the gate would count every
	// one of them as changed.
	gen, err = publishRepos(ctx, &held, b, l, true, at, rec, nil)
	if err != nil {
		fmt.Fprint(r.w, held.String())
		r.warn(fmt.Sprintf(layerRoutingWriteWarn, names, config.ReposKey, safetext.FieldErr(err)))
		// The record is the one failure that comes after the bytes landed
		// (errLayerWritten): the object IS the stripped document, so the
		// repositories' copies are written on this path too — a copy still
		// writing the key is what doctor reports.
		if errors.Is(err, errLayerWritten) {
			r.pin.layerForward(gen, l.Raw)
			e.fanOutTheLayerCopies(ctx, b, lc, l, gen)
		}
		return
	}
	r.pin.layerForward(gen, l.Raw)
	fmt.Fprintf(r.w, layerRoutingObjectLine+"\n", config.ReposKey, names)
	e.fanOutTheLayerCopies(ctx, b, lc, l, gen)
}

// fanOutTheLayerCopies writes each repository's copy of the layer this run
// rewrote, the way every other publisher of the object does (the layer stage,
// the explicit door): without it the copies keep the retired key and doctor's
// project-layer-copy check reports every repository until a build rewrites
// one. A copy that did not land is a warning over fanOutLayer's own
// per-repository lines, never the update's failure: the keys are out of the
// object, which is what this step is for (the HARD RULE).
func (e *initEngine) fanOutTheLayerCopies(ctx context.Context, b *blobx.Bucket, lc *localcfg.Config, l *config.ProjectRepos, gen int64) {
	if failed := fanOutLayer(ctx, nil, e.r.w, &cloudEnv{lc: lc, bucket: b}, l, gen); failed > 0 {
		e.r.warn(fmt.Sprintf(layerRoutingCopyWarn, failed))
	}
}

// stripTheLocalLayerFile takes the same keys out of this machine's local layer
// file, so the file and the published object stay the same document and no
// later update republishes a key this one removed. The file a person edits by
// hand is backed up first, exactly as the reseed of an older file is. A file
// it cannot find or read is the layer stage's to refuse, with the cause.
//
// A file with no recorded generation is settled first.
func (e *initEngine) stripTheLocalLayerFile(ctx context.Context) error {
	if err := e.settleUnrecordedLayer(ctx); errors.Is(err, errReposMoveOwed) {
		return nil
	} else if err != nil {
		return err
	}
	r, lc := e.r, e.lc
	path, err := localcfg.ReposFile(os.Getenv, lc.Name)
	if err != nil {
		return nil
	}
	data, err := readReposFile(path)
	if err != nil {
		return nil
	}
	out, notes, err := retiredKeysRemoved(data, config.InProject)
	names, backup := retiredKeyNames(notes), ""
	if err == nil && !yamledit.Changed(data, out) {
		return nil
	}
	if err == nil {
		backup, err = backupFile(path, data, time.Now())
	}
	if err == nil {
		err = writeStrippedLayer(path, out)
	}
	if err != nil {
		// The line names the file, and an OS error's own path would push its
		// cause past the limit.
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		r.warn(cappedLine(oneLineCLI(fmt.Sprintf(layerRoutingFileWarn, filepath.Base(path), names, safetext.FieldErr(err)))))
		return nil
	}
	fmt.Fprintf(r.w, layerRoutingFileLine+"\n", path, names, filepath.Base(backup))
	return nil
}

// errReposMoveOwed: the published object is still under its old name, and the
// move settles and strips the file once it has moved it (reposMoveStage.Apply).
var errReposMoveOwed = errors.New("the repo settings are still under their old name")

// refusesUnrecorded is whether this run applies to an installation from a layer
// file it must first be able to place: update's and setup's, not one that only
// plans. A setup with no local config is not one of them: the refusal's own
// remedy, fugaro config pull, cannot run without a project to select, so the
// difference is answered at the Layer stage, once this run has written one.
func (e *initEngine) refusesUnrecorded() bool {
	return e.rewritesTheLayer() || e.r != nil && e.lc != nil && e.r.o.doorName() == setupDoor.name && !e.r.o.planOnly && e.old != nil
}

// settleUnrecordedLayer judges a layer file this machine records no generation
// for against the published one: equal but for the retired keys, the generation
// is recorded at once (by update; setup's layer stage records it); different,
// the run refuses and changes nothing, since
// nothing says which of the two is newer. A file or an object that cannot be
// read or is invalid is the layer stage's to answer for.
func (e *initEngine) settleUnrecordedLayer(ctx context.Context) error {
	if !e.refusesUnrecorded() || layerRecorded(e.lc) {
		return nil
	}
	path, err := localcfg.ReposFile(os.Getenv, e.lc.Name)
	if err != nil {
		return nil
	}
	ours, err := readReposFile(path)
	if err != nil || isLayerShell(e.lc, ours) {
		return nil
	}
	clean, _, _ := retiredKeysRemoved(ours, config.InProject)
	if _, ps := projectLayerProblems(clean, e.lc); len(ps) > 0 {
		return nil
	}
	ctx = withConfigPin(ctx, e.r.pin)
	url := recordReadURL(e.lc)
	theirs, gen, exists, err := pinnedLayerRead(ctx, e.lc, url)
	if err != nil {
		return nil
	}
	if !exists {
		b, err := openRecordBucket(ctx, url)
		if err != nil {
			return nil
		}
		defer b.Close()
		if legacyReposOwed(ctx, b) != nil {
			return errReposMoveOwed
		}
		return nil
	}
	if err := unrecordedLayerDiffers(e.lc, ours, theirs); err != nil {
		return err
	}
	if !e.rewritesTheLayer() {
		return nil
	}
	return layerGenerationRecord(e.r.w, policyConfigPath(e.lc), e.lc, gen)
}

// layerRecorded is whether lc records the generation its layer file was
// written from.
func layerRecorded(lc *localcfg.Config) bool {
	_, err := strconv.ParseInt(lc.LayerGeneration, 10, 64)
	return err == nil
}

// unrecordedLayerDiffers refuses two layers that differ in a value, naming the
// keys and the two ways on. The retired keys are set aside on both sides.
func unrecordedLayerDiffers(lc *localcfg.Config, ours, theirs []byte) error {
	keep := "fugaro config publish sends yours"
	if config.ReadsOldNames() && onOldNames(theirs) {
		// That publish refuses old names in the bucket.
		keep = "with --ours it keeps yours"
	}
	ours, _, _ = retiredKeysRemoved(ours, config.InProject)
	theirs, _, _ = retiredKeysRemoved(currentRepos(theirs), config.InProject)
	if err := publishedLayerRefusal(theirs, lc); err != nil {
		return err
	}
	changes, err := configmerge.Diff(theirs, ours)
	if err != nil {
		return userErr("the repo settings do not compare with the published: %s", cappedLine(pluginwire.Printable(oneLineCLI(err.Error()))))
	}
	if len(changes) == 0 {
		return nil
	}
	return userErr("repo settings differ (%s): fugaro config pull takes the published, %s", fewKeys(changes, 40), keep)
}

// publishedLayerRefusal is why this machine cannot take the published repo
// settings, and what to do; nil when it can.
func publishedLayerRefusal(theirs []byte, lc *localcfg.Config) error {
	if _, ps := config.ParseProjectRepos(theirs, config.ReposAnchor{Project: lc.Name, GCPProject: lc.GCPProject}); len(ps) > 0 {
		if why := renamedRefusal(theirs, ps); why != "" {
			if !strings.Contains(why, "run fugaro update") {
				why += "; else fugaro config rollback GEN --document layer"
			}
			return userErr("published repo settings: %s", why)
		}
		// A newer release's key reads the same as a mistake here.
		return userErr("published repo settings: %s; upgrade fugaro, else run fugaro config rollback GEN --document layer", clipped(ps[0].String(), 45))
	}
	if _, ps := projectLayerProblems(theirs, lc); len(ps) > 0 {
		// Valid settings that need an entry this machine lacks: the problem
		// names it, and replacing them would drop a teammate's work.
		return userErr("published repo settings: %s", clipped(ps[0].Message, 115))
	}
	return nil
}

// clipped is unvalidated text as one printable run of at most room characters.
func clipped(s string, room int) string {
	r := []rune(pluginwire.Printable(oneLineCLI(s)))
	if len(r) > room {
		return string(r[:room-3]) + "..."
	}
	return string(r)
}

// recordEqualLayer records the published generation for an unrecorded layer
// file that holds the published values, before a command edits it: afterwards
// nothing says the difference is that edit.
func recordEqualLayer(ctx context.Context, lc *localcfg.Config, ours []byte) error {
	if layerRecorded(lc) || isLayerShell(lc, ours) {
		return nil
	}
	theirs, gen, exists, err := layerPublishedRead(ctx, lc, recordReadURL(lc))
	if err != nil || !exists || unrecordedLayerDiffers(lc, ours, theirs) != nil {
		return nil
	}
	return layerGenerationRecord(io.Discard, policyConfigPath(lc), lc, gen)
}

// fewKeys names the changed keys that fit in room, at least one, and counts the
// rest.
func fewKeys(changes []configmerge.Change, room int) string {
	rest := func(n int) string {
		if n == 0 {
			return ""
		}
		return fmt.Sprintf(" and %d more", n)
	}
	shown := ""
	for i, c := range changes {
		key := pluginwire.Printable(c.ShownKey())
		next := key
		if i > 0 {
			next = shown + ", " + key
		}
		if left := rest(len(changes) - i - 1); len([]rune(next+left)) > room {
			if i > 0 {
				return shown + rest(len(changes)-i)
			}
			k := []rune(key)
			return "..." + string(k[max(0, len(k)-(room-3-len(left))):]) + left
		}
		shown = next
	}
	return shown
}
