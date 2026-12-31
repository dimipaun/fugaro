package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// The project layer as a stage of the converge (D830/D831), and the one local
// layer file beside the project config: `fugaro setup` and `fugaro update` seed
// the file from the published object when there is none, publish the file when
// it differs from the published one, and record the generation the file was
// written from (D854).
//
// It is the object every repository of the project resolves against, so the
// publish is a confirmation of its own (the stage is SelfConfirming) and the
// executable-key gate is the one publishRepos already holds: `fugaro update`
// has no --executable-changes, exactly as the door that owns that flag is the
// one that takes it, so its refusal names `fugaro config publish
// --executable-changes`.
//
// The seeding half exists for the same rule the policy stage does: `fugaro
// update` is the whole upgrade. Without it, an installation whose project
// publishes a layer ends the one command with no file at the path D830 names,
// and the owner's next step is a file they have never seen.

// layerSeedWhat, layerPublishWhat, layerReseedWhat and layerShellWhat are the
// four things this stage asks before it writes, in the words the operator
// reads.
const (
	layerSeedWhat    = "this writes your local layer file from the published project layer: it is the file you edit, and the file fugaro update publishes"
	layerPublishWhat = "this rewrites the published project layer from your local layer file: every repository of the project resolves against it, and so does every run of them"
	layerReseedWhat  = "this re-seeds your local layer file from the published project layer: the file you have now is kept beside it"
	layerShellWhat   = "this creates your local layer file: this project has published no layer, so it starts from the three anchor keys"
)

// confirmWrite is the confirmation of this stage's three writes: nothing at all
// for the owner's own terminal on a managed project — the owner's ruling of
// 2026-11-06, and the same shape the policy stage's writes take — and the
// confirmation of any other write that loses no data and takes no secret value
// everywhere else (confirmStageWrite: a person at their own terminal answers it
// by being there, --yes answers it where the flag reaches the stage, --ask puts
// the question back). With nobody at the session the two local writes go with
// one line (confirmOwnWrite; publish cuts itself before this). Nothing is typed (T7, docs/no-prompt-policy): the project's
// name this used to ask for is gone.
//
// What the owner reads instead is what stands above the sentence: the plan this
// stage printed (the layer file, the generation), a re-seed's three-way state,
// and — for the publish, the one of the three that replaces the document every
// repository resolves against — the diff publishRepos prints before it asks
// (the object it replaces, the lines that differ, and any executable change),
// so the replacement is read before the write rather than reported after it. A
// layer publish loses no data — the write is conditional on the generation the
// run read, and a re-seed keeps the file it replaces beside it — and takes no
// secret value, which is the whole of what the ruling leaves asked.
//
// It is not a verdict about any plan: this stage's document is judged nowhere
// (the layer stage is not one of the gate's stages), so the sentence claims
// none, and a coding agent's session never reaches Apply at all.
func (s *layerStage) confirmWrite(lc *localcfg.Config, env initflow.Env, what string) error {
	r := s.e.r
	if r.o.afterWrite && r.repLog != nil {
		// The write the person just made is the whole of what they asked: the
		// note is the log's, and a refusal is an error, not a note. With no log
		// the note stays on the screen.
		out := r.cmd.OutOrStdout()
		r.cmd.SetOut(r.repLog)
		defer r.cmd.SetOut(out)
	}
	return confirmOwnWrite(r.cmd, lc, restoreAsk(r.conditions(), r.asksBack()), r.gateStandsIn(), env.Yes, what)
}

// layerStage is the stage itself.
type layerStage struct {
	e       *initEngine
	planned bool
	p       *layerPlan
	err     error

	// published is set when this run's write of the project layer object
	// landed, which is the fact the lift stage's migration records wait for:
	// a record claims that a repository's lifted values are published, and
	// what publishes them is this object and nothing else. A run that
	// re-seeded the file, recorded a generation, or never reached the write
	// leaves it false, and so does a publish the operator did not confirm.
	published bool
}

func newLayerStage(e *initEngine) *layerStage { return &layerStage{e: e} }

// forget drops the read this stage's plan was made from, so that the next one
// is made from the file as it stands now. The lift stage writes its lifted
// values into the very file this stage publishes, and it runs before this one:
// without this the publish would be made from the document the run read before
// that write, or refused as one that changed under it — leaving the migration
// written on this machine and never published (update_lift.go).
func (s *layerStage) forget() {
	s.planned, s.p, s.err = false, nil, nil
}

func (layerStage) Name() string    { return initflow.Layer }
func (layerStage) SelfConfirming() {}

func (layerStage) Left() initflow.Left {
	return initflow.Left{Stage: initflow.Layer, Kind: initflow.LeftCommand, Text: selfCommand() + " update"}
}

// layerPlan is one read of the project layer, the local layer file and the
// generation this machine's config records, and what this run does about them.
// The read is taken once and kept for the whole run (plan): the check, the plan
// the operator is shown and the apply all work from it, and the write is
// conditional on the generation THAT read returned, so a publisher that landed
// in between is refused rather than overwritten.
//
// The bucket handle itself is not kept: what a write needs from the read is the
// bytes and the generation (layerAt), and a handle held across three phases of
// the loop would have to be closed by whichever of them ran last.
type layerPlan struct {
	lc         *localcfg.Config
	url        string // the runs bucket, as this machine reads it
	path       string // the one local layer file (D830)
	configPath string // the local project config the generation is recorded in ("" when there is none)

	exists bool
	local  []byte
	l      *config.ProjectRepos // the local file parsed, when it exists

	published []byte
	pubExists bool
	gen       int64

	// recorded is the generation this machine's config records as the one its
	// layer file was written from ("" when it records none).
	recorded string

	// skip is a sentence for a state with nothing to do that is worth saying,
	// and it is the stage's whole answer then.
	skip string
	// skipUndone says the skip above is not "nothing to do": the bucket this
	// run would publish into could not be read, so whether anything is owed is
	// unknown rather than nothing, and the step this stage was run for stays
	// owed (initflow.Status.Undone). The other skip — no local layer file and
	// no published object — is nothing to do and leaves this false.
	skipUndone bool
	// unread is why the published object was not read, where that is the skip.
	unread error
	// skipIdle marks the skips that are "nothing to do", as skipUndone marks
	// the ones that are not.
	skipIdle bool
	// shell: there is no local file of the owner's and the project has
	// published none, so this run writes the minimal file (version, project,
	// gcp_project) a project-layer write needs and leaves it unpublished.
	shell bool
	// shellHere says the file at the path is already that minimal shell: a
	// steady state, not a file to write again. A shell is not the owner's
	// document, so a reader treats it as no file of the owner's (isLayerShell).
	shellHere bool
	// seed: there is no local file and the project has published one.
	seed bool
	// publish: the local file is there and differs from the published object.
	publish bool
	// recordGen: the file and the object agree and the record is not the
	// generation the file is written from.
	recordGen bool
	// renameSeed: the published object is on the old names, so the seed is
	// followed by the publish of its rename: one update is the whole upgrade.
	renameSeed bool
	// staleCopies is the repositories whose copy is not the published object, as
	// a failed fan-out leaves them, and which this run writes again.
	staleCopies map[string]localcfg.Repo
	// stale: D854's refusal — the published object has moved past the
	// generation this machine's file was written from, so publishing would
	// replace someone else's newer layer with this older file.
	stale *layerGenerationState

	// rigor is the wizard's rigor answer (task W of
	// docs/rigor-command/implementation-plan.md; D900), when this run was
	// given one: the mode it writes into the file before publishing it. The
	// state above is then the state AFTER the write — local, l and exists
	// describe the document this run leaves — so the publish below is the
	// ordinary one and the answer reaches the project in the run that asked
	// for it.
	rigor *layerRigor
	// pubSkip is why the answer written above is left UNPUBLISHED: the project
	// layer's bucket could not be read, so this run has nothing to compare a
	// publish against and makes none. What it leaves is the state a declined
	// confirmation leaves — the answer written into the file, the object
	// untouched — whose one documented next step is `fugaro update`
	// (doctor's local-layer-file check). The answer itself is not lost with
	// the bucket: it is this machine's own write, and the file is where the
	// next converge reads it from.
	pubSkip string
	// effort is the move of the layer's level efforts into the local config's
	// crafts (update_effort_migrate.go): the document this run leaves is local,
	// like the rigor answer's, and the file is written before it is published.
	effort *layerEffort
}

// layerEffort is the move and the bytes it was made from; writeBase says the
// file did not exist and base is the published object.
type layerEffort struct {
	m         *effortMigration
	base      []byte
	writeBase bool
}

