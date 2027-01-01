package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"google.golang.org/api/googleapi"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/googlecred"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/personsession"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/runner"
)

// layerOptions say where findLayer takes the repo settings from.
type layerOptions struct {
	File    string // --project-layer: read this file, not the bucket
	Offline bool   // --offline: the cache only
	// NoBucket never reads the canonical object: without File there is no layer.
	NoBucket bool
	// Lenient is for the commands that worked offline before 0.6.0
	// (validate, doctor, init's stages, secrets, image render): a bucket that
	// cannot be read leaves the layer unknown, with a note, instead of
	// failing. An invalid object still fails. Launches and builds are
	// strict (decision L16).
	Lenient bool
	// Found is a layer this command already resolved for the same checkout
	// (cachedProjectLayer): used as is, so the bucket is read once per launch.
	Found *foundLayer
}

// foundLayer is the repo settings that applies to a checkout's fugaro.yaml.
type foundLayer struct {
	Layer      *config.ProjectRepos // nil: none applies
	Where      string               // gs://fugaro-runs-<gcp>/fugaro/project-repos.yaml, or the file
	Generation int64
	CheckedAt  time.Time // when the bucket was read (the cache's stamp when cached)
	// Unknown: whether one applies could not be told (--offline with
	// nothing cached, or a failed lenient read). Cause and Fix say why and
	// what to do.
	Unknown    bool
	Cause, Fix string
	Note       string // a warning: a cached copy, or why none applies
}

// layerProblemPath is the Path of the one problem that stands for every field
// unread repo settings may supply.
const layerProblemPath = "project settings"

// problem is why fl is Unknown, as that one problem.
func (fl foundLayer) problem() config.Problem {
	return config.Problem{Path: layerProblemPath, Message: "could not be read, " + fl.Cause + ": " + fl.Fix}
}

// layerProblemOf is the problem of ps that is about the repo settings rather
// than the file, if any.
func layerProblemOf(ps []config.Problem) (config.Problem, bool) {
	for _, p := range ps {
		if p.Path == layerProblemPath {
			return p, true
		}
	}
	return config.Problem{}, false
}

// layerUnreadCause is why a read of gcp's runs bucket failed and what to do.
func layerUnreadCause(err error, lc *localcfg.Config, gcp string) (cause, fix string) {
	switch {
	case errors.Is(err, personsession.ErrSignInAgain), googleLoginRefused(err) && needsSignIn(lc):
		return "no sign-in", "run fugaro login"
	case googleLoginRefused(err):
		return "no Google sign-in", googleLoginFix()
	case isAccessDenied(err):
		return "no access", "ask an admin for a role in " + gcp
	case isUnreachable(err):
		return "the bucket cannot be reached", "check the network and try again"
	}
	var gerr *googleapi.Error
	if errors.As(err, &gerr) {
		return fmt.Sprintf("Google answered %d", gerr.Code), "try again"
	}
	// The end of the chain is what went wrong; the rest names the request.
	const most = 75
	line, _, _ := strings.Cut(strings.TrimSpace(err.Error()), "\n")
	text := []rune(line)
	if len(text) > most {
		text = append([]rune("…"), text[len(text)-most+1:]...)
	}
	return pluginwire.Printable(string(text)), "try again"
}

// resolvedFile is a checkout's fugaro.yaml resolved over its repo settings.
type resolvedFile struct {
	Cfg      *config.Config // nil when there are Problems
	Res      *config.Resolution
	Layer    foundLayer
	Problems []config.Problem
}

// getenvOS is os.Getenv, named so every findLayer call site in a command
// passes the same name.
var getenvOS = os.Getenv

// layerRead reads the canonical object, or the one under its old name while
// the move is owed, so a resolve sees the templates and floors until then; tests
// replace it.
var layerRead = func(ctx context.Context, b *blobx.Bucket) ([]byte, int64, error) {
	data, gen, err := b.ReadMaxStrict(ctx, config.ReposKey, config.ReposMaxBytes)
	if errors.Is(err, blobx.ErrNotExist) {
		// Only a missing old key falls through to "no settings": any other read
		// failure there must not resolve as no layer.
		if od, og, oerr := b.ReadMaxStrict(ctx, legacyReposKey, config.ReposMaxBytes); !errors.Is(oerr, blobx.ErrNotExist) {
			return od, og, oerr
		}
	}
	return data, gen, err
}

// layerBucketOpener opens the runs bucket; tests replace it.
var layerBucketOpener = blobx.Open

