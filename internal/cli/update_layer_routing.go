package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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
	layerRoutingFileWarn   = "the local layer file still writes %s: %s (%s)"
	layerRoutingObjectLine = "rewrote %s without %s: no release reads it any more"
	layerRoutingFileLine   = "rewrote %s without %s; backup: %s"
	layerRoutingMergedLine = "published values won over yours in %s; backup: %s"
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
func (e *initEngine) stripTheLayerFirst(ctx context.Context) {
	if e.rewritesTheLayer() {
		e.rewriteTheLayer(ctx)
		e.stripTheLocalLayerFile(ctx)
	}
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
// A file with no recorded generation may be older than the bucket, and
// stripped it would be published over it. It takes the published values first,
// and where it cannot it keeps the key, so that the layer stage refuses it in
// this run and in the next.
func (e *initEngine) stripTheLocalLayerFile(ctx context.Context) {
	r, lc := e.r, e.lc
	path, err := localcfg.ReposFile(os.Getenv, lc.Name)
	if err != nil {
		return
	}
	data, err := readReposFile(path)
	if err != nil {
		return
	}
	out, notes, err := retiredKeysRemoved(data, config.InProject)
	if err != nil {
		r.warn(fmt.Sprintf(layerRoutingFileWarn, retiredKeyNames(notes), path, safetext.FieldErr(err)))
		return
	}
	if !yamledit.Changed(data, out) {
		return
	}
	names, gen, replaced := retiredKeyNames(notes), int64(0), false
	if lc.LayerGeneration == "" {
		merged, at, err := e.publishedOver(ctx, out)
		if errors.Is(err, errReposMoveOwed) {
			return
		}
		if err != nil {
			r.warn(fmt.Sprintf(layerRoutingFileWarn, names, path, safetext.FieldErr(err)))
			return
		}
		if !bytes.Equal(merged, out) {
			diff, derr := configmerge.Diff(out, merged)
			out, gen, replaced = merged, at, derr != nil || len(diff) > 0
		}
	}
	backup, err := backupFile(path, data, time.Now())
	if err != nil {
		r.warn(fmt.Sprintf(layerRoutingFileWarn, names, path, safetext.FieldErr(err)))
		return
	}
	if err := writeStrippedLayer(path, out); err != nil {
		r.warn(fmt.Sprintf(layerRoutingFileWarn, names, path, safetext.FieldErr(err)))
		return
	}
	if gen != 0 {
		if err := layerGenerationRecord(r.w, policyConfigPath(lc), lc, gen); err != nil {
			// Unrecorded, the next update would take this file for one it may
			// publish: the key goes back, so that it merges again instead.
			if werr := writeFileAtomic(path, data); werr != nil {
				err = errors.Join(err, werr)
			}
			r.warn(fmt.Sprintf(layerRoutingFileWarn, names, path, safetext.FieldErr(err)))
			return
		}
	}
	if replaced {
		fmt.Fprintf(r.w, layerRoutingMergedLine+"\n", path, filepath.Base(backup))
		return
	}
	fmt.Fprintf(r.w, layerRoutingFileLine+"\n", path, names, filepath.Base(backup))
}

// errReposMoveOwed: the published object is still under its old name, and the
// move strips the file once it has moved it (reposMoveStage.Apply).
var errReposMoveOwed = errors.New("the repo settings are still under their old name")

// publishedOver is ours with the published values over it, as `config pull`
// merges a file with no recorded generation, and the generation they were read
// at. With nothing published it is ours.
func (e *initEngine) publishedOver(ctx context.Context, ours []byte) ([]byte, int64, error) {
	ctx = withConfigPin(ctx, e.r.pin)
	url := recordReadURL(e.lc)
	theirs, gen, exists, err := pinnedLayerRead(ctx, e.lc, url)
	if err != nil {
		return nil, 0, err
	}
	if !exists {
		b, err := openRecordBucket(ctx, url)
		if err != nil {
			return nil, 0, err
		}
		defer b.Close()
		if legacyReposOwed(ctx, b) != nil {
			return nil, 0, errReposMoveOwed
		}
		return ours, 0, nil
	}
	if bytes.Equal(ours, theirs) {
		return ours, gen, nil
	}
	if _, notes, _ := retiredKeysRemoved(theirs, config.InProject); len(notes) > 0 {
		return nil, 0, errors.New("the published copy still writes it")
	}
	s := &cfgSession{lc: e.lc}
	p, err := s.planRead(ctx, &cfgDoc{name: docLayer, ours: ours, hasOurs: true, theirs: theirs, exists: true, gen: gen}, configmerge.Resolution{}, e.r.stageDetail())
	if err != nil {
		return nil, 0, err
	}
	// The same keys and values are the published bytes, not another publish.
	if left, err := configmerge.Diff(theirs, p.merged); err == nil && len(left) == 0 {
		return theirs, gen, nil
	}
	return p.merged, gen, nil
}
