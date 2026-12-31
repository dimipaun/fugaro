package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

func newConfigPublishCmd() *cobra.Command {
	var (
		o          cloudOptions
		executable bool
		merge      mergeFlags
	)
	cmd := &cobra.Command{
		Use:   "publish [FILE]",
		Short: "Publish the repo settings: defaults and templates for every repository of the project (fugaro/project-repos.yaml in the runs bucket)",
		Long: "Publish the repo settings. FILE defaults to this project's one local repo settings file " +
			"(<config home>/fugaro/projects/<project>.repos.yaml), which is the file the owner " +
			"edits and the file fugaro update publishes: the argument is only for publishing a " +
			"layer kept somewhere else.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			resolve, err := merge.resolution()
			if err != nil {
				return userErr("nothing was published: %v", err)
			}
			if ctx, err = merge.context(ctx); err != nil {
				return err
			}
			cmd.SetContext(ctx)
			// A coding agent's session may publish (D3425): what stands in its
			// way is the fence at the door (D2217), the managed gate's judgement
			// of the document where the project is managed (D1012), and
			// --executable-changes, which stays the owner's word (D3455). The
			// marker is read first and a person's own run never consults the gate
			// at all: no mark is read, no client is built and no bucket is
			// touched for a publish at a terminal, which is what keeps that path
			// today's.
			marker := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin()))
			// The project header selectProject prints is held until the fence has
			// answered, because a session the fence refuses reads its refusal and
			// nothing else — the header would be a line no such run ever printed.
			var held *bytes.Buffer
			open := o
			if marker != "" {
				held = &bytes.Buffer{}
				open.stderr = func() io.Writer { return held }
			}
			var data []byte
			if len(args) == 1 {
				var err error
				if data, err = readReposFile(args[0]); err != nil {
					return userErr("nothing was published: %v", err)
				}
			}
			// The cloud is opened first, and the run's account follows it. The
			// layer file given on the command line is read above, and openCloud
			// makes this command's other two refusals — the credential leak
			// refuseHTTP2Debug refuses and the project selectProject refuses —
			// which are answered from the environment and this installation's
			// config and reach no API. A run any of them turns away is a run
			// that never began, so it files no log, not even an empty one,
			// which would be one of the fifty this name keeps (CL3's
			// pruneLogs).
			env, err := openCloud(ctx, open)
			if err != nil {
				return err
			}
			// The fence let the run through: the header — and the warning its own
			// failed read printed (D2218) — is released to stderr, once.
			if held != nil {
				_, _ = io.Copy(cmd.ErrOrStderr(), held)
			}
			defer env.Close()
			// The layer this publishes is what every repository of the project
			// resolves and what every run of it reads, so it is a project-level
			// surface: admin at project scope (F19), asked here, before this
			// run's log exists — a run this turns away never began.
			if err := settingsAccessGate(ctx, env.lc, "fugaro config publish"); err != nil {
				return err
			}
			// This run's account and its log (D1352): one line per unit of work
			// with the reporter's closing line last, and the full output of a
			// run that printed one kept beside it.
			rep, sink := reporterFor(cmd, "config-publish", nil)
			if sink != nil {
				defer func() { _ = sink.Close() }()
			}
			defer rep.Summary()
			var gate *managedGate
			if marker != "" {
				gate = configPublishGate(ctx, env, marker)
			}
			// --executable-changes is the owner's word (D3455), and this is
			// where a coding agent's session is refused it. Where the gate judged
			// the document its own rules refuse every executable change whatever
			// the flag says (configPublishRules), so the flag is never what
			// admits one there and this stays silent; where no gate proved
			// anything — the marks could not be read, and the fence went on with
			// its warning (D2218) — the flag is the only thing left that could,
			// so it is refused.
			if gate == nil {
				if err := configPublishAgentExecutable(marker, executable); err != nil {
					return err
				}
			}
			// The defaulted path is derived from the selected project, which
			// openCloud is what resolves: the file is named after the project
			// and lives beside its config (D830).
			file, perr := localcfg.ReposFile(os.Getenv, env.lc.Name)
			if perr != nil {
				return userErr("nothing was published: %v", perr)
			}
			if len(args) == 1 {
				file = args[0]
			} else if data, err = readReposFile(file); errors.Is(err, os.ErrNotExist) {
				// The defaulted path has no flag to correct: the remedy for a
				// missing local repo settings file is the command that seeds one. The
				// read is readReposFile's rather than a stat of its own, so a
				// symlink that points nowhere meets the refusal the update stage
				// gives that same file (a symlink is not a layer file this CLI
				// reads) instead of this "nothing is there" sentence, which would
				// send the owner to a command that refuses it too.
				return userErr("nothing was published: no repo settings file at %s; run fugaro update to seed it, or pass FILE", file)
			} else if err != nil {
				return userErr("nothing was published: %v", err)
			}
			// The generation is recorded only when the bytes published ARE the
			// local repo settings file's: a FILE kept somewhere else is not what this
			// machine will read back, and a record that claimed it was would
			// hide the difference D854's refusal exists to find.
			rec := layerRecord{}
			if local, lerr := localcfg.ReposFile(os.Getenv, env.lc.Name); lerr == nil && filepath.Clean(local) == filepath.Clean(file) {
				rec = layerRecord{path: policyConfigPath(env.lc), lc: env.lc, file: file, resolve: resolve}
			}
			if rec.lc != nil {
				// The next update takes these out of the file itself.
				data, _, _ = retiredKeysRemoved(data, config.InProject)
			}
			// at is the read the gate judged the layer document against, and the
			// write below is conditioned on THAT read (the same rule D1024 gives
			// the two mark reads, one step further out): a publisher that landed
			// between the two is refused as a conflict rather than measured
			// against a layer no rule of this gate saw.
			var at *layerAt
			if gate != nil {
				// The gate's own rules run over the bytes this command is about
				// to write, before anything else of the body: a document they
				// refuse is refused with the gate's sentence and its record,
				// whatever the rest of this command would have said about it.
				// The marker is the gate's own fact about the session
				// (managedGateFacts.AgentMarker), read by the same command that
				// read it, so the direction rules the gate applies and the
				// record's agent_marker are one value.
				var conv managedmode.Converge
				conv, at = configPublishConverge(ctx, env, data, rec.lc != nil, gate.facts.AgentMarker)
				m, aerr := gate.admit(ctx, conv)
				if aerr != nil {
					return aerr
				}
				// A step whose admission the gate kept reads the coding agent's
				// sentence for a session that proceeds; one the gate did not
				// admit — the project stopped being managed between the two
				// reads, which leaves the step the confirmation a project that
				// is not managed has — proceeds without it, exactly as a publish
				// the gate never judged does.
				if m.Removes() {
					fmt.Fprintln(cmd.OutOrStdout(), initflow.AgentProceeded(marker))
				}
				configPublishRace(ctx, env.bucket)
			}
			if note := projectLayerBucketNote(env.lc); note != "" {
				return userErr("nothing was published: %s", note)
			}
			if fakeEndpointsOnGS(env.lc, env.lc.BucketURL()) {
				return userErr("nothing was published: the project's storage endpoint is a fake")
			}
			l, ps := projectLayerProblems(data, env.lc)
			if len(ps) > 0 {
				return userErr("nothing was published: %s is invalid: %s", file, pluginwire.Printable(layerProblemsText(ps)))
			}
			// The layer is one step: the object's write and the generation
			// record beside it. Its line in flight is taken down around
			// publishRepos's own output (G1) — the diff and the
			// executable-change banner are what the operator reads, and the
			// refusal of a change says "shown above".
			step := rep.Step("layer")
			fail := func(err error) error {
				step.Failed(err, nil)
				return err
			}
			rep.Pause()
			gen, err := publishLayerSplit(ctx, cmd.ErrOrStderr(), rep.Log(), env.bucket, l, executable, at, rec, nil)
			rep.Resume()
			if err != nil {
				// A failure that came after the write means the step APPLIED
				// and only the record beside it failed: the admission is
				// recorded before the run reports that failure — an apply with
				// no trail is the state D1014 exists to end, and it is worst
				// exactly on the runs that end badly.
				if gate != nil && errors.Is(err, errLayerWritten) {
					if rerr := gate.recorded(ctx); rerr != nil {
						err = fmt.Errorf("%w: %w", err, rerr)
					}
				}
				return fail(err)
			}
			if gate != nil {
				// The record of the admission, after the write it is about and
				// before anything else: a step that applied and left no trail is
				// the state D1014 exists to end, so a record that cannot be
				// written fails this command rather than being a note beside it.
				if err := gate.recorded(ctx); err != nil {
					return fail(err)
				}
			}
			bucket := "fugaro-runs-" + env.lc.GCPProject
			_ = localcfg.SaveReposCache(os.Getenv, env.lc.Name, localcfg.SharedCacheEntry{GCPProject: env.lc.GCPProject, Bucket: bucket, Generation: gen, CheckedAt: time.Now(), YAML: string(l.Raw)})
			fmt.Fprintf(rep.Log(), "published the repo settings of %s to gs://%s/%s (generation %d, sha256 %s)\n", env.lc.Name, bucket, config.ReposKey, gen, l.SHA256)
			// A template secret and a plain env: are keys an older Fugaro does
			// not know: it refuses the whole layer and every launch that resolves
			// it until it is upgraded, the cost the policy node's own skew
			// warning names for its members (D4030). Said once, after the
			// write, as a claim about the layer that now is.
			if layerHoldsSecretsOrEnv(l) {
				rep.Pause()
				fmt.Fprintln(cmd.ErrOrStderr(), layerSecretsOrEnvSkew)
				rep.Resume()
			}
			// The layer's step ends after the fan-out so its line can say how
			// many repositories read the object; the object IS published
			// whatever the copies do, so a failed copy only lowers the count.
			failed, skipped := fanOutLayerSplit(ctx, rep, nil, rep.Log(), env, l, gen)
			step.DoneWhole("published the repo settings of " + env.lc.Name + readersClause(len(env.lc.Repos)-failed))
			if failed > 0 {
				return remote(fmt.Errorf("the repo settings is published, but %d repository copy(ies) failed (listed above); %s again", failed, copiesFix(failed, skipped, "fugaro config publish")))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&executable, "executable-changes", false, "allow a change to a template's commands or image steps, the project's preflight, or either's env (they run, or set what runs, in every repository they apply to); a coding agent's session is refused it")
	addMergeFlags(cmd, &merge)
	addCloudFlags(cmd, &o)
	return cmd
}