// layerBucketTimeout bounds opening the runs bucket and reading the layer
// from it: many lenient commands (validate, doctor, init, secrets, cancel,
// budget, run through checkoutConfig) now read this bucket on an ordinary
// run, and a flaky or offline network must not make them hang in a client
// retry loop instead of falling back to the cache (decision L13) or, in a
// strict command, failing with a clear error. A package var so a test can
// shorten it.
var layerBucketTimeout = 15 * time.Second

// anchorOf is data's project: and gcp_project:, and whether they are
// shaped like a real anchor (decision L9: config.ProjectNameRE and
// config.GCPProjectRE). A repo settings, and the check job's copy of one,
// applies only to a file this reports anchored for; a malformed or absent
// gcp_project: makes it false, and the parse (not this helper) is what
// reports the file malformed.
func anchorOf(data []byte) (project, gcpProject string, ok bool) {
	project, perr := config.ProjectOf(data)
	gcp, gerr := config.GCPProjectOf(data)
	if perr != nil || gerr != nil || gcp == "" || !config.ProjectNameRE.MatchString(project) || !config.GCPProjectRE.MatchString(gcp) {
		return "", "", false
	}
	return project, gcp, true
}

// isAnchoredFile reports whether data's fugaro.yaml is anchored
// (anchorOf), for a caller that only needs the yes/no, not the names
// (the check job: jobLayerOptions must run only for an anchored repository).
func isAnchoredFile(data []byte) bool {
	_, _, ok := anchorOf(data)
	return ok
}

// anchorOfProject is the fugaro.yaml anchor an installation's own config
// stands in for when a read has no checkout to take one from: its project
// and gcp_project, which is the anchor every layer read keyed by the
// config alone anchors on (fugaro config repos outside a checkout, and
// api.go's ProjectReposOf).
func anchorOfProject(lc *localcfg.Config) ([]byte, error) {
	return yaml.Marshal(map[string]string{"project": lc.Name, "gcp_project": lc.GCPProject})
}

// projectLayerOf is api.go's ProjectReposOf: findLayer under a project
// config's own anchor, with the strict options a launch and `fugaro config
// layer` read with. The note is findLayer's own, so a caller that prints it
// reports which copy stood in for an unreachable bucket and how old it is.
func projectLayerOf(ctx context.Context, lc *localcfg.Config) (*config.ProjectRepos, string, error) {
	if lc == nil || lc.Name == "" || lc.GCPProject == "" {
		return nil, "this installation's config names no project and gcp_project, so no repo settings applies to it", nil
	}
	anchor, err := anchorOfProject(lc)
	if err != nil {
		return nil, "", remote(err)
	}
	fl, err := findLayer(ctx, getenvOS, anchor, lc, layerOptions{}, time.Now())
	if err != nil {
		return nil, "", err
	}
	return fl.Layer, fl.Note, nil
}

// findLayer is the repo settings that applies to the fugaro.yaml data
// (docs/layered-config/spec.md §3 and §7). None applies to a file
// without gcp_project: (decision L9), or to an installation whose runs
// bucket is not default-named. Otherwise it is the bucket's object, read
// on every call (decision L13): only when the bucket cannot be reached at
// all does a cached copy up to 7 days old stand in, with a note. A present
// but invalid object is an error; it never counts as none.
func findLayer(ctx context.Context, getenv func(string) string, data []byte, lc *localcfg.Config, o layerOptions, now time.Time) (foundLayer, error) {
	fl, err := readLayer(ctx, getenv, data, lc, o, now)
	if err == nil && fl.Layer != nil && fl.Layer.HadModelGrades {
		note := "the repo settings still hold defaults.model_grades, which is ignored: run " + selfCommand() + " update to remove it"
		if fl.Note != "" {
			note = fl.Note + "; " + note
		}
		fl.Note = note
	}
	return fl, err
}