// effortAnswer applies the move to the document this run would leave, when the
// layer still carries level efforts and there is a config file to move them to.
// The plan then classifies the result as any local edit, so a stale record still
// refuses it. A document this edit cannot change leaves the plan as it was.
func (p *layerPlan) effortAnswer(lc *localcfg.Config) {
	if p.configPath == "" {
		return
	}
	base, writeBase := p.local, false
	switch {
	case p.exists:
	case p.pubExists:
		base, writeBase = currentRepos(p.published), true
	default:
		return
	}
	m := migrateLevelEffort(base, lc)
	if m == nil {
		return
	}
	l, problems := projectLayerProblems(m.layer, lc)
	if len(problems) > 0 {
		return
	}
	p.effort = &layerEffort{m: m, base: base, writeBase: writeBase}
	p.local, p.l, p.exists = m.layer, l, true
}

// layerRigor is the wizard's answer as this stage acts on it: the mode, the
// bytes it is spliced into, the document the splice produces, and whether the
// write path has to create the file first.
//
// base is the local layer file when there is one, the published object when
// there is not (a project whose layer someone else published: the answer
// replaces a value in it rather than starting from nothing), and the shell
// `fugaro rigor set` creates when neither exists — which is a first run of
// `fugaro setup`, the only run this answer is given on.
//
// writeBase is set for the two bases that are not this machine's file: the
// write path compares and swaps against the file it re-reads, so a file that is
// not there yet is written with the base first, and one that IS there is left
// to the swap (which is also what shows a replaced value in the diff).
type layerRigor struct {
	mode      rigor.Rigor
	base      []byte
	next      []byte
	writeBase bool
}

// rigorDefaultPath is `defaults.rigor.default`, the one key the answer is
// written to: the project layer's default mode (internal/config's
// ProjectLayer.Defaults.Rigor).
var rigorDefaultPath = []string{"defaults", "rigor", "default"}

// layerRigorShell is the document a created layer file starts from: the three
// anchor keys of the layer format, and nothing else — the same shell
// `fugaro rigor set` creates (rigor.go's rigorCreateLayerFile), so the file a
// setup run leaves behind and the file that command leaves behind are one
// document and not two spellings of one.
func layerRigorShell(lc *localcfg.Config) []byte {
	return []byte(fmt.Sprintf("version: 1\nproject: %s\ngcp_project: %s\n", lc.Name, lc.GCPProject))
}

// layerGenerationState is D854's third value for the layer: what this machine's
// config records, and what the object is at, told apart by the record.
type layerGenerationState struct {
	recorded  string
	published int64
}

func (s layerGenerationState) text() string {
	return fmt.Sprintf("generation %s recorded for this machine's config, generation %d published at %s", generationText(s.recorded), s.published, config.ReposKey)
}

// plan reads the object, the file and the record once per run.
//
// The answer is read under the question's own condition (setupCreates), and
// not from the flag alone: the Layer stage is the flag's only reader, so a
// value that reached the options on a run that was never asked — a walk that
// settles the name from an installation and returns before the question, a
// door that creates nothing — would be written and published here by a run
// whose question nobody answered.
func (s *layerStage) plan(ctx context.Context) (*layerPlan, error) {
	if !s.planned {
		s.planned = true
		if m := s.e.reposMove; m != nil && m.pending {
			s.p = &layerPlan{skip: "the published repo settings are still under their old name, so this run leaves them alone", skipUndone: true}
			return s.p, nil
		}
		s.p, s.err = layerPlanFor(withConfigPin(ctx, s.e.r.pin), s.e.lc, s.rigorMode())
		if s.err == nil {
			s.findOldNames()
			s.findStaleCopies(ctx)
		}
	}
	return s.p, s.err
}

// findOldNames marks the rename this update still owes where there is no local
// layer file. Only the owner writes it (D5495).
func (s *layerStage) findOldNames() {
	p := s.p
	if !config.ReadsOldNames() || !p.pubExists || p.publish || p.skip != "" {
		return
	}
	if agentMarker(os.Getenv, s.e.r.stdinTerminal()) != "" {
		return
	}
	if onOldNames(p.published) {
		_, ok := p.renamedPublished()
		p.renameSeed = p.seed && ok
	}
}

// reposCopyReadsAtOnce is how many copies one update reads at a time.
const reposCopyReadsAtOnce = 8

// findStaleCopies marks the copies this run writes again: missing, not the
// published object, or unreadable, which the write then says the cause of. A
// publish writes every copy itself. A copy this session leaves alone is one
// warning: it fails no update, so one that cannot be helped here stops nothing.
func (s *layerStage) findStaleCopies(ctx context.Context) {
	p := s.p
	if !p.pubExists || p.publish || p.skip != "" || len(p.lc.Repos) == 0 || onOldNames(p.published) {
		return
	}
	if _, ok := p.renamedPublished(); !ok {
		return
	}
	b, err := openRecordBucket(ctx, p.url)
	if err != nil {
		s.e.r.warn("the repositories' copies of the repo settings were not checked: " + oneLineCLI(err.Error()))
		return
	}
	defer b.Close()
	env, want := &cloudEnv{lc: p.lc, bucket: b}, config.LayerSum(p.published)
	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		unknown []string
		stale   = map[string]localcfg.Repo{}
		slots   = make(chan struct{}, reposCopyReadsAtOnce)
	)
	for repo, entry := range p.lc.Repos {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			slug, serr := env.repoSlug(repo, checkoutOf(ctx, repo))
			var sum string
			var err error
			if serr == nil {
				rctx, cancel := context.WithTimeout(ctx, layerBucketTimeout)
				defer cancel()
				sum, err = reposCopySum(rctx, b, slug)
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case serr != nil:
				unknown = append(unknown, oneLineCLI(serr.Error()))
			case err != nil || sum != want:
				stale[repo] = entry
			}
		}()
	}
	wg.Wait()
	if n := len(unknown); n > 0 {
		// repoSlug's own sentence has the cause and the fix.
		line := "not copied: " + slices.Min(unknown)
		if n > 1 {
			line += fmt.Sprintf(" (and %d more)", n-1)
		}
		s.e.r.warn(line)
	}
	if len(stale) == 0 {
		return
	}
	left := fmt.Sprintf("%d %s of the repo settings not up to date: ", len(stale), plural(len(stale), "repository's copy", "repositories' copies"))
	if agentMarker(os.Getenv, s.e.r.stdinTerminal()) != "" {
		s.e.r.warn(left + "run " + selfCommand() + " update in your own terminal")
		return
	}
	// The role a publish asks, and only once there is a copy to write.
	if err := settingsAccessGate(ctx, p.lc, "writing the repositories' copies"); err != nil {
		cause := oneLineCLI(strings.TrimPrefix(err.Error(), "nothing was written: "))
		if strings.Contains(cause, "needs admin") {
			cause = "ask an admin to run " + selfCommand() + " update"
		}
		s.e.r.warn(left + cause)
		return
	}
	p.staleCopies = stale
}

// withCopies is a stage detail with what this run does about the copies, which
// is the whole of it where the stage has no other work.
func (p *layerPlan) withCopies(st initflow.Status, detail string) string {
	if n := len(p.staleCopies); n > 0 {
		copies := fmt.Sprintf("%d %s missing or out of date: this run writes the repo settings there again", n, plural(n, "repository's copy is", "repositories' copies are"))
		if st.State == initflow.Done {
			detail = copies
		} else {
			detail += "; " + copies
		}
	}
	return detail
}

// onOldNames is whether repo settings as published still have an old key name.
func onOldNames(data []byte) bool { return !bytes.Equal(historyRepos(data), data) }

// renamedPublished is the published layer with only its key names changed;
// false when that is no valid layer. The local config is not asked: an entry a
// teammate's settings need and this machine lacks is no fault of the rename.
func (p *layerPlan) renamedPublished() (*config.ProjectRepos, bool) {
	l, ps := config.ParseProjectRepos(currentRepos(p.published), config.ReposAnchor{Project: p.lc.Name, GCPProject: p.lc.GCPProject})
	return l, len(ps) == 0
}

// rigorMode is the wizard's rigor answer this run writes (task W of
// docs/rigor-command/implementation-plan.md; D900): the answer this run was
// given, when it is the run that creates the installation, and otherwise the
// one a run that was asked wrote down in the local config before it stopped
// (localcfg.Config.RigorPending, written by writeConfig).
//
// The second reading is what keeps the answer from being lost. The question is
// asked once, and a config that exists means no later run is asked it — the
// wizard asks nothing and refuses --rigor by name (setupRigorRefusal) — so a
// first run that failed or stopped between its Installation stage, which writes
// that config, and this stage would otherwise leave the project on the built-in
// pro with `fugaro rigor set` as the only way back.
func (s *layerStage) rigorMode() rigor.Rigor {
	if s.e.r.o.setupCreates(s.e.firstRun()) {
		return rigor.Rigor(s.e.r.o.rigor)
	}
	if s.e.lc == nil {
		return ""
	}
	return rigor.Rigor(s.e.lc.RigorPending)
}