// readersClause is the tail of a publish's line: how many repositories hold the
// layer's copy. None says nothing rather than "0 repositories read it".
func readersClause(n int) string {
	switch {
	case n <= 0:
		return ""
	case n == 1:
		return ", 1 repository read it"
	}
	return fmt.Sprintf(", %d repositories read it", n)
}

// projectLayerProblems parses a layer's bytes and judges its model claims
// against the installation config, the whole route table — this is the one
// moment they can be judged: a run routes by its own repository's
// FUGARO_MODEL_PROVIDERS, so it cannot tell a provider this installation does
// not define from one this repository may not send code to
// (config.ClaimsOnRoutes drops both, deliberately). Publishing a claim nothing
// defines, or one colliding with another route's pattern (which would leave the
// gateway refusing to start), is refused before it reaches every repository of
// the project.
//
// The door that publishes a FILE and the update stage that publishes the one
// local repo settings file both answer "is this layer publishable" from here: a file
// refused by one and accepted by the other would be published by whichever the
// owner happened to run.
func projectLayerProblems(data []byte, lc *localcfg.Config) (*config.ProjectRepos, []config.Problem) {
	l, ps := config.ParseProjectRepos(data, config.ReposAnchor{Project: lc.Name, GCPProject: lc.GCPProject})
	if len(ps) > 0 {
		return l, ps
	}
	if ps := templateSecretProblems(l, lc); len(ps) > 0 {
		return l, ps
	}
	_, cps := config.ApplyClaudeClaims(lc.Providers, l.ClaudeModels)
	return l, cps
}

// codeNoSecretEntry is the Code of a template secret with no workflow_secrets
// entry: the config lacks something, and the settings file is not at fault.
const codeNoSecretEntry = "no_secret_entry"