func readLayer(ctx context.Context, getenv func(string) string, data []byte, lc *localcfg.Config, o layerOptions, now time.Time) (foundLayer, error) {
	project, gcp, ok := anchorOf(data)
	if !ok {
		return foundLayer{}, nil // not anchored; the parse reports a malformed file
	}
	anchor := config.ReposAnchor{Project: project, GCPProject: gcp}
	parse := func(text []byte, where string) (*config.ProjectRepos, error) {
		l, ps := config.ParseProjectRepos(text, anchor)
		if paths, ok := onlyRetiredPaths(ps); ok {
			return nil, userErr("%s still writes %s, which this release retired: run %s update to migrate it", where, pluginwire.Printable(paths), selfCommand())
		}
		if why := renamedRefusal(text, ps); len(ps) > 0 && why != "" {
			return nil, userErr("%s: %s", where, why)
		}
		if len(ps) > 0 {
			return nil, userErr("%s is invalid, so nothing resolves against it: %s; ask an operator to publish a valid one (fugaro config publish), or upgrade Fugaro", where, pluginwire.Printable(layerProblemsText(ps)))
		}
		return l, nil
	}
	switch {
	case o.File != "":
		text, err := readReposFile(o.File)
		if err != nil {
			return foundLayer{}, userErr("%s", pluginwire.Printable(oneLineCLI(err.Error())))
		}
		l, err := parse(text, o.File)
		return foundLayer{Layer: l, Where: o.File}, err
	case o.NoBucket:
		return foundLayer{}, nil
	}
	bucketName := "fugaro-runs-" + gcp
	bucketURL := "gs://" + bucketName
	// A selected project config whose own name differs from the
	// repository's project: never substitutes its bucket_url here: the
	// bucket a layer is read from is always the GCP project's default
	// name, keyed by gcp_project alone, regardless of which project is
	// locally selected. What actually refuses a repository and a layer
	// whose project fields disagree is the anchor check inside
	// config.ParseProjectRepos (which parse, above, runs with an anchor
	// built from this repository's own project: and gcp_project:) and,
	// for every other caller of config.Resolve (such as the runner,
	// against a different ref), config.Resolve's own anchorProblems.
	if lc != nil && lc.Name == project && lc.GCPProject == gcp {
		if note := projectLayerBucketNote(lc); note != "" {
			return foundLayer{Note: note}, nil
		}
		bucketURL = lc.BucketURL()
	}
	where := "gs://" + bucketName + "/" + config.ReposKey
	cached, ok := localcfg.LoadReposCache(getenv, project)
	matches := ok && cached.GCPProject == gcp && cached.Bucket == bucketName
	ours := matches && cached.UsableOffline(now)
	// The cache is one file per project name. A checkout that names this project
	// in another GCP project leaves the copy alone, unless the selected config
	// is that installation's.
	keep := ok && cached.GCPProject != gcp && (lc == nil || lc.Name != project || lc.GCPProject != gcp)
	dropCache := func() {
		if !keep {
			_ = localcfg.DropReposCache(getenv, project)
		}
	}
	// fromCache parses a cached copy. Unlike the published object, this is
	// never "ask an operator to publish a valid one": the bucket may be
	// perfectly fine, it is this machine's local cache file that failed to
	// parse (hand-edited, or left over from an incompatible version), so
	// it is deleted and the caller is told to rerun, which reads the
	// bucket's own copy fresh.
	fromCache := func(note string) (foundLayer, error) {
		l, ps := config.ParseProjectRepos([]byte(cached.YAML), anchor)
		if len(ps) > 0 {
			_ = localcfg.DropReposCache(getenv, project)
			return foundLayer{}, userErr("the local cache of %s's repo settings is invalid, so it was deleted: %s; rerun to read the bucket's copy", project, pluginwire.Printable(layerProblemsText(ps)))
		}
		return foundLayer{Layer: l, Where: where, Generation: cached.Generation, CheckedAt: cached.CheckedAt, Note: note}, nil
	}
	if o.Offline {
		if ours {
			return fromCache(fmt.Sprintf("--offline: using the cached repo settings of %s, %s old", project, ageDays(now.Sub(cached.CheckedAt))))
		}
		// Each sentence says its own true reason: a cache that exists for this
		// installation but is over the 7-day offline limit (decision L13) is
		// not "not cached".
		reason, cause := fmt.Sprintf("no repo settings of %s is cached", project), "--offline and no saved copy"
		if matches {
			cause = "--offline, saved copy over 7 days old"
			reason = fmt.Sprintf("the cached repo settings of %s is %s old, over the 7-day offline limit", project, ageDays(now.Sub(cached.CheckedAt)))
		}
		return foundLayer{Unknown: true, Cause: cause, Fix: "run fugaro validate online, or with --project-layer FILE", Note: "--offline: " + reason + ", so it was not checked"}, nil
	}
	unread := func(err error) (foundLayer, error) {
		if o.Lenient {
			cause, fix := layerUnreadCause(err, lc, gcp)
			return foundLayer{Unknown: true, Cause: cause, Fix: fix, Note: "the repo settings could not be read, " + cause + ": " + fix}, nil
		}
		return foundLayer{}, err
	}
	// unreachableNote is the cache-fallback note (decision L13), shared by
	// a bucket that fails to open at all and one that opens but whose read
	// fails: either way the bucket "cannot be reached".
	unreachableNote := fmt.Sprintf("using the cached repo settings of %s, %s old: %s is unreachable", project, ageDays(now.Sub(cached.CheckedAt)), bucketURL)
	if lc != nil && fakeEndpointsOnGS(lc, bucketURL) {
		// This installation's endpoints are fakes (a test, or a developer
		// pointed everything else at an emulator or no_auth): the gs://
		// bucket above is not the one they stand for, so it is never
		// opened for real (the same guard publishSharedWarn and
		// readRefreshRecord apply to their own bucket reads). Treated
		// exactly like a bucket that cannot be reached at all (decision
		// L13): the cache stands in when it is fresh enough, else unread
		// below leaves the layer unknown for a lenient caller and refuses
		// a strict one.
		if ours {
			return fromCache(unreachableNote)
		}
		return unread(fmt.Errorf("the repo settings in %s are not read: this installation's endpoints are fake", bucketURL))
	}
	// Looked for before the open: with no login the driver opens anyway, writes
	// a warning to stdout (into a --json document) and fails the read with an
	// error about a private key.
	if strings.HasPrefix(bucketURL, "gs://") && (lc == nil || !lc.Endpoints.NoAuth) && googlecred.For(bucketURL) == nil {
		if err := findGoogleLogin(ctx); err != nil {
			fix := googleLoginFix()
			if needsSignIn(lc) {
				fix = "run fugaro login"
			}
			return unread(remote(fmt.Errorf("reading the repo settings of %s: %w (%s)", project, errNoGoogleLogin, fix)))
		}
	}
	// Opened with ctx, never a derived, cancellable one: gocloud's gcsblob
	// driver loads default credentials once per process (a sync.Once in
	// lazyCredsOpener) using the FIRST open's context, and oauth2 keeps
	// that context for every later token refresh. A context this function
	// cancels on return would then make every later open and read in the
	// whole process fail with "context canceled" once this call's timeout
	// (or its caller's deadline) passes — proven with blobx.Open on a
	// cancelled context, then a read. Opening itself does no network I/O
	// (the credentials load is lazy), so there is nothing here for a
	// timeout to bound; the read below is where a flaky network can hang.
	b, err := layerBucketOpener(ctx, bucketURL)
	if err != nil {
		// isUnreachable is checked on the raw error, exactly as the read
		// failure below does: only when the bucket cannot be reached at
		// all does the cache stand in (decision L13), a open failure is no
		// different from a read failure here. Anything else (including a
		// 403 opening the bucket, or credentials Open could not find)
		// goes through bucketErrFor, which both names what was being done
		// ("the repo settings of %s") and reports access denied as
		// "no access", not a generic remote failure.
		if isUnreachable(err) && ours {
			return fromCache(unreachableNote)
		}
		return unread(bucketErrFor(bucketURL, "opening the bucket", "the repo settings of "+project, err))
	}
	defer b.Close()
	rctx, rcancel := context.WithTimeout(ctx, layerBucketTimeout)
	text, gen, err := layerRead(rctx, b)
	rcancel()
	switch {
	case err == nil:
	case errors.Is(err, blobx.ErrNotExist):
		dropCache()
		return foundLayer{}, nil
	case errors.Is(err, blobx.ErrTooLarge):
		// Always an error, in both strict and lenient mode (unlike
		// unread's other failures): an object too large to read is
		// present and published, never "no layer", and never silently
		// swallowed by a lenient command.
		return foundLayer{}, userErr("%s is over the %d KiB limit; ask an operator to publish it again (fugaro config publish)", where, config.ReposMaxBytes>>10)
	case isUnreachable(err) && ours:
		return fromCache(unreachableNote)
	default:
		return unread(bucketErrFor(bucketURL, "reading "+config.ReposKey, "the repo settings of "+project, err))
	}
	l, err := parse(text, where)
	if err != nil {
		dropCache()
		return foundLayer{}, err
	}
	if !keep {
		_ = localcfg.SaveReposCache(getenv, project, localcfg.SharedCacheEntry{GCPProject: gcp, Bucket: bucketName, Generation: gen, CheckedAt: now, YAML: string(text)})
	}
	return foundLayer{Layer: l, Where: where, Generation: gen, CheckedAt: now}, nil
}