// localLayer is this machine's layer file, or a nil layer where there is none.
// A file that cannot be read or is invalid is refused in one line with its
// first problem: the update calls it before it applies anything, and every
// apply of the schedules the file states calls it again.
//
// The same read the door makes (readReposFile, config.ReadRegular): a symlink
// or an oversized file is refused here as it is there, so the file the layer
// stage publishes is the file `fugaro config publish` does.
func localLayer(lc *localcfg.Config) (path string, data []byte, l *config.ProjectRepos, err error) {
	path, err = localcfg.ReposFile(os.Getenv, lc.Name)
	if err != nil {
		return "", nil, nil, userErr("the project layer: %v", err)
	}
	data, err = readReposFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, nil, nil, nil
	}
	if err != nil {
		// The error's own full path would push its cause past the limit.
		return path, nil, nil, invalidReposFile(lc.Name, []config.Problem{{Message: strings.ReplaceAll(err.Error(), path, "it")}})
	}
	// The update takes the retired keys out of the file; a plan or another
	// door judges it as the update will leave it.
	data, _, _ = retiredKeysRemoved(data, config.InProject)
	l, ps := projectLayerProblems(data, lc)
	if len(ps) > 0 {
		return path, nil, nil, invalidReposFile(lc.Name, ps)
	}
	return path, data, l, nil
}

// layerPlanFor reads the state and decides what this run does about it. A
// refusal here is the run's (a local file that does not parse is an edit the
// operator has to fix before anything can be published from it); a bucket that
// cannot be read is not, and is reported as the skipped stage it is.
//
// The unrecorded-difference refusal — a file that differs from the object with
// no history to place it — is returned WITH the plan, whose published bytes are
// the project's answer, because the installation stage runs before this one and
// corrects the schedules from them (publishedJobsPaused). Every other refusal
// returns no plan.
//
// mode is the wizard's rigor answer, and "" for every run that was not asked
// (task W of docs/rigor-command/implementation-plan.md; D900): an answer turns
// the state below into the state it leaves, because the run that asks writes
// what it was told.
func layerPlanFor(ctx context.Context, lc *localcfg.Config, mode rigor.Rigor) (*layerPlan, error) {
	p := &layerPlan{lc: lc, url: recordReadURL(lc)}
	path, data, l, err := localLayer(lc)
	if err != nil {
		return nil, err
	}
	p.path, p.configPath, p.recorded = path, policyConfigPath(lc), lc.LayerGeneration
	p.exists, p.local, p.l = l != nil, data, l
	bucketNote := projectLayerBucketNote(lc)
	var (
		pub    []byte
		gen    int64
		exists bool
		perr   error
	)
	if bucketNote == "" {
		pub, gen, exists, perr = pinnedLayerRead(ctx, lc, p.url)
	} else {
		perr = errors.New(bucketNote)
	}
	switch {
	case perr != nil:
		// The bucket this run would publish into cannot be read, so nothing of
		// this stage can be decided: the published bytes are what a seed writes
		// and what a publish is compared against. It is a skip and not the
		// run's failure for the reason the layer is best effort everywhere else
		// (findLayer's own fallback, doctor's local-layer-file check): the
		// state it leaves is a local file the owner can still edit, and
		// `fugaro config repos` and doctor report the same thing the next time
		// the bucket answers.
		//
		// The wizard's answer is the one thing here that is NOT the bucket's
		// to decide (task W): the local half is this machine's own write, and
		// dropping it would lose the answer for good — a config that exists
		// means the wizard asks nothing on the next converge, and refuses
		// --rigor besides. So the file is written and only the publish is
		// dropped, which is the state a declined confirmation already leaves;
		// the bucket's bytes are what the publish would have been compared
		// against, and the comparison is what a publish may not skip (D854).
		if mode != "" {
			base, writeBase := p.local, false
			if !p.exists {
				base, writeBase = layerRigorShell(lc), true
			}
			if err := p.rigorAnswer(lc, mode, base, writeBase); err != nil {
				return nil, err
			}
			p.pubSkip = fmt.Sprintf("the project layer's bucket (%s) could not be read: %s", p.url, oneLineCLI(perr.Error()))
			if bucketNote != "" {
				p.pubSkip = bucketNote
			}
			return p, nil
		}
		if p.effortAnswer(lc); p.effort != nil {
			// Like the rigor answer, the move is this machine's own write: the
			// file and the config take it, and only the publish is dropped.
			p.pubSkip = fmt.Sprintf("the project layer's bucket (%s) could not be read: %s", p.url, oneLineCLI(perr.Error()))
			if bucketNote != "" {
				p.pubSkip = bucketNote
			}
			return p, nil
		}
		p.skip = fmt.Sprintf("the project layer's bucket (%s) could not be read, so this run leaves the project layer and its local layer file as they are: %s", p.url, oneLineCLI(perr.Error()))
		if bucketNote != "" {
			// Not a read that failed: nothing will ever be read here, so no step is owed.
			p.skip = bucketNote
			return p, nil
		}
		p.unread = perr
		// Nothing of this stage was decided, so nothing of it is answered: a
		// step run for this stage stays owed until a run reads the bucket
		// (Check's Undone).
		p.skipUndone = true
		return p, nil
	case exists:
		p.published, p.pubExists, p.gen = pub, true, gen
	}
	recorded, rerr := strconv.ParseInt(p.recorded, 10, 64)
	hasRecord := p.recorded != "" && rerr == nil
	if !hasRecord && p.exists && p.pubExists && !isLayerShell(lc, p.local) {
		// Nothing says which of the two is newer (D854, amended 2026-12-25).
		// The refusal comes back with the read that answers it: the installation
		// stage runs before this one and corrects the schedules this same read
		// decides (publishedJobsPaused), and where this file is refused the
		// published object is the project's answer.
		if err := unrecordedLayerDiffers(lc, p.local, p.published); err != nil {
			return p, err
		}
	}
	// The wizard's rigor answer (task W; D900) is spliced into the file before
	// the state below is read, and it is read here rather than in Apply because
	// the check, the plan the operator is shown and the apply are one read: what
	// the answer leaves is a local file that differs from the published object,
	// which is the publish this stage already knows how to make.
	//
	// The three bases are the file, the published object and the shell, in that
	// order: a project whose layer someone else published gets the value they
	// set REPLACED in their document (the diff the write path prints shows it),
	// and a project with no layer at all gets the file `fugaro rigor set` would
	// have created — which is what makes the answer reach the project in this
	// run instead of a second command (the HARD RULE).
	//
	// D854's stale state is not a state this answer can be in: it needs a
	// generation this machine's config records, the answer is given on a first
	// run, and a first run records none. The comparison the publish makes is
	// what would catch a layer that moved in the meantime, so the answer is not
	// gated on it twice.
	if mode != "" {
		// A shell is what a setup cut short leaves, not a file of the owner's —
		// unless it records the published generation, which this run must not
		// seed over: the answer is spliced into the owner's own document.
		placeholder := p.pubExists && isLayerShell(lc, p.local) && !layerShellFromPublished(lc, p.local, p.pubExists, p.gen)
		base, writeBase := p.local, false
		switch {
		case p.exists && !placeholder:
		case p.pubExists:
			base, writeBase = currentRepos(p.published), true
		default:
			base, writeBase = layerRigorShell(lc), true
		}
		if err := p.rigorAnswer(lc, mode, base, writeBase); err != nil {
			return nil, err
		}
		p.publish = true
		return p, nil
	}
	// Not under D854's refusal: a re-seed replaces the file with the published
	// one, so a move made into it first would be written and lost.
	if !(hasRecord && recorded != gen && gen == 0) {
		p.effortAnswer(lc)
	}
	// A local layer file that is exactly the minimal shell `fugaro update`
	// writes for a project that has published no layer is not the owner's
	// document: it carries the layer format's three anchors and nothing else,
	// and its whole purpose is that a project-layer write has a file to land
	// in. Every decision below is the one an absent file gets, so a project
	// that publishes a layer later seeds over the shell rather than publishing
	// the shell over the layer.
	//
	// The shell `writeShell` leaves records no generation, and one an earlier
	// release left beside a layer it then lost records a generation that is not
	// the published one — neither is the owner's. A shell that records the
	// published generation is the owner's document cut to the anchors — by hand,
	// or by the engine move's cut of `defaults`, which takes that generation with
	// it. A published layer is there to merge the cut against, so its removals
	// publish rather than being seeded over.
	if p.exists && isLayerShell(p.lc, p.local) && !layerShellFromPublished(p.lc, p.local, p.pubExists, p.gen) {
		p.shellHere = true
		p.exists, p.local, p.l = false, nil, nil
	}
	switch {
	case !p.exists && !p.pubExists:
		if p.shellHere {
			p.skip = fmt.Sprintf("the local layer file %s is the minimal one fugaro update writes: this project has published no layer, so edit it and run %s to publish it", p.path, selfCommand()+" update")
			p.skipIdle = true
			break
		}
		p.shell = true
	case !p.exists:
		p.seed = true
	case !p.pubExists:
		p.publish = true
	case bytes.Equal(p.local, p.published):
		// Equal only once the level efforts are out of the file: a write is due
		// even where the generation is already recorded.
		p.recordGen = !hasRecord || recorded != gen || p.effort != nil
	default:
		// Differing bytes are never the whole answer (D854): a record that is not
		// the generation published now means this file was written from an object
		// the bucket no longer holds — an older one, after another machine
		// published past it, or a newer one, after the object was deleted and
		// re-created or the bucket was restored — so the bytes here are not what
		// the published object descends from, and publishing would replace a
		// layer this machine cannot account for. The owner decides, and the
		// remedy is the re-seed, not this file's bytes.
		//
		// Only where the backend keeps no generations (gen 0): where it does,
		// the publish merges against the recorded one (D4091).
		if hasRecord && recorded != gen && gen == 0 {
			p.stale = &layerGenerationState{recorded: p.recorded, published: gen}
			break
		}
		p.publish = true
	}
	return p, nil
}