// templateSecretProblems refuses a template secret whose name has no
// workflow_secrets entry in the owner's local config (R8). The entry is what
// admits the value to a repository, so a name without one reaches nothing: the
// declaration is refused here, where the layer is published, rather than left
// to fail at every launch of every repository that takes the template. The
// name's and the variable's own rules are the layer parse's
// (validateWorkflowSecrets, shared with a repository's file), so only the entry
// is judged here.
func templateSecretProblems(l *config.ProjectRepos, lc *localcfg.Config) []config.Problem {
	var ps []config.Problem
	for _, name := range slices.Sorted(maps.Keys(l.Templates)) {
		for i, s := range l.Templates[name].Secrets {
			if _, ok := lc.WorkflowSecrets[s.Name]; ok {
				continue
			}
			ps = append(ps, config.Problem{
				Path:    fmt.Sprintf("templates.%s.secrets[%d].name", name, i),
				Message: fmt.Sprintf("add workflow_secrets.%s to the local config, which has no entry for it", s.Name),
				Code:    codeNoSecretEntry,
			})
		}
	}
	return ps
}

// layerSecretsOrEnvSkew is the one line `fugaro config publish` prints after
// writing a layer that holds a template secret (D4030) or a plain env:, the
// project's or a template's: an older CLI or job image refuses the layer whole —
// and every launch and update that resolves it — until it is upgraded, the same
// cost the policy node's skew warning names for its own members.
const layerSecretsOrEnvSkew = "  warning: these settings hold template secrets or env, which an older Fugaro refuses: upgrade every CLI and let the job images rebuild"

// layerHoldsSecretsOrEnv reports whether l holds one of the keys that make the
// skew line true.
func layerHoldsSecretsOrEnv(l *config.ProjectRepos) bool {
	if len(l.Env) > 0 {
		return true
	}
	for _, p := range l.Templates {
		if len(p.Secrets) > 0 || len(p.Env) > 0 {
			return true
		}
	}
	return false
}

// errLayerWritten marks the failures that come after the layer was written:
// publishing is the object's write and the generation record beside it, and
// everything that fails once the bytes are in the bucket is that record. It is
// a value rather than "the generation is not zero" because a local bucket has
// no generations to report — it answers 0 for a write that landed — and a
// caller deciding whether to record something it applied has to be able to tell
// a write that landed from one that never happened.
var errLayerWritten = errors.New("the repo settings was written, and this step failed after it")

// layerPublishRace is a test seam between publish's read of the existing
// object and its conditional write.
var layerPublishRace = func(ctx context.Context, b *blobx.Bucket) {}

// configPublishRace is the same seam one read earlier: between the read the
// managed gate judges the layer document against and the write conditioned on
// it, which is the window a second read of that object would open.
var configPublishRace = func(ctx context.Context, b *blobx.Bucket) {}

// layerAt is config.ReposKey as a caller already read it: the bytes, and the
// generation a write is conditional on. The update stage reads the object
// once, at its seed, and publishes against THAT read, so a publisher that
// landed in between is refused rather than overwritten; a door with no read of
// its own passes nil and publishRepos reads it.
type layerAt struct {
	old    []byte // nil, with exists false: the object is absent
	gen    int64
	exists bool
}

// layerRecord is where the generation a write landed at is recorded: the local
// project config's layer_generation (D854), in the file it was built from. An
// empty path is a run with no such file, and there is nothing to record in.
type layerRecord struct {
	path string
	lc   *localcfg.Config
	// file is the local repo settings file the publish is made from. Only a publish
	// of that file merges: what it merges is written back into it, so the
	// generation recorded beside it stays the one its bytes are written from.
	file string
	// resolve is --ours and --theirs.
	resolve configmerge.Resolution
	// env is the plain values a person typed for this publish: they need no
	// --executable-changes, and nothing else is let through by them.
	env []envApproval
}

// layerPublishTries is how many times a publish merges against a bucket that
// keeps moving under it (R3).
const layerPublishTries = 3

// errExecutableRefused is publishRepos's refusal of an executable change made
// without the flag; a caller with no such flag matches it with errors.Is and
// names the door that has one.
var errExecutableRefused = userErr("nothing was published: the layer changes commands, image steps or env (shown above); review them, then run again with --executable-changes")

// publishRepos writes l to config.ReposKey, showing on w what it replaces
// and every executable change, and only if the object is still the one it
// read (or still absent): a concurrent publisher is refused, never
// overwritten. An executable change needs executable (decision L7). It
// returns the new generation, and records it (rec) when the write landed
// against an object this machine's own layer file corresponds to. When the
// bucket moved past that file's recorded generation the layer is merged
// (layerToWrite), and l becomes the merged layer, as the file does.
//
// at, when it is not nil, is the object as the caller read it: the write is
// then conditional on THAT read rather than on one taken here, which is what
// makes the update stage's within-run guard — a publish that landed between
// its seed and its write — a refusal instead of a silent overwrite.
//
// confirm, when it is not nil, is the caller's own confirmation (the layer
// stage's: the owner's note on a managed project, the typed name otherwise),
// asked between the replacement this call prints and the write it makes. The
// order is the point of the parameter: what stands in for the typed name where
// the ruling of 2026-11-06 takes it away is the diff above the note — the
// policy stage's own shape, m.print before policyMigrationConfirm — and the
// refusals above it (a published layer over the limit, a read that failed, an
// executable change this door may not publish) are decided before the question
// rather than after it. The explicit door asks a person nothing and passes nil.
func publishRepos(ctx context.Context, w io.Writer, b *blobx.Bucket, l *config.ProjectRepos, executable bool, at *layerAt, rec layerRecord, confirm func() error) (int64, error) {
	return publishLayerSplit(ctx, w, w, b, l, executable, at, rec, confirm)
}