// resolveFugaroYAML resolves data, a checkout's fugaro.yaml, exactly as the
// runner will (decision L16): over the repo settings findLayer finds for
// it. Every in-checkout command goes through here.
func resolveFugaroYAML(ctx context.Context, data []byte, lc *localcfg.Config, o layerOptions) (resolvedFile, error) {
	var fl foundLayer
	if o.Found != nil {
		fl = *o.Found
	} else {
		var err error
		if fl, err = findLayer(ctx, getenvOS, data, lc, o, time.Now()); err != nil {
			return resolvedFile{}, err
		}
	}
	cfg, res, ps := config.Resolve(data, fl.Layer)
	if fl.Unknown {
		own := slices.DeleteFunc(slices.Clone(ps), func(p config.Problem) bool { return p.Code == config.CodeNeedsLayer })
		if len(own) < len(ps) {
			ps = append([]config.Problem{fl.problem()}, own...)
		}
	}
	return resolvedFile{Cfg: cfg, Res: res, Layer: fl, Problems: ps}, nil
}

// layerRoutes are the two route tables an in-checkout command reads when a
// repo settings applies: routes, the repository's runs' own with the checkout
// layer's claude_models merged in (config.ApplyClaudeClaims, design
// mixed-credentials.md §4 and P8), and claimed, the owner's whole table with
// those same claimed models written over it. Without them a pin the layer
// claims is refused here as "no provider serves it" while the same run
// succeeds in the cloud. Never lc.Providers itself: the project config on disk
// carries no claim.
//
// "The repository's runs' own" is runner.ProvidersFor's filter — the entries
// whose allow_data_to names repo, exactly what runner.ProvidersEnv writes into
// the job's FUGARO_MODEL_PROVIDERS — and not the whole installation table. The
// merge is a rule over the routes the table it is handed holds (a claim may
// only extend a route the owner defined, and the result must not collide with
// another route), so merging over the unfiltered table judged claims against
// routes this repository's runs never carry: a claim colliding only with an
// entry the repository is not allowed to use halted validate while the run
// resolved the same claim happily. The run's own merge is the same two steps
// over the same table — runner.resolveConfig: config.ClaimsOnRoutes, then
// config.ApplyClaudeClaims — and both use the shared helpers, so the two
// cannot disagree about a claim either way.
//
// Which table a rule takes is which question it asks. The *routing* rules take
// routes: a pin is routed, and its background derived, exactly as the run's own
// table would derive it (claudePins, over the run's own table, which is where
// EffectiveBackground's "a provider serves the coder" is decided). Everything
// that names a provider or reads an entry's allow_data_to takes claimed,
// because a table the filter has already dropped this repository's other routes
// from cannot answer the question those rules exist for: CheckProviderPolicy
// asks which entry claims a pin *and* whether that entry's allow_data_to names
// this repository, and over the filtered table the second half is always yes —
// so a pin served by a route this repository may not use read "is not a Claude
// model and no provider serves it: providers are set by the owner in the
// project config", sending the operator to write a provider that already
// exists instead of to list the repository in its allow_data_to. claimed is the
// owner's table as the owner wrote it — base_url, auth, secret and
// allow_data_to per entry, the entries the run does not carry included — with
// the layer's claims written into the entries it does. The *prices* stay
// lc.Providers' for both — the claim-blind table the run's own environment
// builds, since FUGARO_MODEL_PROVIDERS never carries a claim — so a claimed ID
// is priced by the operator's model_prices and never by the catalog, and
// validate can never accept a pin the run would refuse as unpriced (P4, P11).
//
// A layer that did not apply (nil, or no claim) returns lc.Providers for both,
// and so does a merge the rules refuse — an undefined provider name, an empty
// list, a pattern collision: the problems are returned instead, because the run
// would not start either and no rule may judge a route table that was refused.
//
// The one rule that is validate's own rather than a run's is the P8 refusal of
// a claim naming a provider the *installation* config does not define: the
// filter above drops such a name like any other route this repository does not
// carry, and this command holds the whole table, which is where that name can
// be told apart from one written for another repository (config.
// UnknownClaimNames, over lc.Providers).
func layerRoutes(lc *localcfg.Config, l *config.ProjectRepos, repo string) (routes, claimed map[string]config.ModelProvider, problems []config.Problem) {
	if lc == nil {
		return nil, nil, nil
	}
	claims := config.ClaudeClaimsOf(l)
	if len(claims) == 0 {
		return lc.Providers, lc.Providers, nil
	}
	carried := runner.ProvidersFor(lc.Providers, repo)
	merged, ps := config.ApplyClaudeClaims(carried, config.ClaimsOnRoutes(carried, claims))
	if len(ps) > 0 {
		return lc.Providers, lc.Providers, ps
	}
	if ps := config.UnknownClaimNames(lc.Providers, claims); len(ps) > 0 {
		return lc.Providers, lc.Providers, ps
	}
	return merged, claimsOverCarried(lc.Providers, merged), nil
}