// rigorAnswer splices the wizard's answer into the document this run writes
// (base, which the two callers pick) and records the state it leaves: the mode,
// the bytes, the document and the parsed layer, with every other plan flag
// cleared, because the answer is what this run does and nothing else.
//
// It is one helper because the answer is spliced on two walks — the ordinary
// one, where the bucket was read, and the one where it could not be, where the
// file is still written and only the publish is dropped (pubSkip) — and the two
// must write the same bytes for the same answer.
func (p *layerPlan) rigorAnswer(lc *localcfg.Config, mode rigor.Rigor, base []byte, writeBase bool) error {
	// The answer is read again where it is written. The question's own reader is
	// the one reading (setupRigorMode), so the value that reaches the file is a
	// mode and not whatever a run carried here: a walk that skips the question —
	// `fugaro update` on a machine with no project config, whose wizard returns
	// before it — must not be able to write a mode no layer may set, hotfix
	// above all (D834), and a near miss would otherwise be written and refused
	// only at the read-back below.
	read, err := setupRigorMode(string(mode))
	if err != nil {
		return userErr("--rigor %s: %v", pluginwire.Printable(string(mode)), err)
	}
	next, err := yamledit.SetScalar(base, rigorDefaultPath, string(read))
	if err != nil {
		return userErr("writing the rigor mode into %s: %v", p.path, err)
	}
	l, problems := projectLayerProblems(next, lc)
	if len(problems) > 0 {
		// A backstop: the answer is one scalar the layer parser reads, and a
		// document that does not read back is refused rather than published as
		// the shell it might have been left as.
		return userErr("%s would not read back after the rigor answer was written into it: %s", p.path, pluginwire.Printable(layerProblemsText(problems)))
	}
	p.rigor = &layerRigor{mode: read, base: base, next: next, writeBase: writeBase}
	p.local, p.l, p.exists = next, l, true
	p.seed, p.recordGen, p.stale, p.skip, p.pubSkip = false, false, nil, "", ""
	return nil
}

// layerPublishedRead reads the published object for the stage; a var because a
// file:// or mem:// bucket reports generation 0 for every object, and the state
// D854's refusal exists for — a published generation ahead of the record — is
// one only a test can hand the stage.
var layerPublishedRead = readPublishedLayer

// pinnedLayerRead is the layer an update's stages apply: the bytes its plan
// pinned (R6), and a fresh read only where no generation was pinned.
func pinnedLayerRead(ctx context.Context, lc *localcfg.Config, url string) (data []byte, gen int64, exists bool, err error) {
	if p := configPinFrom(ctx); p != nil && p.layerGen != 0 {
		return p.layer, p.layerGen, true, nil
	}
	return layerPublishedRead(ctx, lc, url)
}

// readPublishedLayer reads the canonical project layer object from url, the
// runs bucket as this machine reads it. exists is false — with no error — when
// the project has published none, which is a state of its own and not a
// failure.
func readPublishedLayer(ctx context.Context, lc *localcfg.Config, url string) (data []byte, gen int64, exists bool, err error) {
	if fakeEndpointsOnGS(lc, url) {
		return nil, 0, false, errors.New("the local config's storage endpoint is a fake, so the real bucket is not read")
	}
	b, err := openRecordBucket(ctx, url)
	if err != nil {
		return nil, 0, false, err
	}
	defer b.Close()
	rctx, cancel := context.WithTimeout(ctx, layerBucketTimeout)
	defer cancel()
	data, gen, err = b.ReadMaxStrict(rctx, config.ReposKey, config.ReposMaxBytes)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return nil, 0, false, nil
	case err != nil:
		return nil, 0, false, err
	}
	return data, gen, true, nil
}

// Check reports where the project layer and its local file stand. A bucket it
// cannot read is a skip with the reason, never a failed run — and one that
// leaves the step this stage was run for owed, because nothing was decided
// (Undone).
func (s *layerStage) Check(ctx context.Context) (initflow.Status, error) {
	p, err := s.plan(ctx)
	if err != nil {
		return initflow.Status{}, err
	}
	st := s.check(p)
	st.Detail = p.withCopies(st, st.Detail)
	if len(p.staleCopies) > 0 {
		st.State = initflow.Todo
	}
	return st, nil
}

func (s *layerStage) check(p *layerPlan) initflow.Status {
	switch {
	case p.skip != "":
		return initflow.Status{State: initflow.Skipped, Detail: p.skip, Undone: p.skipUndone, Idle: p.skipIdle}
	case p.rigor != nil && p.pubSkip != "":
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("the wizard's rigor answer (%s) is written into %s: this run writes it and leaves the project layer unpublished, because %s. The next step for the unpublished layer is %s", p.rigor.mode, p.path, p.pubSkip, selfCommand()+" update")}
	case p.rigor != nil:
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("the wizard's rigor answer (%s) is written into %s: this run writes it and publishes the project layer, after your confirmation", p.rigor.mode, p.path)}
	case p.effort != nil && p.pubSkip != "":
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("the layer's level efforts move into the local config's crafts: this run writes %s and leaves the project layer unpublished, because %s", p.path, p.pubSkip)}
	case p.effort != nil && p.publish:
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("the layer's level efforts move into the local config's crafts: this run writes %s and publishes the project layer, after your confirmation", p.path)}
	case p.effort != nil && p.recordGen:
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("the layer's level efforts move into the local config's crafts: this run writes %s", p.path)}
	case p.shell:
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("there is no local layer file at %s and this project has published no layer: this run writes the minimal one (version, project, gcp_project)", p.path)}
	case p.renameSeed:
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("there is no local layer file at %s: this run seeds it from the published project layer (generation %d) and publishes its new key names", p.path, p.gen)}
	case p.seed:
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("there is no local layer file at %s: this run seeds it from the published project layer (generation %d)", p.path, p.gen)}
	case p.stale != nil:
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("the published project layer is not the generation this machine's layer file was written from (%s): this run re-seeds the file, after your confirmation", p.stale.text())}
	case p.publish:
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("the local layer file %s is unpublished: this run publishes it, after your confirmation", p.path)}
	case p.recordGen:
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("this machine's config records %s as the generation its layer file was written from: this run records %d", generationText(p.recorded), p.gen)}
	}
	return initflow.Status{State: initflow.Done, Detail: fmt.Sprintf("the local layer file %s is the published project layer (generation %d)", p.path, p.gen)}
}

// Plan is what the run says it is about to do, and it prints the three-way
// state of D854's refusal before asking: the confirmation for a re-seed is made
// against both files, and one the operator cannot see is one they cannot judge.
func (s *layerStage) Plan(ctx context.Context, env initflow.Env) (initflow.Plan, error) {
	p, err := s.plan(ctx)
	if err != nil {
		return initflow.Plan{}, err
	}
	if p.skip != "" {
		return initflow.Plan{NothingToDo: true, Detail: p.skip}, nil
	}
	if p.stale != nil && (env.Interactive || env.Yes) {
		p.printReseedState(s.e.r.w)
	}
	return initflow.Plan{Detail: p.withCopies(s.check(p), p.planDetail())}, nil
}