// publishLayerSplit is publishRepos with the screen (w) apart from the log:
// the hashes, the diff, the generation and the local backups go to the log;
// what a person must act on (the banner, a conflict, a warning) stays on w.
func publishLayerSplit(ctx context.Context, w, log io.Writer, b *blobx.Bucket, l *config.ProjectRepos, executable bool, at *layerAt, rec layerRecord, confirm func() error) (int64, error) {
	ctx = publishContext(ctx, rec.lc)
	old, gen, rerr := b.ReadMaxStrict(ctx, config.ReposKey, config.ReposMaxBytes)
	if at != nil {
		old, gen, rerr = at.old, at.gen, nil
		if !at.exists {
			rerr = blobx.ErrNotExist
		}
	}
	ours := l.Raw
	for try := 1; ; try++ {
		next, merging, err := layerToWrite(ctx, w, b, config.ReposKey, l, old, gen, rerr, rec)
		if err != nil {
			return 0, err
		}
		next, stripped, err := withoutLocalCraftKeys(next)
		if err != nil {
			return 0, err
		}
		var prev *config.ProjectRepos
		switch {
		case rerr == nil:
			// prev is parsed from old (the object as it is in the bucket right
			// now), never aliased to next (the layer this call is about to
			// write): comparing next to itself would always show zero executable
			// changes and silently defeat the whole --executable-changes gate.
			op, invalid := config.ParseProjectRepos(old, config.ReposAnchor{})
			switch {
			case string(old) == string(next.Raw):
				if merging {
					fmt.Fprintln(w, "note: the published layer already holds this merge")
				} else {
					fmt.Fprintln(w, "note: the project already has this exact layer; writing it again")
				}
				prev = op
			case len(invalid) > 0:
				// The old object is untrusted and unvalidated: never echo it
				// (it may hold a credential a hand edit put there), and never
				// diff against it. prev stays nil, so every executable key of
				// next counts as changed (decision L7's fail-closed default).
				fmt.Fprintf(log, "replacing the repo settings (sha256 %s -> %s): the published layer is invalid (%d problem(s)); every executable key counts as changed\n", config.LayerSum(old), next.SHA256, len(invalid))
			default:
				prev = op
				fmt.Fprintf(log, "replacing the repo settings (sha256 %s -> %s):\n%s", config.LayerSum(old), next.SHA256, cappedDiffText(string(old), string(next.Raw)))
			}
		case errors.Is(rerr, blobx.ErrNotExist):
		case errors.Is(rerr, blobx.ErrTooLarge):
			return 0, userErr("nothing was published: the existing %s is over the %d KiB limit: delete it by hand, then run this again", config.ReposKey, config.ReposMaxBytes>>10)
		default:
			return 0, remote(fmt.Errorf("nothing was published: reading %s before replacing it: %w", config.ReposKey, rerr))
		}
		// The gate judges what this publish changes in the generation it
		// replaces: a merge's other half is another operator's change, already
		// published (R23).
		changes, cerr := executableChanges(prev, next)
		if cerr != nil {
			return 0, userErr("nothing was published: this fugaro cannot compare executable key %s: upgrade it or file a bug", cerr)
		}
		if len(changes) > 0 {
			left, lerr := unapprovedChanges(prev, next, rec.env)
			approved := lerr == nil && len(left) == 0
			banner := w
			if approved {
				// The command that took these values has shown them.
				banner = log
			}
			fmt.Fprintln(banner, executableChangesBanner)
			for _, c := range changes {
				fmt.Fprintln(banner, "  "+pluginwire.Printable(c))
			}
			if !executable && !approved {
				return 0, errExecutableRefused
			}
		}
		if confirm != nil && try == 1 {
			if err := confirm(); err != nil {
				return 0, err
			}
		}
		layerPublishRace(ctx, b)
		switch {
		case merging && rerr == nil && bytes.Equal(next.Raw, old):
			// The merge is the published layer: no generation to spend on it.
		case rerr == nil:
			gen, err = b.ReplaceIfType(ctx, config.ReposKey, next.Raw, "application/yaml", gen, old)
		default:
			if err := legacyReposOwed(ctx, b); err != nil {
				return 0, err
			}
			gen, err = b.Create(ctx, config.ReposKey, next.Raw, "application/yaml")
		}
		if (errors.Is(err, blobx.ErrConflict) || errors.Is(err, blobx.ErrExists)) && merging && try < layerPublishTries {
			old, gen, rerr = b.ReadMaxStrict(ctx, config.ReposKey, config.ReposMaxBytes)
			continue
		}
		switch {
		case errors.Is(err, blobx.ErrConflict), errors.Is(err, blobx.ErrExists):
			return 0, userErr("nothing was published: another publisher changed %s while this ran; look at it (fugaro config repos) and run this again", config.ReposKey)
		case errors.Is(err, blobx.ErrForbidden):
			return 0, operatorWriteErr("gs://"+b.GCSName, config.ReposKey, err)
		case err != nil:
			return 0, remote(fmt.Errorf("nothing was published: writing %s: %w", config.ReposKey, err))
		}
		// Before the local records: the object is published whatever they do.
		mirrorPublishedSplit(ctx, w, log, rec.lc, creds.ConfigMirrorLayer, gen)
		for _, key := range stripped {
			fmt.Fprintf(w, craftKeyStripped, key, key)
		}
		if merging || len(stripped) > 0 {
			*l = *next
			if err := writeMergedLayer(log, layerMergedLine, rec.file, ours, next.Raw); err != nil {
				return gen, fmt.Errorf("%w: %w", errLayerWritten, err)
			}
		}
		if rec.lc != nil {
			if err := layerGenerationRecord(log, rec.path, rec.lc, gen); err != nil {
				// The write landed, so this is the run's outcome and not a publish
				// that failed: a sentence that read as one would hide the object
				// this run moved. errLayerWritten is what says so to a caller that
				// holds something to record about a step that APPLIED (D1014).
				return gen, fmt.Errorf("%w: %w", errLayerWritten, err)
			}
		}
		return gen, nil
	}
}

// craftKeyStripped is what a publish says for each key the file held.
const craftKeyStripped = "note: %s was left out of the repo settings: set crafts.<craft>.%s in the local config\n"

// withoutLocalCraftKeys is l as it is written, and the keys left out: no form of
// a craft's output limit or model list, which a job image older than the key
// would refuse the layer for.
func withoutLocalCraftKeys(l *config.ProjectRepos) (*config.ProjectRepos, []string, error) {
	data, held, err := config.StripCraftMaxOutput(l.Raw)
	if err != nil {
		return nil, nil, userErr("nothing was published: removing the crafts' local keys: %s", pluginwire.Printable(oneLineCLI(err.Error())))
	}
	if len(held) == 0 {
		return l, nil, nil
	}
	next, ps := config.ParseProjectRepos(data, config.ReposAnchor{})
	if len(ps) > 0 {
		return nil, nil, userErr("nothing was published: without %s the layer is invalid: %s", strings.Join(held, " and "), pluginwire.Printable(layerProblemsText(ps)))
	}
	return next, held, nil
}