// claimsOverCarried is the owner's whole table with merged's models written
// over the entries merged carries: every entry the run has keeps the owner's
// own base_url, auth, secret and allow_data_to and gains the layer's claimed
// models, and every entry the run does not carry is left exactly as the owner
// wrote it. It is the table the rules that name a provider read (layerRoutes),
// and it may not be replaced by the merge itself: those rules want each entry's
// own allow_data_to, which runner.ProvidersFor has already rewritten to `[repo]`
// for every entry it kept, and has dropped the others for not naming it.
//
// A claim that names a route this repository does not carry is not written
// anywhere in it: the run's own table has no such entry either, ClaimsOnRoutes
// drops the claim (a run cannot tell such a name from one nothing defines), and
// this table answers what a run of this repository carries.
func claimsOverCarried(providers, merged map[string]config.ModelProvider) map[string]config.ModelProvider {
	out := maps.Clone(providers)
	for name, p := range merged {
		orig, ok := out[name]
		if !ok {
			continue // impossible: merged is built from this table
		}
		orig.Models = p.Models
		out[name] = orig
	}
	return out
}

// parseCheckoutFugaroYAML is config.Parse for a checkout's fugaro.yaml over
// its repo settings, for the commands that want only the config and its
// problems. A failure to read the layer is one problem.
func parseCheckoutFugaroYAML(ctx context.Context, data []byte, lc *localcfg.Config) (*config.Config, []config.Problem) {
	return parseCheckoutFugaroYAMLWith(ctx, data, lc, layerOptions{Lenient: true})
}