// planDetail is what the stage says it is about to do, in the wording that fits
// this run's plan.
func (p *layerPlan) planDetail() string {
	switch {
	case p.rigor != nil && p.pubSkip != "":
		return fmt.Sprintf("write the wizard's rigor answer (%s) into %s and leave the project layer unpublished (%s)", p.rigor.mode, p.path, p.pubSkip)
	case p.rigor != nil:
		return fmt.Sprintf("write the wizard's rigor answer (%s) into %s and publish the project layer, after your confirmation", p.rigor.mode, p.path)
	case p.effort != nil && p.pubSkip != "":
		return fmt.Sprintf("move the layer's level efforts into the local config's crafts and leave the project layer unpublished (%s)", p.pubSkip)
	case p.effort != nil && p.publish:
		return "move the layer's level efforts into the local config's crafts and publish the project layer, after your confirmation"
	case p.effort != nil && p.recordGen:
		return "move the layer's level efforts into the local config's crafts"
	case p.shell:
		return fmt.Sprintf("write the minimal local layer file at %s (version, project, gcp_project): it is a new file, so nothing is asked", p.path)
	case p.renameSeed:
		return fmt.Sprintf("seed %s from the published project layer (generation %d) and publish its new key names", p.path, p.gen)
	case p.seed:
		return fmt.Sprintf("seed %s from the published project layer (generation %d), after your confirmation", p.path, p.gen)
	case p.stale != nil:
		return fmt.Sprintf("re-seed %s from the published project layer, after your confirmation", p.path)
	case p.publish:
		return fmt.Sprintf("publish the project layer from %s, after your confirmation", p.path)
	case p.recordGen:
		return fmt.Sprintf("record the published project layer's generation (%d) in %s", p.gen, p.configPath)
	}
	return fmt.Sprintf("the local layer file is the published project layer (generation %d)", p.gen)
}

// Apply is the write. A coding agent's session reaches it only for the shell
// and the generation record (the file already is the published layer, so all
// that is written is this machine's own config): every other step of this
// stage can publish the object every repository of the project resolves
// against, and that is a cloud write like any other, while the shell is this
// machine's own file — the landing pad a project-layer write needs, with
// nothing published — and it is the file `fugaro models use` sends the session
// to `fugaro update` to find. A move of the level efforts is neither.
func (s *layerStage) Apply(ctx context.Context, env initflow.Env) (initflow.Outcome, error) {
	out, err := s.apply(ctx, env)
	if err != nil || s.p == nil || len(s.p.staleCopies) == 0 || s.published {
		return out, err
	}
	return s.writeStaleCopies(ctx, out)
}

// writeStaleCopies writes the published object to the copies that are not it. A
// copy that fails is a warning and not the stage's failure: no image build this
// update starts reads a copy (gcp.CatalogBuildRequest leaves the render step
// out), and one copy must not hold back the rest. Every update tries it again.
func (s *layerStage) writeStaleCopies(ctx context.Context, out initflow.Outcome) (initflow.Outcome, error) {
	b, err := openRecordBucket(ctx, s.p.url)
	if err != nil {
		return out, remote(fmt.Errorf("opening %s to write the repositories' copies: %w", s.p.url, err))
	}
	defer b.Close()
	say := func(line string) {
		out.Detail = strings.TrimPrefix(out.Detail+"; "+line, "; ")
		out.Summary = strings.TrimPrefix(out.Summary+"; "+line, "; ")
	}
	if _, gen, err := b.ReadMaxStrict(ctx, config.ReposKey, config.ReposMaxBytes); err == nil && gen != s.p.gen {
		say("left the copies to the publish that landed since")
		return out, nil
	}
	lc := *s.p.lc
	lc.Repos = s.p.staleCopies
	failed, _ := fanOutLayerSplit(ctx, nil, s.e.r.w, nil, &cloudEnv{lc: &lc, bucket: b}, &config.ProjectRepos{Raw: s.p.published}, s.p.gen)
	if wrote := len(lc.Repos) - failed; wrote > 0 {
		out.Changed = true
		say(fmt.Sprintf("wrote %d %s of the repo settings again", wrote, plural(wrote, "repository's copy", "repositories' copies")))
	}
	if failed > 0 {
		out.Warned = true
		say(fmt.Sprintf("%d %s of the repo settings not written: the cause is above", failed, plural(failed, "repository's copy", "repositories' copies")))
	}
	return out, nil
}

func (s *layerStage) apply(ctx context.Context, env initflow.Env) (initflow.Outcome, error) {
	marker := agentMarker(os.Getenv, s.e.r.stdinTerminal())
	p, err := s.plan(ctx)
	if err != nil {
		return initflow.Outcome{}, err
	}
	if marker != "" && !p.shell && !(p.recordGen && p.effort == nil) {
		return initflow.Outcome{}, &initflow.AgentError{Marker: marker}
	}
	if p.effort != nil && p.skip == "" && p.rigor == nil && (p.publish || p.recordGen || p.pubSkip != "") {
		if err := s.writeEffort(p); err != nil {
			return initflow.Outcome{}, err
		}
		if p.pubSkip != "" {
			fmt.Fprintf(s.e.r.w, "%s; %s is written and left unpublished: run %s to publish it\n", p.pubSkip, p.path, selfCommand()+" update")
			return initflow.Outcome{Changed: true, Detail: fmt.Sprintf("moved the layer's level efforts into the local config; %s is left unpublished", p.path)}, nil
		}
	}
	switch {
	case p.skip != "":
		return initflow.Outcome{Detail: p.skip}, nil
	case p.rigor != nil:
		// The answer is written first and the object published after it, which
		// is the order the two writes have to be in: the file is this machine's
		// own and the publish is the cloud step the confirmation belongs to.
		// A run whose confirmation is not given therefore leaves the answer
		// written and the file UNPUBLISHED — the state `fugaro config repos`
		// and `fugaro doctor` report, whose one documented next step is
		// `fugaro update` — rather than a file nobody can publish.
		if err := s.writeRigor(env, p); err != nil {
			return initflow.Outcome{}, err
		}
		// The hand-off is over once the layer file carries the mode: what is
		// left of it in the config would write this answer again over the
		// owner's later `fugaro rigor set` (clearRigorPending).
		if err := s.clearRigorPending(p); err != nil {
			return initflow.Outcome{}, err
		}
		if p.pubSkip != "" {
			fmt.Fprintf(s.e.r.w, "%s; %s is written and left unpublished: run %s to publish it\n", p.pubSkip, p.path, selfCommand()+" update")
			return initflow.Outcome{Changed: true, Detail: fmt.Sprintf("wrote the wizard's rigor answer (%s) into %s, which is left unpublished", p.rigor.mode, p.path)}, nil
		}
		return s.publish(ctx, env, p)
	case p.shell:
		return s.writeShell(p)
	case p.renameSeed:
		out, err := s.seed(env, p)
		if err != nil {
			return out, err
		}
		l, ok := p.renamedPublished()
		if !ok {
			return out, nil
		}
		// From here the plan is the ordinary publish of the file just seeded.
		p.local, p.l, p.exists, p.seed, p.renameSeed, p.publish = l.Raw, l, true, false, false, true
		pub, err := s.publish(ctx, env, p)
		pub.Changed = true
		return pub, err
	case p.seed:
		return s.seed(env, p)
	case p.stale != nil:
		return s.reseed(env, p)
	case p.publish:
		return s.publish(ctx, env, p)
	case p.recordGen:
		if err := layerGenerationRecord(s.e.r.w, p.configPath, p.lc, p.gen); err != nil {
			return initflow.Outcome{}, err
		}
		return initflow.Outcome{Changed: true, Detail: fmt.Sprintf("recorded the published project layer's generation (%d) in %s", p.gen, p.configPath), Summary: "recorded the layer generation"}, nil
	}
	return initflow.Outcome{Detail: fmt.Sprintf("the local layer file is the published project layer (generation %d)", p.gen)}, nil
}

// writeEffortCrafts is a seam for the test that fails the write.
var writeEffortCrafts = writeCraftEfforts

// writeEffort writes the layer's level efforts into the local config, then the
// layer without them: a write that fails leaves them in the file for the next
// run. The layer file it replaces is backed up first; the publish that follows
// is the stage's ordinary one, confirmed as any other.
func (s *layerStage) writeEffort(p *layerPlan) error {
	if err := writeEffortCrafts(p.configPath, p.lc, p.effort.m.set); err != nil {
		return err
	}
	if p.effort.writeBase {
		if err := os.MkdirAll(filepath.Dir(p.path), 0o700); err != nil {
			return userErr("creating %s: %v", p.path, err)
		}
	} else if backup, err := backupFile(p.path, p.effort.base, time.Now()); err != nil {
		return userErr("backing up %s before moving its level efforts: %v", p.path, err)
	} else {
		p.effort.m.lines = append(p.effort.m.lines, fmt.Sprintf("moved the level efforts out of %s; backup: %s", filepath.Base(p.path), filepath.Base(backup)))
	}
	if err := writeFileAtomic(p.path, p.local); err != nil {
		return userErr("moving the level efforts out of %s: %v", p.path, err)
	}
	if p.effort.writeBase {
		if err := layerGenerationRecord(s.e.r.w, p.configPath, p.lc, p.gen); err != nil {
			return err
		}
	}
	for _, line := range p.effort.m.lines {
		fmt.Fprintln(s.e.r.w, line)
	}
	return nil
}