// layerToWrite is the layer this publish writes over the object key holds, which it read (old,
// gen, rerr): l itself, or, when the bucket moved past the generation the local
// layer file was written from, the key-level merge of l and the object against
// that generation (D4091, D4092). A backend with no generations (R17), a first
// publish that records none, and an object that is absent all write l as they
// always did. A conflict writes nothing, and so does a base the bucket no
// longer holds, unless l and the object hold the same settings: then there is
// nothing of anyone's to lose, and the published one stands (#7224).
func layerToWrite(ctx context.Context, w io.Writer, b *blobx.Bucket, key string, l *config.ProjectRepos, old []byte, gen int64, rerr error, rec layerRecord) (*config.ProjectRepos, bool, error) {
	if rerr != nil || rec.lc == nil || gen == 0 || bytes.Equal(old, l.Raw) {
		return l, false, nil
	}
	baseGen, err := strconv.ParseInt(rec.lc.LayerGeneration, 10, 64)
	if err != nil || baseGen == gen {
		return l, false, nil
	}
	base, err := readBaseGeneration(ctx, b, key, baseGen)
	switch {
	case errors.Is(err, blobx.ErrNoGenerations):
		return l, false, nil
	case errors.Is(err, blobx.ErrNotExist) && unrecordedLayerDiffers(rec.lc, l.Raw, old) == nil:
		base = l.Raw
	case errors.Is(err, blobx.ErrNotExist):
		return nil, false, userErr("nothing was published: generation %d of %s is gone from the bucket; run fugaro config pull", baseGen, key)
	case err != nil:
		return nil, false, remote(fmt.Errorf("nothing was published: reading generation %d of %s: %w", baseGen, key, err))
	}
	old = currentRepos(old)
	merged := old
	switch {
	case bytes.Equal(base, l.Raw):
		// Nothing of this machine's to add: the bucket's layer stands as it is.
	case bytes.Equal(base, old):
		merged = l.Raw
	default:
		res, err := configmerge.Merge3(base, l.Raw, old)
		if err != nil {
			return nil, false, userErr("nothing was published: merging with the published layer: %s", pluginwire.Printable(oneLineCLI(err.Error())))
		}
		merged = res.Merged
		if len(res.Conflicts) > 0 {
			if unresolved := unresolvedConflicts(res.Conflicts, rec.resolve); len(unresolved) > 0 {
				// Either side is a published object nobody validated: a hand edit
				// may hold a credential, so an invalid one is never echoed.
				_, baseBad := config.ParseProjectRepos(base, config.ReposAnchor{})
				_, theirsBad := config.ParseProjectRepos(old, config.ReposAnchor{})
				return nil, false, layerConflictsRefusal(w, unresolved, len(baseBad) > 0, len(theirsBad) > 0)
			}
			if merged, err = configmerge.Resolve(res, rec.resolve); err != nil {
				return nil, false, userErr("nothing was published: resolving the conflicts: %s", pluginwire.Printable(oneLineCLI(err.Error())))
			}
		}
	}
	next, ps := projectLayerProblems(merged, rec.lc)
	if len(ps) > 0 {
		return nil, false, userErr("nothing was published: the merged layer is invalid: %s", pluginwire.Printable(layerProblemsText(ps)))
	}
	return next, true, nil
}

func unresolvedConflicts(cs []configmerge.Conflict, res configmerge.Resolution) []configmerge.Conflict {
	var out []configmerge.Conflict
	for _, c := range cs {
		if _, ok := res.Keys[c.Key()]; !ok && res.All == "" {
			out = append(out, c)
		}
	}
	return out
}

// layerConflictsRefusal prints each key changed on both sides with its three
// values and refuses. The values are the bucket's and a file's, so they are
// printed as one capped, printable line.
func layerConflictsRefusal(w io.Writer, cs []configmerge.Conflict, hideBase, hideTheirs bool) error {
	const hidden = "(hidden: the published layer is invalid)"
	for _, c := range cs {
		key := pluginwire.Printable(c.ShownKey())
		// The values that print share what the line keeps after its fixed words
		// and the hidden ones.
		shown, left := 3, 140-len(key)-len(":  base , yours , published ")-4
		for _, h := range []bool{hideBase, hideTheirs} {
			if h {
				shown, left = shown-1, left-len(hidden)
			}
		}
		room := max(8, left/shown)
		show := func(v string, hide bool) string {
			switch {
			case hide:
				return hidden
			case v == "":
				return "(none)"
			}
			if r := []rune(pluginwire.Printable(v)); len(r) > room {
				return string(r[:room-3]) + "..."
			} else {
				return string(r)
			}
		}
		fmt.Fprintf(w, "  %s: base %s, yours %s, published %s\n", key, show(c.Base, hideBase), show(c.Ours, false), show(c.Theirs, hideTheirs))
	}
	return userErr("nothing was published: another publisher changed %d key(s) you changed too (above); run fugaro apply --ours or --theirs", len(cs))
}

const layerMergedLine = "merged the published layer into %s (backup at %s)\n"

// writeMergedLayer puts the merged layer into the local repo settings file, which the
// generation recorded after a publish says it is written from. The file it
// replaces is backed up first and the write is atomic. line says what became of
// the file and where the backup is.
func writeMergedLayer(w io.Writer, line, file string, ours, merged []byte) error {
	if file == "" || bytes.Equal(ours, merged) {
		return nil
	}
	backup, err := backupFile(file, ours, time.Now())
	if err != nil {
		return userErr("backing up %s before writing the merged layer: %v", file, err)
	}
	if err := writeFileAtomic(file, merged); err != nil {
		return userErr("writing the merged layer to %s: %v", file, err)
	}
	fmt.Fprintf(w, line, file, backup)
	return nil
}