func parseCheckoutFugaroYAMLWith(ctx context.Context, data []byte, lc *localcfg.Config, o layerOptions) (*config.Config, []config.Problem) {
	rf, err := resolveFugaroYAML(ctx, data, lc, o)
	if err != nil {
		return nil, []config.Problem{{Path: "repo settings", Message: oneLineCLI(err.Error())}}
	}
	return rf.Cfg, rf.Problems
}

// readReposFile reads a repo settings file the user names (--project-layer
// FILE): config.ReadRegular, the one reader of an untrusted path in this
// codebase (readFugaroYAML is its other caller) — never a symlink, which
// could name any file the user can read, nor a FIFO or a device, which
// could block the read or never end; at most config.ReposMaxBytes, checked
// before the file is opened. A missing file is os.ErrNotExist.
func readReposFile(path string) ([]byte, error) {
	return config.ReadRegular(path, config.ReposMaxBytes)
}

// layerProblemsText is ps as one line.
// onlyRetiredPaths is the paths of ps when every one of them is a retired key,
// which `fugaro update` takes out of the layer itself; false otherwise.
func onlyRetiredPaths(ps []config.Problem) (string, bool) {
	paths := make([]string, 0, len(ps))
	for _, p := range ps {
		if p.Code != config.CodeRetiredRefused {
			return "", false
		}
		paths = append(paths, p.Path)
	}
	return strings.Join(paths, ", "), len(paths) > 0
}

func layerProblemsText(ps []config.Problem) string {
	msgs := make([]string, len(ps))
	for i, p := range ps {
		msgs[i] = p.String()
	}
	return strings.Join(msgs, "; ")
}

// projectLayerBucketNote is why lc's repo settings is neither read nor
// published, or "": the layer lives only in the default-named runs bucket.
func projectLayerBucketNote(lc *localcfg.Config) string {
	if want := "fugaro-runs-" + lc.GCPProject; lc.RunsBucketName() != want {
		return fmt.Sprintf("the repo settings needs the default runs bucket name %s (this installation's is %q), so none applies", want, lc.RunsBucketName())
	}
	return ""
}