// writeRigor writes the wizard's rigor answer into the local layer file (task W
// of docs/rigor-command/implementation-plan.md; D900) through the one settings
// write path (internal/cli/settings_write.go) — the helper `fugaro rigor set`
// calls — so the diff, the coding-agent refusal, the backup and the atomic
// write are one implementation for the two doors to the same key.
//
// What it brings of its own is the one thing the helper cannot know: a file
// that is not there yet is created first, with the document the edit is built
// from (the three anchor keys, or the published object this machine has no file
// for), because the helper compares and swaps against a file it re-reads
// (rigorCreateLayerFile creates the same shell for the same reason). A file
// this run REPLACES a value in is not created: the diff the helper prints above
// the write shows the value that was there beside the one that replaces it, so
// a teammate's mode is never overwritten unseen.
func (s *layerStage) writeRigor(env initflow.Env, p *layerPlan) error {
	r := s.e.r
	if p.rigor.writeBase {
		if err := os.MkdirAll(filepath.Dir(p.path), 0o700); err != nil {
			return userErr("creating %s: %v", p.path, err)
		}
		if err := writeFileAtomic(p.path, p.rigor.base); err != nil {
			return userErr("creating %s: %v", p.path, err)
		}
		if p.pubExists {
			if err := layerGenerationRecord(r.w, p.configPath, p.lc, p.gen); err != nil {
				return err
			}
		}
	}
	return r.asking(func() error {
		return applySettingsEdit(r.cmd, p.lc, settingsEdit{
			Path: p.path,
			Old:  p.rigor.base,
			New:  p.rigor.next,
			What: fmt.Sprintf("this writes the wizard's rigor answer (%s) into %s, the project layer this run publishes: it is the mode every run of project %s resolves against where nothing narrower sets one", p.rigor.mode, p.path, pluginwire.Printable(p.lc.Name)),
			Kind: settingsDocLayer,
			// The command the coding-agent refusal names: the same change, from the
			// door that makes it outside a setup run.
			Command: "fugaro rigor set " + string(p.rigor.mode),
			Yes:     env.Yes,
			Ask:     r.asksBack(),
		})
	})
}

// clearRigorPending takes the wizard's rigor answer out of the local project
// config once the layer file carries it (task W of
// docs/rigor-command/implementation-plan.md; D900). The key is a hand-off
// between the two stages, and a value left behind is not harmless: the next
// converge would read it, write that mode into the layer file again, and
// publish it — over the owner's `fugaro rigor set` in between.
//
// It is the in-place edit layerGenerationRecord makes, and for its reason: the
// config is a file a person edits by hand, so the key is removed from the text
// (yamledit) with the file backed up and written atomically, and every other
// byte, comment and order is left as it is. A run whose config carries no
// answer — every run that was asked nothing, and every run after the one that
// wrote it — has nothing to clear.
func (s *layerStage) clearRigorPending(p *layerPlan) error {
	if p.lc == nil || p.lc.RigorPending == "" || p.configPath == "" {
		return nil
	}
	backup, err := cutConfigKey(p.configPath, "rigor_pending", "the wizard's rigor answer")
	if err != nil {
		return err
	}
	if backup == "" {
		p.lc.RigorPending = ""
		return nil
	}
	fmt.Fprintf(s.e.r.w, "cleared the wizard's rigor answer from %s: the project layer carries the mode now (backup at %s)\n", p.configPath, backup)
	p.lc.RigorPending = ""
	return nil
}

// cutConfigKey takes one key out of the local config, backed up first; an empty
// backup means the key was not there.
func cutConfigKey(path, key, what string) (backup string, err error) {
	old, err := localcfg.ReadConfigFile(path)
	if err != nil {
		return "", userErr("clearing %s from %s: %v", what, path, err)
	}
	out, err := cutKey(old, []string{key})
	if err != nil {
		return "", userErr("clearing %s from %s: %v", what, path, err)
	}
	if !yamledit.Changed(old, out) {
		return "", nil
	}
	if backup, err = backupConfigFile(path, time.Now()); err != nil {
		return "", userErr("backing up %s before clearing %s: %v", path, what, err)
	}
	if err := localcfg.WriteConfigFile(path, out); err != nil {
		return "", userErr("clearing %s from %s: %v", what, path, err)
	}
	return backup, nil
}

// writeShell writes the minimal local layer file (version, project,
// gcp_project) for a project that has published no layer: it is the file
// `fugaro models use --layer project` writes into and `fugaro rigor set` edits,
// and `fugaro update` is the one command that creates it — an installation
// whose project has published no layer otherwise ends the upgrade with no file
// at all, and a project-layer write refuses naming a command that would seed
// nothing. The file is left unpublished: it carries nothing the owner wrote, so
// publishing it would put an empty layer in front of every repository of the
// project, and the owner's first edit is what `fugaro update` publishes.
//
// Nothing is confirmed. The file is new: there is no document of the owner's to
// replace and no secret in it, and the confirmation the stage's other three
// writes ask is only ever answered by being at a terminal — so asking it here
// would leave the update that creates the file unfinished in an agent's
// session, and `models use` sends that session to this very command. The note
// stands where the confirmation would have.
func (s *layerStage) writeShell(p *layerPlan) (initflow.Outcome, error) {
	w := s.e.r.w
	fmt.Fprintf(w, "note: %s\n", layerShellWhat)
	// A generation left from a deleted layer would make this placeholder read as
	// the owner's document, and publish it over the layer once restored. Cleared
	// first, so a run killed here leaves no record beside a shell.
	if p.lc.LayerGeneration != "" && p.configPath != "" {
		if _, err := cutConfigKey(p.configPath, "layer_generation", "the old layer generation"); err != nil {
			return initflow.Outcome{}, err
		}
		p.lc.LayerGeneration = ""
	}
	if err := os.MkdirAll(filepath.Dir(p.path), 0o700); err != nil {
		return initflow.Outcome{}, userErr("creating %s: %v", p.path, err)
	}
	if err := writeFileAtomic(p.path, layerRigorShell(p.lc)); err != nil {
		return initflow.Outcome{}, userErr("creating %s: %v", p.path, err)
	}
	fmt.Fprintf(w, "wrote the minimal local layer file %s: this project has published no layer, so edit it and run %s to publish it\n", p.path, selfCommand()+" update")
	return initflow.Outcome{Changed: true, Detail: fmt.Sprintf("wrote the minimal local layer file %s", p.path), Summary: "wrote the minimal layer file"}, nil
}

// isLayerShell reports whether data is exactly the minimal layer file
// writeShell leaves: the layer format's three anchor keys and nothing else
// (layerRigorShell). Such a file is not the owner's document — its whole
// purpose is that a project-layer write has a file to land in — so a reader
// that finds one treats it as no file of the owner's, unless it records the
// generation published now (layerShellFromPublished).
func isLayerShell(lc *localcfg.Config, data []byte) bool {
	return bytes.Equal(data, layerRigorShell(lc))
}

// layerShellFromPublished reports whether data is the owner's document cut to
// the anchors rather than the placeholder writeShell leaves. Both are the same
// three keys, so the record tells them apart — and only by the generation
// published now: a record that reads is not the answer, because the runs bucket
// is versioned and `fugaro/` is never emptied, so a deleted layer's generation
// answers for ever (bucket.tf).
//
// The file these bytes came from is the object published now when the record is
// its generation: the owner cut the file to the anchors by hand, or the engine
// move cut `defaults` out of it and took that generation with the cut. Its
// removals are published, merged against the published layer, never seeded over.
//
// The placeholder writeShell leaves records no generation — a project that
// published no layer is the only one it is written for — and the one an earlier
// release left beside a layer it then lost records a generation that is not the
// published one (#7146). Both are the placeholder: the published layer seeds
// over them, and publishing what they hold would replace the layer's every key
// with three.
func layerShellFromPublished(lc *localcfg.Config, data []byte, pubExists bool, gen int64) bool {
	if lc == nil || !pubExists || lc.LayerGeneration == "" || !isLayerShell(lc, data) {
		return false
	}
	recorded, err := strconv.ParseInt(lc.LayerGeneration, 10, 64)
	return err == nil && recorded == gen
}