// layerGenerationRecord writes the generation the local repo settings file's bytes are
// now written from (D854), leaving every other byte of the project config as
// it is (yamledit: it is a file a person edits by hand, and marshalling the
// struct would drop their comments and their order). The file it replaces is
// backed up first and the write is atomic, the same triple the local config's
// own writer and the policy record take. It is a no-op for a run with no local
// config file to record in.
func layerGenerationRecord(w io.Writer, path string, lc *localcfg.Config, gen int64) error {
	if path == "" {
		return nil
	}
	old, err := localcfg.ReadConfigFile(path)
	if err != nil {
		return userErr("recording the published repo settings' generation in %s: %v", path, err)
	}
	value := strconv.FormatInt(gen, 10)
	out, err := yamledit.SetScalar(old, []string{"layer_generation"}, value)
	if err != nil {
		return userErr("recording the published repo settings' generation in %s: %v", path, err)
	}
	if !yamledit.Changed(old, out) {
		lc.LayerGeneration = value
		return nil
	}
	backup, err := backupConfigFile(path, time.Now())
	if err != nil {
		return userErr("backing up %s before recording the published repo settings' generation: %v", path, err)
	}
	if err := localcfg.WriteConfigFile(path, out); err != nil {
		return userErr("recording the published repo settings' generation in %s: %v", path, err)
	}
	fmt.Fprintf(w, "recorded the published repo settings' generation in %s (backup at %s)\n", path, backup)
	lc.LayerGeneration = value
	return nil
}

// diffMaxCells caps lineDiff's longest-common-subsequence table (len(a's
// lines) * len(b's lines) int entries): a 1 MiB file of short lines — a
// repository's own fugaro.yaml is one (gitprov.MaxContentsBytes) — would need
// terabytes. Past the cap, the caller says so instead of building the table.
const diffMaxCells = 1_000_000

// cappedDiffText is printableLines(lineDiff(a, b)) where the two texts' table
// fits, or the note that says it was skipped. Every caller that diffs text it
// did not author goes through here: a set of repo settings (publishRepos's banner) and
// a repository's own file (X5's removal offer, update_layer_routing.go).
func cappedDiffText(a, b string) string {
	x, y := splitLines(a), splitLines(b)
	if n := len(x) * len(y); n > diffMaxCells {
		return fmt.Sprintf("  (the diff is skipped: %d and %d lines would need a table of %d cells)\n", len(x), len(y), n)
	}
	return printableLines(lineDiff(a, b))
}

// executableChangesBanner is the line above the executable changes of a project
// layer, and it is one constant because two doors print it: `fugaro config
// publish`, over the document it uploads, and `fugaro settings set|unset` on the
// layer file, over the document it edits (layerExecutableGate, G4). A person who
// reads one of them has read the other, which is what the flag on both asks.
const executableChangesBanner = "=== EXECUTABLE CHANGES: these run, or set what runs, in every repository they apply to ==="