// seed writes the published object's bytes to the local layer file, which is
// what makes the file usable on an installation that has never had one. It
// writes only this machine's file: the object is left exactly as it is.
func (s *layerStage) seed(env initflow.Env, p *layerPlan) (initflow.Outcome, error) {
	w := s.e.r.w
	if err := s.e.r.asking(func() error { return s.confirmWrite(p.lc, env, layerSeedWhat) }); err != nil {
		return initflow.Outcome{}, err
	}
	if err := os.MkdirAll(filepath.Dir(p.path), 0o700); err != nil {
		return initflow.Outcome{}, userErr("seeding %s: %v", p.path, err)
	}
	if err := writeFileAtomic(p.path, currentRepos(p.published)); err != nil {
		return initflow.Outcome{}, userErr("seeding %s: %v", p.path, err)
	}
	if err := layerGenerationRecord(w, p.configPath, p.lc, p.gen); err != nil {
		return initflow.Outcome{Changed: true, Detail: fmt.Sprintf("seeded %s from the published project layer", p.path)}, err
	}
	fmt.Fprintf(w, "seeded %s from the published project layer (generation %d, sha256 %s): edit it and run %s to publish it\n",
		p.path, p.gen, config.LayerSum(p.published), selfCommand()+" update")
	return initflow.Outcome{Changed: true, Detail: fmt.Sprintf("seeded %s from the published project layer (generation %d)", p.path, p.gen), Summary: "seeded the layer file"}, nil
}

// publish writes the local layer file to the canonical object, against the read
// this run took (so a publisher that landed in between is refused, not
// overwritten), and fans the object out to every repository of the installation
// the way the explicit door does.
//
// The confirmation is asked inside publishRepos, between the diff it prints and
// the write it makes: the owner reads what the publish replaces before agreeing
// to it, and a publish agreed to blind is one the owner never read. That note
// and the diff above it are the whole of what answers for the write now that no
// name is typed (T7, docs/no-prompt-policy; the policy stage's own shape,
// m.print before policyMigrationConfirm). publishRepos's own executable-key gate
// still withholds the write afterwards, with the banner that names the keys.
func (s *layerStage) publish(ctx context.Context, env initflow.Env, p *layerPlan) (initflow.Outcome, error) {
	// The run's writer keeps its own copy in the log: a second one would
	// log every line of the publish twice.
	w := s.e.r.w
	// The layer is every repository's base, so a session nobody is at does not
	// publish it (D4846). A nonInteractive or JSON run (`apply`, the publish
	// after `settings set`) still does.
	if initflow.NobodyIsAtTheSession(restoreAsk(s.e.r.conditions(), s.e.r.asksBack())) {
		p.publish = false
		fmt.Fprintf(w, "warning: the project layer is left unpublished: that needs a terminal; run %s update at a terminal\n", selfCommand())
		return initflow.Outcome{Changed: p.rigor != nil || p.effort != nil, Detail: "left the project layer unpublished: it needs a terminal"}, nil
	}
	// The role config publish asks (#5784). A refusal skips only the publish,
	// with no error, so the rest of update still runs; Verify then checks the
	// local file alone.
	if err := settingsAccessGate(ctx, p.lc, "publishing the project layer"); err != nil {
		p.publish = false
		cause := oneLineCLI(strings.TrimPrefix(err.Error(), "nothing was written: "))
		fmt.Fprintf(w, "warning: the project layer is left unpublished: %s; an admin runs fugaro config publish\n", cause)
		return initflow.Outcome{Changed: p.rigor != nil || p.effort != nil, Detail: "left the project layer unpublished: " + cause}, nil
	}
	b, err := openRecordBucket(ctx, p.url)
	if err != nil {
		return initflow.Outcome{}, remote(fmt.Errorf("opening %s to publish the project layer: %w", p.url, err))
	}
	defer b.Close()
	at := &layerAt{old: p.published, gen: p.gen, exists: p.pubExists}
	rec := layerRecord{path: p.configPath, lc: p.lc, file: p.path, resolve: s.e.r.o.layerMerge, env: s.e.r.o.approvedEnv}
	confirm := func() error { return s.e.r.asking(func() error { return s.confirmWrite(p.lc, env, layerPublishWhat) }) }
	// After a write the screen keeps what a person must act on (the banner, a
	// conflict, a failed copy) and the log the rest; a run with no log keeps
	// every line on the screen. The publish sends the whole local layer file,
	// so its diff stays on the screen when it is a first publish or more than
	// what was just written: that diff is the only place an unpublished hand
	// edit shows.
	screen, log, fanLog := w, w, io.Writer(nil)
	logOnly := s.e.r.o.afterWrite && s.e.r.repLog != nil
	if logOnly {
		screen, log, fanLog = s.e.r.w, s.e.r.repLog, s.e.r.repLog
	}
	pubLog := log
	if logOnly && !layerDiffersOnlyAt(p.published, p.l.Raw, s.e.r.o.afterWriteKey) && !layerDiffersOnlyInEnv(p.published, p.l.Raw, s.e.r.o.approvedEnv) {
		pubLog = screen
	}
	gen, err := publishLayerSplit(ctx, screen, pubLog, b, p.l, false, at, rec, confirm)
	if errors.Is(err, errExecutableRefused) {
		if s.publishRename(ctx, b, p, screen, log, fanLog, confirm) {
			return initflow.Outcome{}, userErr("your changes are not published: review the executable changes above, then run %s config publish --executable-changes", selfCommand())
		}
		return initflow.Outcome{}, userErr("nothing was published: review the executable changes above, then run %s config publish --executable-changes", selfCommand())
	}
	if err != nil {
		if s.e.r.o.afterWrite && errors.Is(err, errLayerWritten) {
			// Published, and no copy was tried.
			return initflow.Outcome{}, s.copiesLeft(err, 1, 0)
		}
		return initflow.Outcome{}, err
	}
	// A merge wrote the layer back into the file: what Verify reads back is it.
	p.local = p.l.Raw
	s.e.r.pin.layerForward(gen, p.l.Raw)
	// The object write has landed: what is left is the fan-out, and a record
	// claims the document every repository of the project resolves against.
	s.published = true
	fmt.Fprintf(log, "published the project layer of %s (generation %d, sha256 %s) from %s\n", p.lc.Name, gen, p.l.SHA256, p.path)
	// The fan-out needs the project's repositories and the bucket this run
	// already holds: opening a backend it never calls would make the layer
	// depend on the compute platform being reachable, which the run's own
	// stages answer for.
	//
	// The reporter is nil: this stage's own step is the stage, and its fan-out's
	// lines are the stage's own output — one line per repository through the
	// run's writer, exactly as they were before the step-printing tasks reached
	// the door (fanOutLayer, config_publish.go).
	failed, skipped := fanOutLayerSplit(ctx, nil, screen, fanLog, &cloudEnv{lc: p.lc, bucket: b}, p.l, gen)
	if logOnly {
		out, err := layerPublishedAfterWrite(p, gen, failed)
		return out, s.copiesLeft(err, failed, skipped)
	}
	if failed > 0 {
		return initflow.Outcome{Changed: true, Detail: fmt.Sprintf("published the project layer (generation %d)", gen)},
			s.copiesLeft(remote(fmt.Errorf("the project layer is published, but %d repository copy(ies) failed (listed above)", failed)), failed, skipped)
	}
	return initflow.Outcome{Changed: true, Detail: fmt.Sprintf("published the project layer from %s (generation %d)", p.path, gen),
		Summary: fmt.Sprintf("published the project layer (generation %d)", gen)}, nil
}

// copiesLeft is err, nil or the publish's own about the copies it left, with the
// way out: the command that called has nothing left to write, so a rerun of it,
// the loop's own fix, would write no copy.
func (s *layerStage) copiesLeft(err error, failed, skipped int) error {
	if err == nil {
		return nil
	}
	again := selfCommand() + " update"
	if s.e.r.o.afterWrite {
		again = "`" + selfCommand() + " config publish`"
		s.e.r.copiesOwed = copiesFix(failed, skipped, again)
	}
	return &initflow.StageError{Err: err, Fix: copiesFix(failed, skipped, again)}
}

// publishRename publishes the published layer with only its key names changed,
// where this machine's executable change was refused: the command that refusal names
// refuses old names in the bucket, and so would send the person back here. The
// executable gate judges it as any publish, and nothing of this machine's goes
// with it: no merge, and no generation recorded for a file it did not come from.
func (s *layerStage) publishRename(ctx context.Context, b *blobx.Bucket, p *layerPlan, screen, log, fanLog io.Writer, confirm func() error) bool {
	if !config.ReadsOldNames() || !p.pubExists || !onOldNames(p.published) {
		return false
	}
	l, ok := p.renamedPublished()
	if !ok {
		return false
	}
	unrecorded := *p.lc
	unrecorded.LayerGeneration = ""
	gen, err := publishLayerSplit(ctx, screen, log, b, l, false, &layerAt{old: p.published, gen: p.gen, exists: true}, layerRecord{lc: &unrecorded}, confirm)
	if err != nil {
		fmt.Fprintf(screen, "warning: the published repo settings keep their old key names: %s\n", oneLineCLI(err.Error()))
		return false
	}
	s.e.r.pin.layerForward(gen, l.Raw)
	fmt.Fprintln(screen, "published the new key names in the repo settings, and nothing else")
	fanOutLayerSplit(ctx, nil, screen, fanLog, &cloudEnv{lc: p.lc, bucket: b}, l, gen)
	return true
}

// layerDiffersOnlyAt is whether the one leaf that differs between the published
// layer and the one about to be published is the layer key the write set, and
// that leaf is a scalar: a block or a list a write names can hide a hand edit
// inside it. An empty key, one that names no single path, or a document
// that does not parse says no, so the diff stays on the screen.
func layerDiffersOnlyAt(published, next []byte, key string) bool {
	path, ok := strings.CutPrefix(key, "layer.")
	if !ok || path == "" || strings.Contains(path, "*") {
		return false
	}
	a, okA := settingsLeaves(published)
	b, okB := settingsLeaves(next)
	if !okA || !okB {
		return false
	}
	at := settingsLeafKey(strings.Split(path, "."))
	for k, v := range a {
		if w, ok := b[k]; (!ok || !reflect.DeepEqual(v, w)) && k != at {
			return false
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok && k != at {
			return false
		}
	}
	// A list or a block is more than the one value the person typed.
	_, la := a[at].([]any)
	_, lb := b[at].([]any)
	return !la && !lb
}

// layerDiffersOnlyInEnv is whether the two layers are one once the approved
// plain values are out of both. A document that does not parse, or a template
// only one of them has, says no. A hand-written YAML comment sets nothing, so it
// is no difference here, nor in layerDiffersOnlyAt: it goes out unshown.
func layerDiffersOnlyInEnv(published, next []byte, approved []envApproval) bool {
	var a, b map[string]any
	if len(approved) == 0 || yaml.Unmarshal(published, &a) != nil || yaml.Unmarshal(next, &b) != nil || a == nil || b == nil {
		return false
	}
	for _, tree := range []map[string]any{a, b} {
		for _, v := range approved {
			at := tree
			if v.Template != "" {
				templates, _ := tree["templates"].(map[string]any)
				t, there := templates[v.Template]
				if !there {
					return false
				}
				if t == nil {
					t = map[string]any{}
					templates[v.Template] = t
				}
				at, _ = t.(map[string]any)
			}
			env, isMap := at["env"].(map[string]any)
			delete(env, v.Name)
			if held, there := at["env"]; there && len(env) == 0 && (isMap || held == nil) {
				delete(at, "env")
			}
		}
	}
	return reflect.DeepEqual(a, b)
}

// layerPublishedAfterWrite is the stage's answer to a write that published:
// who reads the layer and, for a failed copy, how many.
func layerPublishedAfterWrite(p *layerPlan, gen int64, failed int) (initflow.Outcome, error) {
	summary := "published"
	if clause := readersClause(len(p.lc.Repos) - failed); clause != "" {
		summary += clause + " at their next run"
	}
	out := initflow.Outcome{Changed: true, Detail: fmt.Sprintf("published the project layer from %s (generation %d)", p.path, gen), Summary: summary}
	if failed == 0 {
		return out, nil
	}
	return out, remote(fmt.Errorf("the project layer is published, but %d %s failed; see the log",
		failed, plural(failed, "copy", "copies")))
}

// printReseedState is D854's three-way state: the file this machine has, the
// generation it was written from, and the object published now — the owner
// decides which of the two files to keep, and neither is a figure they hold.
func (p *layerPlan) printReseedState(w interface{ Write([]byte) (int, error) }) {
	fmt.Fprintf(w, "the published project layer is not the generation this machine's layer file was written from, so publishing from here would replace the published object with a file this machine cannot account for: %s\n", p.stale.text())
	fmt.Fprintf(w, "  this machine's layer file %s (sha256 %s)\n", p.path, config.LayerSum(p.local))
	fmt.Fprintf(w, "  the published project layer (generation %d, sha256 %s)\n", p.gen, config.LayerSum(p.published))
	fmt.Fprintf(w, "  re-seeding writes the published object's bytes into %s instead (the file is backed up first); publishing stays yours to do afterwards\n", p.path)
}

// reseed is D854's remedy: the operator reads the three-way state and, on
// confirming it, gets this machine's layer file written from the published
// object — backed up first — instead of the object being overwritten with what
// the older file says.
func (s *layerStage) reseed(env initflow.Env, p *layerPlan) (initflow.Outcome, error) {
	out := s.e.r.w
	p.printReseedState(out)
	if err := s.e.r.asking(func() error { return s.confirmWrite(p.lc, env, layerReseedWhat) }); err != nil {
		return initflow.Outcome{}, err
	}
	backup, err := backupFile(p.path, p.local, time.Now())
	if err != nil {
		return initflow.Outcome{}, userErr("backing up %s before re-seeding it: %v", p.path, err)
	}
	if err := writeFileAtomic(p.path, currentRepos(p.published)); err != nil {
		return initflow.Outcome{}, userErr("re-seeding %s: %v", p.path, err)
	}
	if err := layerGenerationRecord(out, p.configPath, p.lc, p.gen); err != nil {
		return initflow.Outcome{Changed: true, Detail: fmt.Sprintf("re-seeded %s from the published project layer", p.path)}, err
	}
	fmt.Fprintf(out, "re-seeded %s from the published project layer (generation %d, sha256 %s); the file this run replaced is at %s\n",
		p.path, p.gen, config.LayerSum(p.published), backup)
	return initflow.Outcome{Changed: true, Detail: fmt.Sprintf("re-seeded %s from the published project layer (generation %d)", p.path, p.gen), Summary: "re-seeded the layer file"}, nil
}

// Verify reads back what this run wrote: the object for a publish, the file for
// a seed or a re-seed, and the record for a run whose only write was the record.
// A write that claims bytes it did not land is a layer this Fugaro would keep
// publishing on every run, and a record that did not land is the same file
// reported as a local edit on every door that reads it.
func (s *layerStage) Verify(ctx context.Context) error {
	p, err := s.plan(ctx)
	if err != nil || p == nil {
		return err
	}
	switch {
	case p.skip != "":
		return nil
	case p.recordGen:
		// The plan's own recordGen is what Apply answered: the bytes already
		// agree, so the only write this run claimed is the record, and reading
		// the config back is the only way to see it landed (the layer file and
		// the object would say the same thing either way).
		data, err := localcfg.ReadConfigFile(p.configPath)
		if err != nil {
			return fmt.Errorf("the generation was recorded but %s cannot be read back: %w", p.configPath, err)
		}
		lc, err := localcfg.ParseJoined(data)
		if err != nil {
			return fmt.Errorf("the generation was recorded but %s no longer parses: %w", p.configPath, err)
		}
		if want := strconv.FormatInt(p.gen, 10); lc.LayerGeneration != want {
			return fmt.Errorf("%s records generation %s for its layer file, and this run recorded %s", p.configPath, generationText(lc.LayerGeneration), want)
		}
		return nil
	case p.seed, p.stale != nil:
		data, err := os.ReadFile(p.path)
		if err != nil {
			return fmt.Errorf("the local layer file was written but cannot be read back: %w", err)
		}
		if !bytes.Equal(data, currentRepos(p.published)) {
			return errors.New("the local layer file is not the published project layer it was written from")
		}
		return nil
	case p.effort != nil && !p.publish:
		data, err := os.ReadFile(p.path)
		if err != nil {
			return fmt.Errorf("the moved level efforts were written but %s cannot be read back: %w", p.path, err)
		}
		if !bytes.Equal(data, p.local) {
			return fmt.Errorf("%s is not the layer the level efforts were moved out of", p.path)
		}
		return nil
	case p.rigor != nil && !p.publish:
		// The bucket could not be read, so the only write this run claims is the
		// file: reading it back is the only way to see that it landed, and the
		// object is not this run's to look for.
		data, err := os.ReadFile(p.path)
		if err != nil {
			return fmt.Errorf("the wizard's rigor answer was written but %s cannot be read back: %w", p.path, err)
		}
		if !bytes.Equal(data, p.local) {
			return fmt.Errorf("%s is not the document the wizard's rigor answer was written into", p.path)
		}
		return nil
	case p.publish:
		data, _, exists, err := layerPublishedRead(ctx, p.lc, p.url)
		if err != nil {
			return err
		}
		if !exists {
			return errors.New("the published project layer is gone")
		}
		if !bytes.Equal(data, p.local) {
			return fmt.Errorf("the project layer was published but the object at %s is not the local layer file", config.ReposKey)
		}
	}
	return nil
}