// executableChanges lists, per template, each executable key
// (config.ExecutableKeys) whose stored value differs between prev (nil:
// none published, or an invalid old object) and next, as
// `template p: commands.test: "old" -> "new"`, plus one line when
// default_template changes and either template names has an executable
// setting (decision L7; the owner's ruling on default_template), plus one for
// the project's own preflight and one per name of its env:. An error
// names a config.ExecutableKeys entry executableKeyValues does not know
// (a landed key missing its case): the caller must refuse the publish,
// never guess whether it is executable.
func executableChanges(prev, next *config.ProjectRepos) ([]string, error) {
	values := func(l *config.ProjectRepos, name string) (map[string]string, error) {
		var p config.Template
		if l != nil {
			// A missing template reads as the zero Template{}, exactly what
			// an explicitly empty one decodes to: adding or removing a
			// template with no executable keys is not a change.
			p = l.Templates[name]
		}
		out := map[string]string{}
		for _, key := range config.ExecutableKeys {
			if err := executableKeyValues(out, p, key); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	names := map[string]bool{}
	for _, l := range []*config.ProjectRepos{prev, next} {
		if l != nil {
			for n := range l.Templates {
				names[n] = true
			}
		}
	}
	var out []string
	diff := func(owner string, a, b map[string]string) {
		keys := map[string]bool{}
		for k := range a {
			keys[k] = true
		}
		for k := range b {
			keys[k] = true
		}
		// An empty env value is a value, so a name that is not there says so.
		side := func(m map[string]string, k string) string {
			if _, ok := m[k]; !ok && strings.HasPrefix(k, "env.") {
				return "unset"
			}
			return m[k]
		}
		for _, k := range slices.Sorted(maps.Keys(keys)) {
			if a[k] != b[k] {
				// Both are already display-ready (strconv.Quote or %q, done
				// once in executableKeyValues): not quoted again.
				out = append(out, fmt.Sprintf("%s: %s: %s -> %s", owner, k, side(a, k), side(b, k)))
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		a, err := values(prev, name)
		if err != nil {
			return nil, err
		}
		b, err := values(next, name)
		if err != nil {
			return nil, err
		}
		diff("template "+name, a, b)
	}
	if c := defaultTemplateChange(prev, next); c != "" {
		out = append(out, c)
	}
	// The project's preflight belongs to no template. %q of the whole list, so
	// a reorder is a change and nil and empty are equal.
	list := func(l *config.ProjectRepos) string {
		if l == nil {
			return "[]"
		}
		return fmt.Sprintf("%q", l.Preflight)
	}
	if a, b := list(prev), list(next); a != b {
		out = append(out, fmt.Sprintf("project: preflight: %s -> %s", a, b))
	}
	env := func(l *config.ProjectRepos) map[string]string {
		out := map[string]string{}
		if l != nil {
			plainEnvValues(out, l.Env)
		}
		return out
	}
	diff("project", env(prev), env(next))
	return out, nil
}

// plainEnvValues inserts one label per name of a plain env: map, each value
// quoted for the banner.
func plainEnvValues(out, env map[string]string) {
	for name, v := range env {
		out["env."+name] = strconv.Quote(v)
	}
}

// executableKeyValues inserts into out the display label(s) and value(s)
// of template p's key, an entry of config.ExecutableKeys, with every value
// already quoted for the banner. commands.rerun_failed is two entries
// (its Command and Each quoted separately, never concatenated: two
// different (command, each) pairs could otherwise join into the same
// text, e.g. {"pytest -k", "{id}"} and {"pytest", "-k {id}"}). A key with
// no case here is an unreviewed executable key: executableKeyValues fails
// closed with an error (TestExecutableKeyValuesCoversEveryExecutableKey
// is the CI guard that a landed config.ExecutableKeys entry always has
// one; this is the live path's own backstop, which must refuse the
// publish instead of crashing it).
func executableKeyValues(out map[string]string, p config.Template, key string) error {
	switch key {
	case "workflows.*.commands.build":
		out["commands.build"] = strconv.Quote(p.Commands.Build)
	case "workflows.*.commands.test":
		out["commands.test"] = strconv.Quote(p.Commands.Test)
		// A shard's own rerun_failed is shell too, and lives in no string the
		// key above carries (F13); report it under a per-shard label so a
		// change to it alone is gated. command and each stay apart for
		// commands.rerun_failed's reason.
		for _, s := range p.Commands.Shards {
			var cmd, each string
			if s.RerunFailed != nil {
				cmd, each = s.RerunFailed.Command, s.RerunFailed.Each
			}
			out[config.ShardRerunExecutableKey(s.Name, "command")] = strconv.Quote(cmd)
			out[config.ShardRerunExecutableKey(s.Name, "each")] = strconv.Quote(each)
		}
	case "workflows.*.commands.lint":
		out["commands.lint"] = strconv.Quote(p.Commands.Lint)
	case "workflows.*.commands.fix":
		out["commands.fix"] = strconv.Quote(p.Commands.Fix)
	case "workflows.*.commands.render":
		out["commands.render"] = strconv.Quote(p.Commands.Render)
	case "workflows.*.commands.probe":
		out["commands.probe"] = strconv.Quote(p.Commands.Probe)
	case "workflows.*.commands.preflight":
		// A template may not set it, so this is always empty here.
		out["commands.preflight"] = fmt.Sprintf("%q", p.Commands.Preflight)
	case "workflows.*.commands.rerun_failed":
		var cmd, each string
		if rf := p.Commands.RerunFailed; rf != nil {
			cmd, each = rf.Command, rf.Each
		}
		out["commands.rerun_failed.command"] = strconv.Quote(cmd)
		out["commands.rerun_failed.each"] = strconv.Quote(each)
	case "workflows.*.publications":
		// The whole list: build, version and released run as shell, and
		// names and secrets decide which of them gets which value.
		var text []byte
		if len(p.Publications) > 0 {
			var err error
			if text, err = json.Marshal(p.Publications); err != nil {
				return err
			}
		}
		out["publications"] = string(text)
	case "workflows.*.env":
		plainEnvValues(out, p.Env)
	case "workflows.*.image.apt":
		// %q of the whole list, not of each entry, so a reorder or a step
		// split into two (or joined into one) is a change.
		out["image.apt"] = fmt.Sprintf("%q", p.Image.Apt)
	case "workflows.*.image.setup":
		out["image.setup"] = fmt.Sprintf("%q", p.Image.Setup)
	case "workflows.*.image.tools":
		// fmt's %q on a map sorts its keys before formatting, so a reorder
		// of the YAML source is never a change: only a tool added, removed,
		// renamed or repinned changes the quoted text.
		out["image.tools"] = fmt.Sprintf("%q", p.Image.Tools)
	case "workflows.*.image.skip_build_scripts":
		out["image.skip_build_scripts"] = strconv.FormatBool(p.Image.SkipBuildScripts)
	case "workflows.*.cache.warm":
		// Labelled by the key list (%q, so "a,b" and "a","b" differ), not the
		// index: a reorder is no change. Entries sharing a key list are not
		// refused by validation, so their warms are sorted into one value.
		warms := map[string][]string{}
		for _, c := range p.Cache {
			l := fmt.Sprintf("cache%q.warm", c.Key)
			warms[l] = append(warms[l], string(c.Warm))
		}
		for l, w := range warms {
			slices.Sort(w)
			out[l] = fmt.Sprintf("%q", w)
		}
	default:
		return fmt.Errorf("%s", key)
	}
	return nil
}

// defaultTemplateChange is the change line for default_template itself
// (first set, or a -> b), when either the old or the new template
// HasExecutable, or the switch turns image.skip_build_scripts off:
// repositories with no workflows: run that template's commands and image
// settings, so changing it changes what they run even though no template's
// own fields moved. HasExecutable deliberately ignores SkipBuildScripts
// (true is the safe setting, so a template whose only setting is
// skip_build_scripts: true must not count as executable on its own,
// decision L7's ruling), but that means a switch whose only difference is
// SkipBuildScripts going from true (old default) to false or unset (new
// default) - turning dependency install/build scripts back on for every
// repository without workflows - would otherwise go undetected by
// HasExecutable on both sides: reenabled below catches exactly that, so
// this one unsafe direction is still gated. The opposite direction
// (false/unset -> true, switching onto a safer default) is deliberately
// not gated here, matching the same ruling.
func defaultTemplateChange(prev, next *config.ProjectRepos) string {
	var oldDefault string
	var oldTemplate config.Template
	if prev != nil {
		oldDefault = prev.DefaultTemplate
		oldTemplate = prev.Templates[oldDefault]
	}
	newDefault := next.DefaultTemplate
	newTemplate := next.Templates[newDefault]
	reenabled := oldTemplate.Image.SkipBuildScripts && !newTemplate.Image.SkipBuildScripts
	if oldDefault == newDefault || (!oldTemplate.HasExecutable() && !newTemplate.HasExecutable() && !reenabled) {
		return ""
	}
	return fmt.Sprintf("default_template: %q -> %q (repositories without workflows: now run %s's commands)", oldDefault, newDefault, templateClause(newDefault))
}

// templateClause names name, a default_template value, for the banner's
// prose: "template svc" or, when name is "" (no default_template set, either
// before or after), "no template" instead of "template " with nothing after
// it, which would leave a sentence such as "now run template 's commands".
func templateClause(name string) string {
	if name == "" {
		return "no template"
	}
	return "template " + name
}

// fanOutLayer copies l's exact bytes to every repository the installation
// config lists (decision L19), reporting each, and returns how many copies
// failed. A repository whose provider env.repoSlug cannot resolve (the
// local config does not set it, and this is not a checkout of that
// repository) has no slug yet; its copy is not written, it counts as
// failed (the same as any other fan-out failure: --allow-skip is not a
// flag this takes), and its next image build or update writes its
// copy once the provider is known. Before each copy it re-reads
// config.ReposKey's generation: if it is no longer gen
// (another publisher replaced it while this fan-out ran), the remaining
// repositories are not touched with a stale layer; they count as failed,
// and a plain fugaro config publish fans the current object out again. A
// read that fails outright (a transient error, a permissions problem, the
// object briefly over ReposMaxBytes) is not the same thing and must not
// be misreported as a concurrent publish, as publishRepos's own read of
// the same object, 30 lines above, already takes care to distinguish. That
// per-repository generation check narrows but does not close the race: a
// second publisher can still write a given repository's own copy between
// this fan-out's check and its writeReposCopy call for that repository.
// writeReposCopy's own conditional write catches that (errNewerReposCopy),
// and this fan-out stops the same way, rather than let a slower publisher's
// older copy clobber the faster one's newer one.
//
// Each repository's copy is a unit of work, so it is reported by layerSays:
// the door's run, whose account IS the reporter, gets a step per repository
// and one for a fan-out that stopped, and the update stage's layer — whose
// own step is the stage — passes a nil rep and gets the same sentences as
// lines of its own output, which is what it printed before this task.
func fanOutLayer(ctx context.Context, rep *report.Reporter, w io.Writer, env *cloudEnv, l *config.ProjectRepos, gen int64) (failed int) {
	failed, _ = fanOutLayerSplit(ctx, rep, w, nil, env, l, gen)
	return failed
}

// copiesFix is what writes the copies a fan-out left. Where every one of them
// was skipped, again alone would skip them again.
func copiesFix(failed, skipped int, again string) string {
	if failed == skipped {
		return "set the provider named above, then run " + again
	}
	return "run " + again
}

// fanOutLayerSplit sends each successful copy to log when there is one; a
// refusal or a failed copy is still reported as fanOutLayer reports it. skipped
// is how many of failed have no known provider.
func fanOutLayerSplit(ctx context.Context, rep *report.Reporter, w, log io.Writer, env *cloudEnv, l *config.ProjectRepos, gen int64) (failed, skipped int) {
	repos := slices.Sorted(maps.Keys(env.lc.Repos))
	for i, repo := range repos {
		_, curGen, err := env.bucket.ReadMaxStrict(ctx, config.ReposKey, config.ReposMaxBytes)
		remaining := len(repos) - i
		switch {
		case err == nil && curGen == gen:
			// unchanged since this publish wrote it: proceed.
		case err == nil:
			layerSays(rep, w, log, "stopped", fmt.Sprintf("another publisher changed %s while this fan-out ran; run fugaro config publish again to fan out the current layer (%d of %d repositories not yet copied)",
				config.ReposKey, remaining, len(repos)), true)
			return failed + remaining, skipped
		case errors.Is(err, blobx.ErrNotExist):
			layerSays(rep, w, log, "stopped", fmt.Sprintf("%s is gone (something else deleted the repo settings while this fan-out ran); run fugaro config publish again (%d of %d repositories not yet copied)",
				config.ReposKey, remaining, len(repos)), true)
			return failed + remaining, skipped
		default:
			layerSays(rep, w, log, "stopped", fmt.Sprintf("could not confirm %s is still the layer this fan-out published: %s; run fugaro config publish again (%d of %d repositories not yet copied)",
				config.ReposKey, oneLineCLI(err.Error()), remaining, len(repos)), true)
			return failed + remaining, skipped
		}
		// The provider resolves as a launch's own env.repoSlug does: the local
		// config, which holds the layer's default for an entry that states none.
		slug, err := env.repoSlug(repo, checkoutOf(ctx, repo))
		if err != nil {
			layerSays(rep, w, log, repo, fmt.Sprintf("skipped: provider of %s is not known here: set repos.<name>.provider in the local config or publish from its checkout; its copy was not written", repo), true)
			failed++
			skipped++
			continue
		}
		if err := writeReposCopy(ctx, env.bucket, slug, l.Raw); err != nil {
			if errors.Is(err, errNewerReposCopy) {
				layerSays(rep, w, log, "stopped", fmt.Sprintf("another publisher's fan-out already wrote %s's copy; run fugaro config publish again to fan out the current layer (%d of %d repositories not yet copied)",
					repo, remaining, len(repos)), true)
				return failed + remaining, skipped
			}
			layerSays(rep, w, log, repo, "not copied: "+oneLineCLI(err.Error()), true)
			failed++
			continue
		}
		layerSays(rep, w, log, repo, "copied to "+config.ReposCopyKey(slug), false)
	}
	return failed, skipped
}

// layerSays reports one line of the fan-out: a repository's copy, or the
// fan-out's own stop. A run with a reporter gets a step of that name — the
// cross and the error's text for bad, the tick and detail otherwise — and a run
// whose writer is its own stage's gets the one sentence both forms carry, so
// the two accounts never drift apart.
func layerSays(rep *report.Reporter, w, log io.Writer, name, detail string, bad bool) {
	if log != nil && !bad {
		fmt.Fprintf(log, "  %s: %s\n", name, detail)
		return
	}
	if rep != nil {
		step := rep.Step(name)
		if bad {
			step.Failed(errors.New(detail), nil)
			return
		}
		step.Done(detail)
		return
	}
	fmt.Fprintf(w, "  %s: %s\n", name, detail)
}

// readBaseGeneration reads generation gen of key. A machine that has not moved
// its settings yet records a generation of the old object, so a base missing
// at the new key is looked for at the old one.
func readBaseGeneration(ctx context.Context, b *blobx.Bucket, key string, gen int64) ([]byte, error) {
	base, err := b.ReadGeneration(ctx, key, gen)
	if key == config.ReposKey && errors.Is(err, blobx.ErrNotExist) {
		if old, lerr := b.ReadGeneration(ctx, legacyReposKey, gen); lerr == nil {
			return historyRepos(old), nil
		}
	}
	return historyRepos(base), err
}

// legacyReposOwed refuses a first publish while the settings are still under
// their old name: a new object beside it would hide what the old one holds.
func legacyReposOwed(ctx context.Context, b *blobx.Bucket) error {
	_, _, err := b.ReadMaxStrict(ctx, legacyReposKey, config.ReposMaxBytes)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return nil
	case err == nil || errors.Is(err, blobx.ErrTooLarge):
		return userErr("nothing was published: the repo settings are still at %s; run %s update", legacyReposKey, selfCommand())
	}
	return remote(fmt.Errorf("nothing was published: reading %s: %w", legacyReposKey, err))
}
