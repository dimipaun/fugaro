package cli

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/image"
	"github.com/dimipaun/fugaro/internal/imagebake"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/repourl"
	"github.com/dimipaun/fugaro/internal/task"
)

// openCatalogProvider is OpenProvider, a seam for the copy a catalog build
// makes before it submits: a repository-sourced definition is read with the
// project's existing credentials, which a test has no account for, so it
// hands the copy a file-backed provider here.
var openCatalogProvider = OpenProvider

// runImageBuildCatalog is `fugaro image build`: with a catalog published, the
// entry the operator named (or every entry that has a Dockerfile) is built,
// and a project that has published none has nothing to build — the
// per-workflow path this used to fall back on is gone (D3817).
func runImageBuildFromCatalog(cmd *cobra.Command, name string, o imageBuildOptions) error {
	ctx := cmd.Context()
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	// What this session is, as the managed door reads it: the owner at their
	// own terminal and a coding agent's session are the two the gate is read
	// for, a pipe is not judged (openBuildManaged), and --json never reaches
	// this far (runImageBuild refuses it for a Cloud Build).
	conds := initflow.Conditions{Terminal: stdinIsTerminal(cmd.InOrStdin()), JSON: o.asJSON, Agent: agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin()))}
	env, err := openBuildCloud(ctx, o)
	if err != nil {
		return err
	}
	cat, catErr := effectiveCatalog(ctx, env)
	if catErr != nil {
		// The published node is what says whether the project has a catalog,
		// so a node this machine cannot read is said out loud rather than
		// taken for an empty catalog.
		fmt.Fprintf(cmd.ErrOrStderr(), "fugaro: warning: could not read the project's published policy (%s), so this machine's own configuration is what says whether the project has an image catalog\n", oneLine(catErr.Error()))
	}
	if cat != nil && len(cat.Entries) > 0 {
		defer env.Close()
		for _, w := range env.lc.Warnings() {
			fmt.Fprintf(cmd.ErrOrStderr(), "fugaro: warning: %s\n", w)
		}
		return runImageBuildCatalog(cmd, o, env, cat, name, conds)
	}
	// A project that has published none has nothing to build, and no
	// fallback of its own any more (D3817): every entry is the project's, so
	// the refusal names the way to one. The cloud this read opened is closed
	// again rather than passed on, which is what leaves it as it stands.
	env.Close()
	if name != "" {
		return userErr("this project has no image catalog, so there is no entry %s to build: fugaro image add %s writes one, and image_name: points a workflow at it", pluginwire.Printable(name), pluginwire.Printable(name))
	}
	if o.ref != "" {
		return refWithoutASource()
	}
	return userErr("this project has published no image catalog: fugaro image add writes an entry, and image_name: points a workflow at it")
}

// runImageBuildCatalog submits one Cloud Build per entry of cat (D1144):
// each reads the Dockerfile the entry's source resolved to and this command
// copied into the project's bucket, builds it with the checkout's
// repository's provider credential, and promotes the image into the
// installation's shared registry (D1152). The build runs as the project's
// build identity (B6), which is the installation's account and not the
// repository's: an entry may name repositories whose build account the
// retirement of their roots has destroyed, so the account a catalog build
// runs as has to outlive them. No definition the entry's own text holds is
// handed a secret (B9, D2311): such an entry is refused at publish if it asks
// for one, and a build handed none cannot satisfy a mount the refusal failed
// to read. The credential reaches the build step only for a definition that
// bakes (gcp.CatalogBuildSpec.Baked), whose bake stage clones at
// FUGARO_COMMIT — that build step is the last to read the credential, so the
// request keeps the secret and the volume on it.
//
// Every entry is its own repository's, and this command stands anywhere: the
// repository an entry builds in is the project's own assignment
// (infra.CatalogRepos, the read the nightly check is deployed with), the source
// is that repository's own ref read through the credential the installation
// holds for it, and a directory that is that repository's checkout pins its own
// HEAD instead (D3811). So no entry is another directory's and a build from a
// scratch directory is an ordinary build: the refusal that named a directory's
// build account (catalogBuildWrongRepo) is reachable from no arm here any more,
// and stays for the nightly check's own guard and for the plugin's pin on it.
//
// conds is the reading runImageBuildFromCatalog refused on — the terminal,
// --json and the coding agent's marker — and it is passed rather than read
// again so that the session this arm was admitted for and the session its
// refusal is scoped to are one reading of the same facts.
func runImageBuildCatalog(cmd *cobra.Command, o imageBuildOptions, env *cloudEnv, cat *config.Catalog, name string, conds initflow.Conditions) error {
	ctx := cmd.Context()
	lc := env.lc
	// Building a catalog entry builds the project's own image (F19's catalog),
	// and the entry it builds is read from this machine's config: the build is
	// the project admin's. The per-workflow build beside it is the repository's
	// own and is not this gate's (D1900 keeps it off entirely).
	if err := accessGateProject(ctx, lc, nil, "nothing was built", "building a catalog entry"); err != nil {
		return err
	}
	// Which repository each entry builds in is the project's own answer, read
	// exactly as the nightly check reads it, so a build from anywhere and the
	// check job can never disagree about whose build an entry is (D3811). It is
	// read from cat, the catalog this command resolved, so a project whose
	// catalog is published and whose config states none still assigns it.
	at, err := catalogAssignments(lc, cat)
	if err != nil {
		return userErr("%v", err)
	}
	// --repo, resolved once against the project's own repositories: the
	// repository an entry's build runs in is the project's assignment and not
	// this directory's (D3811), so --repo selects among the entries rather than
	// saying whose build this is.
	only, err := repoArg(ctx, o.cloud, o.repo)
	if err != nil {
		return err
	}
	// --ref pins the git ref an entry's source repository is read at, and only
	// a Dockerfile entry's source is read out of one: a named entry whose source
	// is an inline definition or a prebuilt reference has no ref to pin, and
	// saying so beats the "no repository builds it" refusal the assignment gives
	// further down for an entry that names no repository at all. It is asked
	// before entries() for that reason. A whole-catalog pass pins the ref for
	// the Dockerfile entries it has and passes the others over, as it does for
	// every other thing that decides a build.
	if o.ref != "" && name != "" {
		if e, ok := catalogEntryNamed(cat, name); ok && e.Source.Kind != config.SourceDockerfile {
			return userErr("--ref pins the git ref an entry's source is read at, and %s' source is no repository's Dockerfile: drop --ref", pluginwire.Printable(name))
		}
	}
	entries, err := (catalogBuildRequest{name: name, only: only, noSmoke: o.noSmoke}).entries(cmd, lc, cat, at)
	if err != nil {
		return err
	}
	// Whether this command builds anything at all: an entry a prebuilt image
	// answers is only smoked, and a command that submits nothing but smokes
	// reads no credential, opens no provider, copies no Dockerfile and pushes
	// nothing. What is read only for a build is read only when one is in the
	// set, so a smoke is not refused over a build's own inputs.
	builds := slices.ContainsFunc(entries, func(e config.Entry) bool { return e.Source.Kind != config.SourceImage })
	// The directory this command stands in, read only for the entries it is
	// their own repository's: a checkout of an entry's repository pins that
	// entry's build to its HEAD. A directory that is not one of the entries'
	// repositories is a build from anywhere (D3811) — the shape of the
	// 2026-12-06 failure, `fugaro update` run from a scratch directory — and is
	// not read for at all.
	checkout := catalogDirAt(ctx)
	// What this invocation submits, one target per entry: the entry, the
	// repository the project's own assignment builds it in, and whether this
	// directory is that repository's checkout (D3811).
	targets := catalogTargets(at, entries, checkout, o.ref)
	// There is one base kind (config.Bases holds it alone, and every workflow
	// reports it), so no base here is any workflow's: a catalog image is built
	// FROM an arbitrary base by its own Dockerfile (D1151), and this one is
	// the base the build itself runs on.
	kind := config.BaseKind
	base := o.base
	if base == "" {
		base = lc.BaseImage(kind)
	}
	if base == "" {
		if base, err = image.BaseRef(Version); err != nil {
			return userErr("%v", err)
		}
	}
	// The base image reaches the build's FROM line as it stands, and the
	// build step runs on it: a reference under the installation's
	// remote (pull-through) repository that is not a pin this tool wrote is
	// refused here, not taken as the operator's own image (the per-workflow
	// path's rule, design §3.6, §10.7).
	host, err := infra.RegistryHost(lc)
	if err != nil {
		return userErr("%v", err)
	}
	for _, k := range slices.Sorted(maps.Keys(lc.BaseImages)) {
		if foreignProxyRef(lc.BaseImages[k], host, k, baseOwner(lc)) {
			return foreignProxyRefusal("the base image for "+k, lc.BaseImages[k], host, k, baseOwner(lc))
		}
	}
	if foreignProxyRef(base, host, kind, baseOwner(lc)) {
		return foreignProxyRefusal("the base image for "+kind, base, host, kind, baseOwner(lc))
	}
	if note := buildRecordNote(lc); note != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "fugaro: warning: %s\n", note)
	}
	// The commit a build is pinned to when the entry names no context, for the
	// entries this directory is their own repository's: that checkout's HEAD. A
	// build reads one object and resolves no ref of its own (PIC3's copy
	// answers with bytes and no commit), so the operator's commit is what this
	// submission states, and what the image's revision label and the entry's
	// record then carry. Every other entry states what was read for it instead
	// — the entry repository's own ref, or the commit its copy resolved
	// (catalogBuildCommit) — and an entry that names a context states the commit
	// its copy resolved (D1395), below.
	//
	// A build of an entry that names no context clones exactly the commit it
	// states — the clone step fetches it by id, the definition having been read
	// at it — so a commit the remote does not have is a billable build that
	// fails on the fetch two minutes in, after a definition was copied and a
	// lease taken. It is refused here instead: before the credential, the copy,
	// the lease and the submission, all of which come later. A prebuilt entry's
	// run is the smoke of its own reference and clones nothing, a context
	// entry's build is pinned to the commit its copy resolved (D1395), and an
	// entry built from anywhere is pinned to a commit read off the remote
	// itself, so none of them is refused over this checkout's HEAD.
	var head string
	if slices.ContainsFunc(targets, func(t catalogTarget) bool { return t.pinsTheCheckoutHead() }) {
		if head, err = gitRead(ctx, checkout.root, "rev-parse", "HEAD"); err != nil {
			return userErr("reading the checkout's commit: %v", err)
		}
		if err := refuseUnpushedCommit(ctx, checkout.root, head); err != nil {
			return err
		}
	}
	// The smoke a prebuilt entry runs is the tools tier alone: the checkout's
	// own spec (SpecForCloud) is about a container this command built — it
	// checks the repository's checkout, the hardening and the versions the
	// build stamped — and none of it holds for a reference somebody else
	// published. What such a reference can be asked is whether the critical
	// tools are there, which is the whole of a smoke-only run.
	prebuiltSelftest, err := json.Marshal(image.SelftestSpec{ToolsOnly: true, Tools: "critical"})
	if err != nil {
		return userErr("%v", err)
	}
	// The bake this build may compose into an entry's Dockerfile (the image
	// setup skill's bake step, IS8b): the project's repo-to-image map and its
	// bake switch, read the way the catalog itself was read for this command —
	// this machine's own project config over the published node's (D1906,
	// D1901) — and under the same rule for a node that cannot be read, which
	// the warning above has already said out loud. Nothing here is decided per
	// entry: which repository a build bakes is the checkout this command is
	// running in, and each entry only answers whether it is that repository's
	// image.
	published, _, _ := env.policy.read(ctx, lc)
	var publishedBake *bool
	var publishedCloneURLs map[string]string
	if published != nil {
		publishedBake, publishedCloneURLs = published.BakeRepos, published.CloneURLs
	}
	// The map is read by provider (L11): the effective map is repo_images when
	// the project or the node holds one, and the legacy bare-name map otherwise
	// (R2), so the bake reads a repository's key — and a key at another provider
	// is skipped rather than baked from a guess.
	effective, fromRepoImages := lc.RepoImagesEffective(published)
	imageMap := effective
	var legacyMap map[string]string
	if !fromRepoImages {
		imageMap, legacyMap = nil, effective
	}
	bakeRepos := lc.BakeReposEffective(publishedBake)
	// The project's repositories, each resolved to where it clones from: the map
	// is what says which repositories the entry being built serves, and the bake
	// of each of them needs the slug its checkout is written at and the URL it
	// clones from. A repository the project records no provider for, or whose
	// provider and name make no slug or URL this build could clone — the case of
	// a config written by hand — is not one of these, and the map putting it on
	// an entry is refused by name rather than baked from a URL this command
	// would have to guess (imagebake.Decide).
	//
	// The blocks a repository is read out of are keyed by two spellings, and both
	// are canonical: `repos` by the repository alone (task.CanonicalRepo,
	// "acme/app"), and `clone_urls` and `repo_images` by the provider and the
	// repository together (projectpolicy.Canonical, "github/acme/app", which is
	// the key each block is published under and the key its own validation holds
	// every entry to). A lookup that mixed them would read every repository as
	// one the project gives no URL, which is not an error anywhere: CloneURL
	// answers the provider's usual host for "", so the build would clone from a
	// URL the project did not choose.
	cloneURLs := lc.CloneURLsEffective(publishedCloneURLs)
	var projectRepos []imagebake.Repo
	for name, r := range lc.Repos {
		canonical, err := task.CanonicalRepo(name)
		if err != nil || r.Provider == "" {
			continue
		}
		slug, err := task.Slug(r.Provider, canonical)
		if err != nil {
			continue
		}
		key, err := projectpolicy.Canonical(r.Provider, canonical)
		if err != nil {
			continue
		}
		url, err := repourl.CloneURL(r.Provider, canonical, cloneURLs[key])
		if err != nil {
			continue
		}
		projectRepos = append(projectRepos, imagebake.Repo{
			Repo: canonical, Key: key, Slug: slug, URL: url, Branch: cmp.Or(r.BaseBranch, "main"),
		})
	}
	// What the map and the switch decide, and what they do not (imagebake.
	// Decide): every repository the map puts on an entry is baked into that
	// entry's image when the image is one this build's own repository runs, so an
	// installation that maps nothing composes nothing at all — byte-for-byte the
	// definition it had. An update writes a definition only to stage a behind
	// entry's branch head, and composes back the checkout stage the copy already
	// bakes (stageHead), so no bake arrives until a build an operator runs.
	// What repository a bake is composed for is decided per entry below, in the
	// loop: the repository a build bakes is the one whose checkout this directory
	// is, and only an entry that repository's own jobs run is baked. A build from
	// anywhere composes none — the map is the only evidence a build has about a
	// repository but the one it stands in (O3 (b), D3811) — and a copy that
	// carried one loses it, which noteBakeDropped says out loud.
	//
	// The image is spelled from the host the installation's registries are
	// under and not from a region of this command's own, so a build pushes
	// exactly where a job's catalog image is pulled from, whichever one the
	// local config names (infra's catalogImage reads the same host).
	region, ok := strings.CutSuffix(host, "-docker.pkg.dev/"+lc.GCPProject)
	if !ok {
		return userErr("registry host %s is not <region>-docker.pkg.dev/<project>", host)
	}
	registry := host + "/" + gcp.SharedRegistryRepoID()
	b, err := gcp.NewBuilder(ctx, env.gcp, lc.BuildRegion())
	if err != nil {
		return remote(err)
	}
	// A smoke-only run pushes nothing, so the registry it never touches is not
	// read for it: a project whose shared registry is missing can still smoke
	// a prebuilt reference, and refusing that over a registry it does not use
	// would make the smoke the one thing a broken installation cannot check.
	if builds {
		switch exists, err := b.RegistryExists(ctx, registry); {
		case errors.Is(err, gcp.ErrRegistryUnchecked):
			fmt.Fprintf(cmd.ErrOrStderr(), "fugaro: warning: could not check that the shared image registry %s exists (%s); submitting the build anyway: if the registry is missing, the build fails when it pushes\n", registry, oneLine(err.Error()))
		case err != nil:
			return remote(err)
		case !exists:
			return userErr("project %s has no shared image registry %s, where a catalog image is pushed. fugaro update creates it: run that from this checkout first", lc.GCPProject, registry)
		}
	}
	// The plan this command is about, in one value: every entry this invocation
	// builds is named in it, so what the person is shown (the banner below) and
	// what each build's document carries are one plan (image_build_managed.go).
	// The fields each entry fills in for itself are the repository it builds in
	// and the slug that repository is stored under (D3811): the rest is the
	// whole invocation's, and one banner is what the person reads for it.
	entryNames := make([]string, len(entries))
	for i, e := range entries {
		entryNames[i] = e.Name
	}
	what := catalogBuildBanner(entries, lc.Build.MachineType, gcp.BuildIdentityEmail(lc.GCPProject), registry)
	plan := buildPlan{
		Entries: entryNames, Kind: kind, Base: base,
		Account: gcp.BuildIdentityEmail(lc.GCPProject), Registry: registry, Machine: lc.Build.MachineType,
		What: what,
	}
	// What this command is about to build, printed once for the whole
	// invocation: the banner the typed confirmation used to show under it. What
	// bounds the builds now is the lease taken per entry below, and in a managed
	// project each entry is judged and recorded on its own (admitEntry), which
	// is why the gate's own sentence is printed per entry rather than here.
	fmt.Fprintf(cmd.ErrOrStderr(), "fugaro: %s\n", what)
	m := openBuildManaged(ctx, env, conds)
	// The copies are written only after each entry's lease is taken, below:
	// like the layer copy the per-workflow path writes, a build no cap has room
	// for must leave no trace in the bucket.
	rb, err := env.recordBucket(ctx)
	if err != nil {
		return remote(err)
	}
	// What this build reads out of a repository, once per repository however
	// many entries name it: the environment and opener the copy's
	// definition is read through (catalogProviderEnv). It is read at the
	// entry that needs it rather than once for the command, because a build from anywhere reads as many
	// repositories as its entries name (D3811) and each of them carries its own
	// credential. An entry the gate or the lease refuses therefore reads none —
	// the copy that verdict is about is what needs one — and so does an entry
	// read out of the project's own state in the repository the command stands
	// in. The terminal fact is the command's own stdin, so the helper's
	// coding-agent refusal asks the same question openBuildManaged asked above.
	//
	// The opener is memoized per repository: a definition read out of the
	// project's own state opens no provider of its own, so it must not seed the
	// memo the entries that do open one share.
	readings := map[string]repoReading{}
	readRepo := func(t catalogTarget) (repoReading, error) {
		var out repoReading
		if !t.readsRepository() {
			return out, nil
		}
		if r, ok := readings[t.spec.Slug]; ok {
			out.opener, out.hint = r.opener, r.hint
			return out, nil
		}
		rs := t.repoSpec()
		provEnv, hint, err := catalogProviderEnv(ctx, cmd.ErrOrStderr(), lc, rs, true, os.Getenv, stdinIsTerminal(cmd.InOrStdin()), nodePolicy(ctx, &env.policy, lc))
		if err != nil {
			return out, err
		}
		opener, err := openRepoProvider(openCatalogProvider, provEnv, repoServiceURL(lc, rs.Name), catalogDockerfileRead, func(w string) {
			fmt.Fprintf(cmd.ErrOrStderr(), "fugaro: warning: %s\n", w)
		})
		if err != nil {
			return out, userErr("%v", err)
		}
		out.opener, out.hint = opener, hint
		readings[t.spec.Slug] = out
		return out, nil
	}
	// This command's run (D1352, D1354): one step per entry built, and one log
	// under this command's own name, both opened at the first entry that
	// proceeds — after the confirmation above and this entry's own judgement by
	// the gate — so a run refused before that point keeps no log, not even an
	// empty one.
	//
	// rep is the run the steps print through: the one the caller handed in
	// (o.run), or this command's own, opened below. It is what makes `fugaro
	// apply`'s catalog build one of its own run's steps, in its own run's one
	// log, rather than a second `image-build` run opened beside it — and a run
	// handed in belongs to its caller, so it is never closed here (that
	// command's own defer closes it). began is "a step of this run has begun",
	// which is what the two refusals below read: a borrowed run is open before
	// the first entry proceeds, and a refusal before that point is still the
	// whole of what the command says (D1354).
	var sr *stepRun
	rep := o.run
	var began bool
	defer func() {
		if sr != nil {
			sr.close()
		}
	}()
	// One price lookup for the whole command: every entry's lease is priced
	// from the same catalog read (buildPricerCache's own note).
	pricers := &buildPricerCache{}
	// The repositories these builds' leases moved away from: each target's own,
	// whose per-repository family a release behind charged them under. This
	// command's reclaim gives an abandoned lease left there back, so the move to
	// the project's key orphans nothing (D3811, D3812).
	leaseSlugs := catalogLeaseSlugs(targets)
	for _, t := range targets {
		e := t.entry
		// What this build's own plan carries is this target's repository: an
		// entry's source and the repository its build runs in are one and the
		// same repository whatever directory this command was run from, so a
		// plan naming it passes every rule buildRules states (D3811).
		tp := plan
		tp.Repo, tp.Slug, tp.Origin = t.spec.Repo, t.spec.Slug, t.spec.Repo
		// The gate's own answer about THIS entry, read and judged here rather
		// than once per command (D1013, D1024): the kill switch is read before
		// this build, and the verdict is spent by the record this build writes
		// after its submission. It comes before the lease and the copy so that
		// an entry the gate refused leaves no trace in the bucket.
		if err := m.admitEntry(ctx, cmd, conds, cat, e, tp); err != nil {
			if !began {
				// Nothing of this run has run yet, so there is no account to
				// end: the refusal is the whole of what the command says
				// (D1354).
				return err
			}
			// An earlier entry of this run was built, so the account is open
			// and its closing line is this run's verdict: a command that exits
			// non-zero may not end on a "Done" (G3). The entry the gate refused
			// is the step the run failed on.
			return failStep(rep.rep, rep.rep.Step(e.Name), err)
		}
		// T8's lease, taken before anything of this build is written: the copy
		// below is what the build reads, and a build no cap has room for is
		// refused before the bucket learns there was one. What the lease
		// reserved is settled after the build, and given back when the
		// submission failed. It is charged to the project's key, the same key
		// the record uses (budget.CatalogBuildLeasesSlug, D3812), because an
		// entry is the project's and its build is submitted as the project's own
		// identity: the figure is the same whichever directory this command was
		// run from and whichever repository the entry's inputs live in (D3811).
		// The refusal names no repository for the same reason (image_cost.go's
		// repoDailyCommand), and leaseSlugs' families are reclaimed beside it so
		// the move leaves none of these builds' leases behind.
		lease, err := openBuildLease(ctx, cmd.ErrOrStderr(), lc, "", budget.CatalogBuildLeasesSlug, leaseSlugs, pricers)
		if err != nil {
			if !began {
				return err
			}
			return failStep(rep.rep, rep.rep.Step(e.Name), err)
		}
		var source catalogBuildSource
		if rep == nil {
			sr = stepRunFor(cmd, "image-build", cmd.OutOrStdout())
			rep = sr
		}
		began = true
		step := rep.rep.Step(e.Name)
		// The build's own progress is the run's output and the log's, and the
		// sentence this command has always printed on stdout is the step's own
		// line now: one line per entry on the default view, the detail in the
		// log (D1352, D1354). A run whose log could not be opened keeps printing
		// its progress where it always did (G5, G8).
		w := streamOut(rep.rep, rep.log, cmd.ErrOrStderr())
		// What the request is named from and what it carries is the same value
		// either way; the two arms differ in everything a build adds to it. A
		// prebuilt entry's run is the smoke of the reference the entry names
		// (F10/IS11): nothing is copied, nothing is built, nothing is pushed,
		// and the request is submitted with none of a build's own inputs,
		// which CatalogBuildSpec.checkPrebuilt refuses one by one.
		// The address of the service this build's credential step asks for the
		// entry's git credential (IS8, D3330): the installation's own record of
		// it. A Dockerfile entry whose installation records none is refused here
		// and not submitted, for the same reason: the request names no secret
		// any more, so a build without the address would hold no credential at
		// all and fail at its credential step long after it was billed. A
		// prebuilt entry clones nothing and carries no address (checkPrebuilt
		// reads neither).
		serviceURL := configuredCredentialsServiceURL(lc)
		if e.Source.Kind != config.SourceImage && serviceURL == "" {
			return failStep(rep.rep, step, withLease(userErr("a catalog entry's build clones its source through the installation's credentials service, and this config records no address for it (credentials_service.url): the request names no secret at all, so a build submitted without the address would hold no credential and fail at its credential step long after it was billed. Run %s at the installation's own checkout — that records the service's address — and then run this again", selfCommand()+" update"), lease.release(ctx)))
		}
		spec := gcp.CatalogBuildSpec{
			Entry: e.Name, Slug: t.spec.Slug,
			ServiceAccount: gcp.BuildIdentityEmail(lc.GCPProject), MachineType: lc.Build.MachineType,
			Bucket: lc.RecordBucketURL(), NoSmoke: o.noSmoke,
			CredentialsServiceURL: serviceURL,
			// The project's leak-scan allowances that cover this entry (issue
			// #5146): the scan step runs the embedded rules plus these, so a
			// public sample a dependency ships does not refuse the entry. They
			// come from the catalog this command resolved — the same one the
			// nightly rebuild's spec carries — so the two agree.
			ScanAllow: config.ScanAllowForEntry(cat.ScanAllow, e.Name),
			// The entry's own downloads: the build fetches them and its record
			// carries their digest, which the nightly check compares.
			Downloads: e.Downloads,
			// The record carries the template this build ran, so a release that
			// changes how catalog images are built reaches the entry the next
			// time the check reads it (F33, D1402).
			TemplateSalt: gcp.TemplateSalt(Version),
			// The base-image epoch this binary builds under, which the record
			// carries: a change to the base image's own files moves the epoch,
			// and every entry built before it is rebuilt eagerly (D3446).
			Epoch: imagecheck.BaseEpoch,
		}
		if e.Source.Kind == config.SourceImage {
			spec.Prebuilt, spec.Selftest = e.Source.Image, prebuiltSelftest
		} else {
			key, err := config.CatalogDockerfileKey(e.Name)
			if err != nil {
				return failStep(rep.rep, step, withLease(userErr("%v", err), lease.release(ctx)))
			}
			// The bake this entry's definition may carry, decided here where the
			// entry's name is: every repository the project's map puts on it, and
			// only for an entry this command's own repository runs (imagebake.
			// Decide). A build from anywhere composes none — it stands in no
			// repository whose jobs the entry could be judged for, and the map is
			// the only evidence a build has about any repository but the one it
			// stands in (O3 (b), D3811) — so such an entry is copied as its own
			// repository holds it, byte for byte. A build whose source --ref
			// pins is copied the same way: this checkout is another ref's, and a
			// stage composed from it would clone a commit the entry was never
			// read at.
			var bakePlan imagebake.Plan
			if t.own() && t.ref == "" && t.checkoutCfg() != nil {
				if own, ok := catalogOwnBakeRepo(projectRepos, t.spec.Repo); ok {
					bakePlan = imagebake.Decide(imagebake.Request{
						Entry:     e.Name,
						Repo:      own,
						Reference: bakeReference(t.checkoutCfg(), cat, t.spec.Slug, catalog.Backend(lc.Backend())),
						Map:       imageMap, LegacyMap: legacyMap, Bake: bakeRepos,
						Repos: projectRepos,
					})
				}
			}
			noteBakePlan(cmd, e.Name, bakePlan)
			// What the entry's definition is read through is this target's own
			// repository's provider — its own environment, its own secret, its own
			// service address (catalogProviderEnv), opened here at the entry that
			// needs it and not once for the command.
			reading, err := readRepo(t)
			if err != nil {
				return failStep(rep.rep, step, withLease(err, lease.release(ctx)))
			}
			ent := t.source(head)
			progress, endProgress := contextProgress(cmd.ErrOrStderr(), ent.Source.Repo)
			src, dropped, err := writeCatalogDockerfileProgress(ctx, rb, reading.opener, t.spec.Provider, ent, bakePlan, progress)
			endProgress()
			if err != nil {
				// A provider opened without the credential its environment did
				// not carry fails here with its own sentence, which is left
				// exactly as it is; the hint says where the token actually is
				// and what reading it needs (catalogProviderEnv). No other
				// failure carries it: providers.ErrNoCredential is only ever the
				// missing token.
				if reading.hint != "" && errors.Is(err, providers.ErrNoCredential) {
					return failStep(rep.rep, step, withLease(fmt.Errorf("%w%s", err, reading.hint), lease.release(ctx)))
				}
				return failStep(rep.rep, step, withLease(throttledRebuild(err), lease.release(ctx)))
			}
			// The copy lost the checkout a previous build composed into it, if
			// any: the plan above is this build's own bake and says nothing
			// about a copy it composes none into, and a job of the entry finds
			// no checkout in the image from this build on.
			if dropped != "" {
				noteBakeDropped(cmd.ErrOrStderr(), lc, e.Name, dropped)
			}
			// A test seam between the copy above and the read-back below
			// (catalogCopyRace): another publisher's copy of this entry can
			// land in that window, which is what the check the read-back ends
			// with refuses.
			catalogCopyRace(ctx, rb, e)
			// What the build pins and records is the copy itself: its bytes and
			// its object generation, read back from the one object the build
			// reads, so the request states what the bucket holds and not what
			// this process resolved a moment earlier.
			data, gen, err := rb.Read(ctx, key)
			if err != nil {
				return failStep(rep.rep, step, withLease(remote(err), lease.release(ctx)))
			}
			sum := sha256.Sum256(data)
			imageRef, err := gcp.SharedCatalogImage(region, lc.GCPProject, e.Name)
			if err != nil {
				return failStep(rep.rep, step, withLease(userErr("%v", err), lease.release(ctx)))
			}
			// The commit this build is pinned to, resolved here because an entry
			// written in this project's own state has no copy to read one out of
			// (catalogTarget.commit).
			commit, err := t.commit(ctx, head, reading, src)
			if err != nil {
				return failStep(rep.rep, step, withLease(throttledRebuild(err), lease.release(ctx)))
			}
			spec.GitProvider, spec.RepoURL, spec.BaseBranch = t.spec.Provider, t.repoURL(), cmp.Or(t.spec.BaseBranch, "main")
			spec.GitUser, spec.GitHubAppID = t.spec.GitUser, t.appID()
			spec.Base, spec.Image = base, imageRef
			spec.Definition = gcp.CatalogDefinition{SourceCommit: commit, Generation: gen, SHA256: hex.EncodeToString(sum[:])}
			source = catalogBuildSource{Entry: e.Name, Repo: cmp.Or(e.Source.Repo, t.spec.Repo), Branch: t.source(head).Source.Branch, Why: catalogWhyBranchHead}
			if t.pinsTheCheckoutHead() {
				source.Why = catalogWhyCheckoutHead
				source.Branch, _ = gitRead(ctx, checkout.root, "rev-parse", "--abbrev-ref", "HEAD")
			}
			// The copy is the definition the build runs, so what it bakes is
			// read from the copy's own bytes and not from the plan above: the
			// clone step clones the checkouts its stages copy
			// (gcp.CatalogBuildSpec.Baked).
			if spec.Baked, err = catalogBakedRepos(data, e.Name); err != nil {
				return withLease(userErr("%v", err), lease.release(ctx))
			}
			// An entry that names a context carries the identity the copy
			// staged beside the Dockerfile: the commit both were read at, and
			// the digest of the tree the build runs on. The two are read back
			// from the bucket, like the definition's own generation and bytes
			// above, so the request states what the build will find rather than
			// what this process resolved a moment earlier. The record's
			// source_commit is that same commit and not the checkout's: the
			// definition was read at it (D1395), and the two fields are one
			// commit under two names so a reader can tell which is which
			// (D1400). An entry with no context keeps the checkout's commit and
			// stages no such object (F23).
			if e.Source.Context != "" {
				commitKey, err := config.CatalogContextCommitKey(e.Name)
				if err != nil {
					return withLease(userErr("%v", err), lease.release(ctx))
				}
				hashKey, err := config.CatalogContextHashKey(e.Name)
				if err != nil {
					return withLease(userErr("%v", err), lease.release(ctx))
				}
				stagedCommit, _, err := rb.Read(ctx, commitKey)
				if err != nil {
					return withLease(remote(err), lease.release(ctx))
				}
				stagedHash, _, err := rb.Read(ctx, hashKey)
				if err != nil {
					return withLease(remote(err), lease.release(ctx))
				}
				// The three reads above are three objects and not one, so what
				// they answered is checked against what this command staged
				// before any of it reaches the request: a definition read here
				// beside another publisher's commit and digest would be built
				// on a context it was never resolved with.
				if err := refuseMixedCatalogCopy(e, src, data, string(stagedCommit), string(stagedHash)); err != nil {
					return withLease(err, lease.release(ctx))
				}
				spec.Context = e.Source.Context
				spec.ContextCommit, spec.ContextSHA256 = string(stagedCommit), string(stagedHash)
				spec.Definition.SourceCommit = spec.ContextCommit
			}
			source.Commit = spec.Definition.SourceCommit
			// The smoke is rendered from the commit this build bakes — the
			// entry's own where it names a context, the checkout's HEAD
			// otherwise — because the smoke checks the baked checkout against
			// the commit the spec names (image.checkCheckout): one rendered
			// from the checkout's HEAD for a context entry would fail unless
			// the operator happened to be standing on the source branch's head.
			// It is rendered from the workflows of the repository this build
			// stands in where that is the entry's own, and otherwise from the
			// entry's repository's own workflow name: a smoke states which
			// workflow's checks the image must pass, and only this directory
			// holds that repository's config to read them out of (D3811).
			smokeCfg, smokeWorkflow := t.smokeSource()
			// Whether the definition bakes a checkout decides the smoke's
			// shape, not only its directory: an entry baking none drops the
			// checkout and mise checks, so turning baking off does not leave
			// every dockerfile entry unbuildable on a checkout that was never
			// put in the image (SpecForCloud, #5148).
			bakedDir, baked := imagebake.BakedDir(data)
			smoke, err := image.SpecForCloud(smokeCfg, smokeWorkflow, spec.Definition.SourceCommit, t.repoURL(), baked && builds)
			if err != nil {
				return withLease(userErr("%v", err), lease.release(ctx))
			}
			// The smoke reads the checkout where this image actually put it: a
			// composed definition bakes at imagebake.BakedDir, and a smoke still
			// looking at /work/repo would fail the build this command just
			// composed -- or, worse, pass on a checkout the image never baked.
			if bakedDir != "" && builds {
				smoke.RepoDir = bakedDir
			}
			selftestJSON, err := json.Marshal(smoke)
			if err != nil {
				return withLease(userErr("%v", err), lease.release(ctx))
			}
			spec.Selftest = selftestJSON
		}
		res, err := b.SubmitCatalog(ctx, spec)
		switch {
		case errors.Is(err, gcp.ErrBadBuildSpec):
			return failStep(rep.rep, step, withLease(userErr("%v", err), lease.release(ctx)))
		case err != nil:
			return failStep(rep.rep, step, withLease(remote(err), lease.release(ctx)))
		}
		if o.submitted != nil {
			// Before anything waits for the build: a machine waiting on the
			// entry's lease reads this ID to ask whether the build it names is
			// still running (UP2, D3465), and it is only useful while the
			// build runs.
			o.submitted(res.ID)
		}
		from := ""
		if source.Commit != "" {
			from = " from " + shortSha(source.Commit)
			func() {
				rep.rep.Pause()
				defer rep.rep.Resume()
				fmt.Fprintln(cmd.ErrOrStderr(), source.Line())
			}()
		}
		// The submission IS the write this build's record is about: once it is
		// out the build happened and keeps billing, so the record is written
		// whatever the wait after it did (D1014 on a write that cannot leave a
		// trail). A record that could not be written is the failure the person
		// reads, and the day still counts what the build spent: the build is
		// out and nothing here can take it back.
		//
		// Waited is false here and that is what this path's own sentence asks
		// for: this return happens before the wait below, in both modes, so the
		// whole reservation is what the day counts — the same figure a --no-wait
		// build's settle records, and for the same reason (buildLease.settle).
		// Settling it as a build this command watched would record the moment
		// between the submission and this failure at the lease's minute rate and
		// give the rest of the reservation back, which is money the build Cloud
		// Build is running is spending and headroom under the caps for a loop of
		// builds that fail here.
		// The sentence that names this build, built before anything after the
		// submission can fail — the record and the settle below are both of
		// them, and with --no-wait nothing waited for the build either, so
		// nothing else in this run will say which one it is (G8: what a failure
		// has to be read with, on the screen and in the log).
		submitted := fmt.Sprintf("submitted Cloud Build build %s of %s; log: %s", oneLine(res.ID), oneLine(res.Image), oneLine(res.LogURL))
		if err := m.recorded(ctx); err != nil {
			return failStep(rep.rep, step, withLease(err, lease.settle(ctx, false)), submitted)
		}
		if !o.noWait {
			fmt.Fprintf(w, "fugaro: Cloud Build build %s of %s submitted; log: %s\n", oneLine(res.ID), oneLine(res.Image), oneLine(res.LogURL))
			done, waitErr := b.Wait(ctx, res.ID, 0)
			if done.Image == "" {
				done.Image = res.Image
			}
			if done.LogURL == "" {
				done.LogURL = res.LogURL
			}
			res = done
			if waitErr != nil {
				// Watched only when the build really ended: a wait that failed
				// on a status read, or on a cancelled context, leaves a build
				// that may still be running, and the whole reservation is what
				// the day counts for one (buildLease.settle, and the same
				// decision image.go makes for its own wait). A build that
				// stopped at its leak scan prints the findings it refused,
				// under the failure line (scanReportContext).
				return failStep(rep.rep, step, withLease(remote(waitErr), lease.settle(ctx, gcp.TerminalStatus(done.Status))), scanReportContext(res, e.Name)...)
			}
		}
		// The lease closes before the step is reported done: a settle that
		// fails is the command's exit, and a command that exits non-zero may not
		// end on a "Done" (G3). The build stays named by it either way.
		if err := lease.settle(ctx, !o.noWait); err != nil {
			return failStep(rep.rep, step, err, submitted)
		}
		// A prebuilt entry is smoked and never built, and the sentence says so:
		// what the run produced is the digest of the reference the entry names,
		// which is what its record then carries and what the doctor check reads
		// back (doctor_layer.go). The reference is spelled as the entry spells
		// it — there is no ":latest" of this command's own to trim.
		prebuilt := e.Source.Kind == config.SourceImage
		switch {
		case o.noWait:
			what := "of"
			if prebuilt {
				what = "smoking"
			}
			step.Done(fmt.Sprintf("submitted Cloud Build build %s %s %s%s; log: %s", oneLine(res.ID), what, oneLine(res.Image), from, oneLine(res.LogURL)))
		case res.Digest == "":
			// SUCCESS covers the promotion, so the content tag and latest
			// are there; only the digest report is missing.
			if prebuilt {
				step.Done(fmt.Sprintf("smoked %s, digest unknown: Cloud Build reported no digest for the reference (Cloud Build build %s)", oneLine(res.Image), oneLine(res.ID)))
			} else {
				step.Done(fmt.Sprintf("built %s%s, digest unknown: Cloud Build reported no pushed image (Cloud Build build %s)", oneLine(res.Image), from, oneLine(res.ID)))
			}
		case prebuilt:
			step.Done(fmt.Sprintf("smoked %s (Cloud Build build %s)", oneLine(refAtDigest(res.Image, res.Digest)), oneLine(res.ID)))
		default:
			step.Done(fmt.Sprintf("built %s%s (Cloud Build build %s)", oneLine(refAtDigest(strings.TrimSuffix(res.Image, ":latest"), res.Digest)), from, oneLine(res.ID)))
		}
	}
	return nil
}

// commitCheckRemoteTimeout bounds the remote read below: a remote that does not
// answer must not hold a command that is otherwise ready to submit, and the
// read is a small one (one ref advertisement) wherever the host does answer.
const commitCheckRemoteTimeout = 20 * time.Second

// scanReportContext is the lines a failed leak scan prints under the step that
// stopped the build: the rule, the path inside the image and the severity of
// each finding, and never a value a rule matched (the report carries none).
// nil for a build that stopped anywhere else, so a passing scan or another
// step's failure prints nothing new. A build that stopped at the scan whose
// report could not be read back says so with the build's log link — the real
// cause — rather than reading as a scan that refused nothing.
//
// The path comes from the image's own filesystem, which the repository's
// Dockerfile controls, so each line goes through oneLine: a control sequence a
// crafted filename carries must not reach the terminal or the run log.
func scanReportContext(res gcp.BuildResult, entry string) []string {
	if !res.ScanFailed {
		return nil
	}
	if lines := image.ScanFindingLines(image.ParseScanFindings(res.ScanReport)); len(lines) > 0 {
		safe := make([]string, len(lines))
		for i, line := range lines {
			safe[i] = oneLine(line)
		}
		return append(safe, "not a secret? fugaro image allow add <rule> '<path-regex>' --entry "+oneLine(entry))
	}
	return []string{"the scan's findings could not be read back; its log is at " + oneLine(res.LogURL)}
}

// refuseUnpushedCommit refuses a build whose clone cannot fetch the commit it
// is pinned to. The clone step fetches that commit by id, so a commit the
// remote does not have is a build Cloud Build bills and fails: the owner hit
// exactly this on 2026-11-23, running `fugaro image build go` on a branch with
// a local wip commit, where nothing had been force-pushed and the failing
// build said one had. The refusal asks nothing and waits for nothing
// (CLAUDE.md, Fugaro asks for nothing): it names the commit and the two ways
// out.
func refuseUnpushedCommit(ctx context.Context, root, commit string) error {
	// Only a definite no refuses: a remote this machine cannot read is not an
	// answer about the commit, and refusing over it would refuse a build that
	// would have worked.
	if found, known := commitOnRemote(ctx, root, commit); !known || found {
		return nil
	}
	return userErr("the commit %s exists only in this checkout, and a build clones the commit it is pinned to rather than a branch: push the branch, or switch to a pushed commit (git switch main && git pull --ff-only)", commit)
}

// commitOnRemote reports whether the checkout's remote has commit, so that a
// clone of it can fetch the commit a build names, and whether the question was
// answered at all.
//
// The checkout's own remote-tracking refs answer first, and without the
// network: a commit one of refs/remotes/origin/* contains is on the remote
// however far back in that branch's history it sits, and this is the state a
// checkout it was pushed from is in.
func commitOnRemote(ctx context.Context, root, commit string) (found, known bool) {
	if out, err := gitRead(ctx, root, "branch", "-r", "--contains="+commit); err == nil && out != "" {
		return true, true
	}
	// Nothing local contains it, which is not an answer on its own: the branch
	// it is on may have been pushed from another checkout, or fetched into this
	// one without a remote-tracking ref of it (a pull request's head). So the
	// remote's own refs settle it — and an answer that did not come back is not
	// evidence about the commit, so a remote this machine cannot read leaves
	// the build to fail on its own terms rather than refusing one that would
	// have worked.
	found, err := remoteHasCommit(ctx, root, "origin", commit)
	if err != nil {
		return false, false
	}
	return found, true
}

// remoteHasCommit asks the remote itself whether it publishes commit as a ref
// (git ls-remote: a read of the refs, and no write into the checkout). It is a
// var because a command test's fixture has no remote git can reach; its error
// is inconclusive rather than an answer (commitOnRemote).
var remoteHasCommit = func(ctx context.Context, root, remote, commit string) (bool, error) {
	rctx, cancel := context.WithTimeout(ctx, commitCheckRemoteTimeout)
	defer cancel()
	out, err := gitRead(rctx, root, "ls-remote", "--quiet", remote)
	if err != nil {
		return false, err
	}
	return remotePublishes(out, commit), nil
}

// remotePublishes reports whether git ls-remote's output has commit as a ref:
// one "<sha>\t<ref>" line per ref, a peeled annotated tag's line included, so
// a branch or a tag pointing at the commit answers.
func remotePublishes(out, commit string) bool {
	for _, line := range strings.Split(out, "\n") {
		if sha, _, _ := strings.Cut(line, "\t"); sha == commit {
			return true
		}
	}
	return false
}

// catalogBuildRequest is what one invocation asks for: the entry the operator
// named ("" for every entry), the repository --repo narrows the entries to
// ("" for all of them), and whether --no-smoke was passed.
type catalogBuildRequest struct {
	name    string
	only    string
	noSmoke bool
}

// entries is the entries one command submits: the one the operator named, or
// every entry this project's catalog has that a repository this project records
// can build. Which repository that is is the project's own assignment
// (catalogAssignments: infra.CatalogRepos, the read the nightly check is
// deployed with), never this directory's, so a build from anywhere and the
// check cannot disagree about whose build an entry is (D3811).
//
// An entry a prebuilt image answers has nothing to build but is not passed over
// either -- its run is the smoke of that reference against the runtime contract
// (F10/IS11) -- so a name asks for the smoke. --no-smoke asks for a build
// without its smoke, and a prebuilt entry has nothing else: one named with it is
// refused, and a whole-catalog pass passes it over.
//
// A named entry no repository this project records can build is refused with
// the fix (catalogNoRepo); a whole-catalog pass says in one line that it goes on
// without it. --repo narrows a whole-catalog pass silently, because a person
// filtering a list reads the list's own lines, and refuses a name it does not
// cover, because a person who named an entry and a repository got neither.
func (r catalogBuildRequest) entries(cmd *cobra.Command, lc *localcfg.Config, cat *config.Catalog, at map[string]infra.CatalogCheckRepoSpec) ([]config.Entry, error) {
	if r.name != "" {
		e, ok := catalogEntryNamed(cat, r.name)
		if !ok {
			return nil, userErr("this project's image catalog has no entry %s: fugaro image ls lists the entries it has", pluginwire.Printable(r.name))
		}
		spec, assigned := at[e.Name]
		if !assigned {
			return nil, catalogNoRepo(lc, e)
		}
		if err := catalogBuildEntryGuard(e, spec.Repo, r.noSmoke); err != nil {
			return nil, err
		}
		if r.only != "" && !sameRepo(spec.Repo, r.only) {
			return nil, userErr("the catalog entry %s is built in the repository %s, and --repo names %s: name no --repo to build the entries one repository builds",
				pluginwire.Printable(e.Name), pluginwire.Printable(spec.Repo), pluginwire.Printable(r.only))
		}
		return []config.Entry{e}, nil
	}
	buildable := make([]config.Entry, 0, len(cat.Entries))
	prebuilt, unassigned := 0, 0
	for _, e := range cat.Entries {
		spec, assigned := at[e.Name]
		switch {
		case !assigned:
			unassigned++
			fmt.Fprintf(cmd.ErrOrStderr(), "note: no repository this project records can build the catalog entry %s; passing it over\n", pluginwire.Printable(e.Name))
		case r.only != "" && !sameRepo(spec.Repo, r.only):
		case e.Source.Kind == config.SourceImage && r.noSmoke:
			prebuilt++
			fmt.Fprintf(cmd.ErrOrStderr(), "note: the catalog entry %s is the prebuilt image %s, and --no-smoke leaves a smoke-only entry nothing to submit; passing it over\n",
				pluginwire.Printable(e.Name), pluginwire.Printable(e.Source.Image))
		default:
			buildable = append(buildable, e)
		}
	}
	if len(buildable) == 0 {
		why := "nothing to build: no entry of this project's image catalog is built in a repository this project records"
		switch {
		case prebuilt > 0 && unassigned == 0:
			why = "nothing to build: every entry of this project's image catalog is a prebuilt image, and --no-smoke leaves one nothing to submit"
		case r.only != "":
			why = "no catalog entry of this project builds in " + pluginwire.Printable(r.only) + ": name no --repo to build every entry this project records"
		}
		return nil, userErr("%s: fugaro image ls lists the entries this project has", why)
	}
	return buildable, nil
}

// catalogAssignments is which repository of this project builds each catalog
// entry: infra's own read, the one the nightly check is deployed with, keyed by
// the entry the assignment names (infra.CatalogCheckRepoSpec.Entries). An entry
// this map has none of is one no repository this project records can build --
// its source names a repository the project does not record, or one whose root
// leaves it with no workflow or no provider credential (catalogcheck). A GitHub
// repository recording no App ID is assigned like any other: the App ID is the
// credential's own fact and never the assignment's.
//
// The catalog it assigns is cat, the one this command holds (effectiveCatalog):
// this machine's own when its config states one and the published node's
// otherwise. infra's own readers take the local config's catalog alone
// (catalogCheckFor reads ImageCatalogEffective(nil)), so a machine whose config
// states no catalog would leave every published entry unassigned and refuse it
// as one no repository builds, where the checkout path built it. The read is
// handed cat the way localcfg's keep rule already reads it -- a copy of the
// config whose own catalog is cat -- and cat is that same rule's answer, so
// which catalog the assignment and the entries are read from cannot differ.
func catalogAssignments(lc *localcfg.Config, cat *config.Catalog) (map[string]infra.CatalogCheckRepoSpec, error) {
	eff := *lc
	eff.ImageCatalog = cat
	repos, err := infra.CatalogRepos(&eff)
	if err != nil {
		return nil, err
	}
	out := map[string]infra.CatalogCheckRepoSpec{}
	for _, r := range repos {
		for _, name := range r.Entries {
			out[name] = r
		}
	}
	return out, nil
}

// catalogNoRepo is the refusal of a named entry the project's own assignment
// leaves unassigned. The entry's source repository is the whole answer for an
// entry read out of one: a repository the project does not record at all is
// told to be recorded, and one it records is told what its root is missing. An
// entry written in the project's own state names no repository and is refused
// for that.
//
// A GitHub repository recording no App ID is not a reason to be here. The App
// ID is the credential's own fact and not the assignment's: D3813's read mint
// takes it from the service's own record of the repository, the spec does not
// require it, and the environment may name it. So this refusal never says the
// App ID is the fix, and the assignment names the repository.
func catalogNoRepo(lc *localcfg.Config, e config.Entry) error {
	repo := e.Source.Repo
	if repo == "" {
		return userErr("no repository this project records builds %s, an entry written in this project's own state: run %s update in a checkout",
			pluginwire.Printable(e.Name), selfCommand())
	}
	for name := range lc.Repos {
		if !sameRepo(name, repo) {
			continue
		}
		return userErr("the repository %s cannot build the catalog entry %s: its root needs a workflow and a provider credential, which %s update applies",
			pluginwire.Printable(repo), pluginwire.Printable(e.Name), selfCommand())
	}
	return userErr("the catalog entry %s is read from %s, which is not a repository this project records: apply its root with %s update in its checkout",
		pluginwire.Printable(e.Name), pluginwire.Printable(repo), selfCommand())
}

// catalogDir is the directory this command stands in, read once for the
// whole invocation: the repository it is a checkout of ("" when there is none),
// then its root, its parsed config (nil when it has none to read) and the URL
// its origin names. Only the entries that repository builds are read out of it
// (catalogTarget.own); every other entry is built from anywhere (D3811).
//
// It is empty for a resolution marked withoutCheckout, whatever directory it
// runs in: such a caller has no checkout to read (checkoutRoot).
type catalogDir struct {
	repo string
	root string
	url  string
	cfg  *config.Config
}

func catalogDirAt(ctx context.Context) catalogDir {
	if checkoutless(ctx) {
		return catalogDir{}
	}
	repo := repoAtHand(ctx)
	if repo == "" {
		return catalogDir{}
	}
	url, _ := originURL(ctx)
	return catalogDir{repo: repo, root: checkoutRoot(ctx, repo), url: url, cfg: checkoutConfig(ctx, repo)}
}

// own is whether this directory is a checkout of repo: the one case a build
// states the commit the person is standing on and composes a bake.
func (c catalogDir) own(repo string) bool {
	return c.repo != "" && repo != "" && sameRepo(c.repo, repo)
}

// workflow is the first of the checkout's workflows in sorted order, "" when it
// has none: one workflow's name is what a smoke spec is rendered for, and a
// repository that declares several is read the way the deploy reads it (its
// first, sorted).
func (c catalogDir) workflow() string {
	if c.cfg == nil {
		return ""
	}
	names := slices.Sorted(maps.Keys(c.cfg.Workflows))
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// catalogOwnBakeRepo is the project's own record of repo, as the bake keys it
// and clones it: the imagebake.Repo the command built for every repository this
// project records (projectRepos). A repository whose provider, slug, key or URL
// the project cannot state is not one of them, and an entry built there composes
// no bake rather than one this command would have to guess.
func catalogOwnBakeRepo(repos []imagebake.Repo, repo string) (imagebake.Repo, bool) {
	wire, err := task.CanonicalRepo(repo)
	if err != nil {
		return imagebake.Repo{}, false
	}
	for _, r := range repos {
		if r.Repo == wire {
			return r, true
		}
	}
	return imagebake.Repo{}, false
}

// repoReading is what one repository's credential and provider were read as:
// the opener the copy's definition is read through (nil for a build that reads
// nothing there) and the sentence to append to the provider's own "is not set"
// failure (catalogProviderEnv).
type repoReading struct {
	opener gitprov.Opener
	hint   string
}

// catalogTarget is one entry this invocation submits, with the repository the
// project's own assignment builds it in (D3811) and the directory the command
// stands in. It is the whole of what the loop needs to know about where a build
// happens; the entry itself says nothing about it.
type catalogTarget struct {
	entry config.Entry
	spec  infra.CatalogCheckRepoSpec
	co    catalogDir
	// ref is the git ref the entry's source is read at, "" for the entry
	// repository's default branch (D3811): --ref's own value, one for the whole
	// invocation, because one command's entries are read at one ref.
	ref string
}

// catalogTargets pairs every entry with its assignment, in the catalog's own
// order.
func catalogTargets(at map[string]infra.CatalogCheckRepoSpec, entries []config.Entry, co catalogDir, ref string) []catalogTarget {
	out := make([]catalogTarget, 0, len(entries))
	for _, e := range entries {
		out = append(out, catalogTarget{entry: e, spec: at[e.Name], co: co, ref: ref})
	}
	return out
}

// catalogLeaseSlugs is the repositories these builds' leases moved away from:
// each target's own repository, whose per-repository lease family a release
// behind charged a catalog build under. The command's reclaim closes an
// abandoned lease left there too, so moving the key to the project's (D3812)
// orphans nothing (D3811).
func catalogLeaseSlugs(targets []catalogTarget) []string {
	var out []string
	for _, t := range targets {
		if s := t.spec.Slug; s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// source is the entry this target's definition is read and copied from: the
// entry itself, with --ref pinned as its source branch. Every reader of an
// entry's source -- catalog.Resolve for the Dockerfile and the context, and so
// the commit the copy resolved -- reads it from here, so the copied definition,
// the recorded commit and the baked checkout cannot disagree about the ref the
// build states (D3811). A Dockerfile built in its own checkout at HEAD is read
// at that HEAD, so the copy and the commit the build pins are one commit even
// when the entry names a branch whose head is another.
func (t catalogTarget) source(head string) config.Entry {
	e := t.entry
	switch {
	case t.ref != "":
		e.Source.Branch = t.ref
	case t.pinsTheCheckoutHead() && e.Source.Kind == config.SourceDockerfile:
		e.Source.Branch = head
	}
	return e
}

// repoSpec is the repository this entry is built in, as infra's own readers
// take it. The secret is the repository's own copy -- gcp.SecretID(slug,
// logical), the container a repository's jobs mount (infra.Repo's SecretIDs) --
// which is the copy catalogProviderEnv's own readers already name for the same
// repository, so the credential this command reads a definition with and the
// one the submitted build clones with are one ID by construction.
//
// GitHubAppID is appID's, the assignment's own field or the environment's when
// the project records none -- so the provider this command reads the Dockerfile
// with and the clone that build runs are named from one answer. Left out, every
// GitHub entry's read stopped at the provider open, on FUGARO_GITHUB_APP_ID is
// not set, however well the project knew the ID.
//
// BuildServiceAccountEmail is empty, which is what a repository the catalog
// covers has today: infra empties it for a repository with no derived image of
// its own (infra.Repo), and a catalog build runs as the project's own build
// identity (B6, D2301).
func (t catalogTarget) repoSpec() infra.RepoSpec {
	rs := infra.RepoSpec{
		Name:        t.spec.Repo,
		Provider:    t.spec.Provider,
		Slug:        t.spec.Slug,
		GitHubAppID: t.appID(),
		Secrets:     map[string]string{},
	}
	if logical, ok := infra.GitSecret(t.spec.Provider); ok {
		rs.Secrets[logical] = gcp.SecretID(t.spec.Slug, logical)
	}
	return rs
}

// appID is the GitHub App ID this entry's build is named with: the repository's
// own field in the project's record (the assignment's, infra.catalogCheckRepo),
// and FUGARO_GITHUB_APP_ID only when the project records none --
// repoGitHubAppID's order exactly. So the ID this command reads the Dockerfile
// with and the ID the build it submits clones as are one answer, and a project
// that records none is still named from an automation's environment.
//
// With neither named, the ID is empty: the spec does not require one
// (gcp.CatalogBuildSpec.check), D3813's read mint needs none from the caller,
// and a GitHub mint that really does need one is the build's own credential
// step to report -- the service refuses a call that names none.
func (t catalogTarget) appID() string {
	return cmp.Or(t.spec.GitHubAppID, os.Getenv(providers.EnvGitHubAppID))
}

// own is whether this directory is the checkout of the repository the entry is
// built in.
func (t catalogTarget) own() bool { return t.co.own(t.spec.Repo) }

// pinsTheCheckoutHead is whether this target's build is pinned to this
// directory's HEAD: an entry built in this checkout that names no context and
// is not a prebuilt reference. A prebuilt entry's run is the smoke of that
// reference and clones nothing, an entry that names a context is pinned to the
// commit its copy resolved (D1395), and an entry whose source --ref pins is
// read at that ref and not at what the person is standing on, so none of them
// is refused over this checkout's HEAD.
func (t catalogTarget) pinsTheCheckoutHead() bool {
	return t.ref == "" && t.own() && t.entry.Source.Kind != config.SourceImage && t.entry.Source.Context == ""
}

// readsRepository is whether this build opens a provider over the entry's
// repository at all: a Dockerfile source is read out of it, an inline source
// built outside its checkout is only labelled with that repository's ref, and
// a prebuilt reference and an entry written in this project's own state in its
// own checkout read nothing.
func (t catalogTarget) readsRepository() bool {
	switch t.entry.Source.Kind {
	case config.SourceImage:
		return false
	case config.SourceDockerfile:
		return true
	}
	return !t.own()
}

// repoURL is where this build clones its source from: the checkout's own origin
// where this directory is the entry's repository -- the URL the person's clone
// actually reads, which is the one a clone from Cloud Build has to reach -- and
// the project's record of it otherwise (infra's CatalogCheckRepoSpec.RepoURL).
func (t catalogTarget) repoURL() string {
	if t.own() && t.co.url != "" {
		return t.co.url
	}
	return t.spec.RepoURL
}

// checkoutCfg is the config of the checkout this command stands in, nil when
// there is none or it is not the entry's repository: the workflow references
// both a bake and a smoke are read from are facts only a checkout of the
// entry's own repository has.
func (t catalogTarget) checkoutCfg() *config.Config {
	if !t.own() {
		return nil
	}
	return t.co.cfg
}

// smokeSource is the config and the workflow name this build's smoke spec is
// rendered for: the checkout's own where this directory is the entry's
// repository, and otherwise a spec that names the entry's workflow alone. A
// smoke states which workflow's checks the image must pass, and no directory
// but the entry's own repository holds the config to read them out of (D3811);
// the entry repository's recorded workflow name is the one fact every
// directory has (infra's CatalogCheckRepoSpec.Workflow).
func (t catalogTarget) smokeSource() (*config.Config, string) {
	if cfg := t.checkoutCfg(); cfg != nil && t.co.workflow() != "" {
		return cfg, t.co.workflow()
	}
	return &config.Config{Workflows: map[string]config.Workflow{t.spec.Workflow: {}}}, t.spec.Workflow
}

// commit is the commit this build is pinned to and records. A build in the
// entry's own checkout that names no context states that checkout's HEAD,
// exactly as it always has: the person's commit is what the revision label and
// the record carry, and the clone fetches it by id (refuseUnpushedCommit
// refuses one the remote does not have).
//
// Every other build states what its copy resolved -- the commit the definition
// and the context were read at (D1395) -- and an entry written in this
// project's own state resolves that ref here, because its copy names no commit
// at all: the entry repository's head is the one commit this command has for a
// definition that names no repository of its own.
func (t catalogTarget) commit(ctx context.Context, head string, r repoReading, src catalog.Resolved) (string, error) {
	switch {
	case t.pinsTheCheckoutHead():
		return head, nil
	case src.Commit != "":
		return src.Commit, nil
	}
	return catalog.ResolveRef(ctx, r.opener, t.spec.Provider, catalogRefProbe(t))
}

// catalogRefProbe is the entry a ref read is asked about for a source that
// names none: catalog.ResolveRef reads a Dockerfile source's ref, and an entry
// written in this project's own state names no repository, no path and no
// branch. The path is the one such an entry's copy would take in the bucket
// (config.CatalogDockerfileKey), so a repository or a branch this read cannot
// resolve is refused in the same words the read would give anywhere else. A
// --ref is the branch this probe names, which is the ref the read is asked
// about.
func catalogRefProbe(t catalogTarget) config.Entry {
	return config.Entry{Name: t.entry.Name, Source: config.Source{
		Kind:   config.SourceDockerfile,
		Repo:   t.spec.Repo,
		Path:   ".fugaro/" + t.entry.Name + ".Dockerfile",
		Branch: t.ref,
	}}
}

// catalogEntryGuardKind is the one rule both paths that submit a catalog entry
// answer to, as a value rather than a sentence: an entry a prebuilt image
// answers has nothing to build (its run is the smoke of that reference), and
// an entry whose Dockerfile is another repository's is built from that
// repository's checkout or not at all. The rule is one function so the
// scheduled path cannot drift from the manual one; the two answer it with
// different routes, because the person reading is in a different place — a
// checkout, where running from the other repository's checkout is the fix, or
// the nightly job's log, where fugaro update is.
type catalogEntryGuardKind int

const (
	catalogEntryBuildable catalogEntryGuardKind = iota
	catalogEntryPrebuilt
	catalogEntryOtherRepo
)

func catalogEntryGuardOf(e config.Entry, repo string) catalogEntryGuardKind {
	switch {
	case e.Source.Kind == config.SourceImage:
		return catalogEntryPrebuilt
	case e.Source.Kind == config.SourceDockerfile && !sameRepo(e.Source.Repo, repo):
		return catalogEntryOtherRepo
	}
	return catalogEntryBuildable
}

// catalogBuildEntryGuard is the manual path's refusal, for the entries a
// submission can leave out: the operator is at a checkout, so the route it
// names for another repository's entry is the other repository's. A prebuilt
// entry is admitted — its run is the smoke — unless --no-smoke asks for it,
// which would leave a run with nothing in it.
func catalogBuildEntryGuard(e config.Entry, repo string, noSmoke bool) error {
	switch catalogEntryGuardOf(e, repo) {
	case catalogEntryPrebuilt:
		if noSmoke {
			return userErr("the catalog entry %s is the prebuilt image %s, and the smoke of that reference is the whole of its run: --no-smoke would submit nothing", pluginwire.Printable(e.Name), pluginwire.Printable(e.Source.Image))
		}
	case catalogEntryOtherRepo:
		return catalogBuildWrongRepo(e, repo)
	}
	return nil
}

// catalogBuildWrongRepo is the refusal of one entry that this directory cannot
// build: its Dockerfile is another repository's, or there is no checkout here
// at all, and a build submitted from here runs as this directory's build
// account rather than that repository's. It is typed so the update's images
// stage can pass the entry over rather than fail on it (catalogOutcome).
func catalogBuildWrongRepo(e config.Entry, repo string) error {
	from := cmp.Or(e.Source.Repo, repo, "another repository")
	return &ExitError{Code: ExitUserError, Err: catalogOtherRepoError{fmt.Errorf("the catalog entry %s is built from %s's Dockerfile, and a build from here would use this directory's credential: run it from %s's checkout",
		pluginwire.Printable(e.Name), pluginwire.Printable(from), pluginwire.Printable(from))}}
}

// catalogOtherRepoError marks catalogBuildWrongRepo's refusal.
type catalogOtherRepoError struct{ error }

// repoAtHand is owner/name of the repository the working directory is a
// checkout of, "" when there is none: no git checkout, or an origin remote
// that names no repository. It is originRepo without the refusal, because the
// catalog skip is about a directory that is not the entry's checkout and a
// directory with no checkout at all is that case rather than an error.
func repoAtHand(ctx context.Context) string {
	out, err := gitCmd(ctx, ".", "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	repo, ok := repoFromOrigin(strings.TrimSpace(string(out)))
	if !ok {
		return ""
	}
	return repo
}

// catalogEntryNamed is the entry of cat named name, if it has one. The name
// came from the command line, so it is compared as given: a catalog cannot
// hold another spelling of it (config.ValidateCatalog's allowlist).
func catalogEntryNamed(cat *config.Catalog, name string) (config.Entry, bool) {
	for _, e := range cat.Entries {
		if e.Name == name {
			return e, true
		}
	}
	return config.Entry{}, false
}

// catalogBuildBanner is what a catalog build says it does: the entries it
// submits one build per, the machine each runs on, the account and the registry
// they push to. An entry a prebuilt image answers is smoked and never built, so
// a set that holds one says what that run is. It is printed once for the whole
// invocation, and the same sentence is the What of every entry's document
// (admitEntry), so what the person read and what the gate judged are one plan.
func catalogBuildBanner(entries []config.Entry, machineType, account, registry string) string {
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name
	}
	what := "the catalog entry " + names[0]
	if len(names) > 1 {
		what = fmt.Sprintf("%d catalog entries (%s)", len(names), strings.Join(names, ", "))
	}
	head := fmt.Sprintf("submits a Cloud Build for %s on %s, as %s: ", what, machineType, account)
	builds := slices.ContainsFunc(entries, func(e config.Entry) bool { return e.Source.Kind != config.SourceImage })
	prebuilt := slices.ContainsFunc(entries, func(e config.Entry) bool { return e.Source.Kind == config.SourceImage })
	switch {
	case !builds:
		return head + "each run smoke-tests the prebuilt image its entry names against the runtime contract, records the digest it smoked, and builds and pushes nothing"
	case !prebuilt:
		return head + "each build reads the Dockerfile copied into the project's bucket, smoke-tests the candidate and promotes the image into " + registry + " and records it"
	default:
		return head + "each Dockerfile entry's build reads the Dockerfile copied into the project's bucket, smoke-tests the candidate and promotes the image into " + registry + " and records it, and each prebuilt entry is smoke-tested against the runtime contract alone"
	}
}

// bakeReference is the catalog entry the checkout's own jobs run, "" when they
// run none or a different one each: a repository whose jobs run an entry runs
// that entry's image whatever the project's map says (T1 reading (b)), so the
// bake belongs in that entry's image and not in this one.
//
// The entry is the deploy's own answer to the same question, because the bake
// belongs in the image the repository's jobs actually start — a checkout baked
// into an image they never pull is work nobody reads. catalog.JobImage is the
// one resolver internal/infra's imageRequest asks for the deployed job's image,
// asked here without the project's map, so what it names is the entry the
// workflow's own reference or the catalog's default gives it. A pin (image_name:) and a workflow's own needs:
// are both references, which is what F4 and T1 (b) call them: reading only the
// pin would bake a repository that declares needs: into the entry the map puts
// it on, an image its own jobs never start.
//
// Naming the entry is not the same as baking into it: imagebake.Decide still
// asks the project's map to put this repository on that entry and to put no
// other repository there, because the map is the only evidence a build has
// about any repository but the checkout's own (O3 (b)) — the reference says
// which image this repository's jobs start, and the map is what a build can
// read about the rest.
//
// A workflow that runs the base image or a shared dependency layer names no
// entry and is skipped: such a job holds no repository source and a checkout
// baked for it would be read by nobody. A workflow the rule cannot answer —
// a pin the catalog does not hold, no default and no covering candidate —
// contributes nothing, and a bake is not the place to guess: what such a
// workflow runs is what fugaro validate and the job spec's own refusals
// settle, before a build is composed at all.
func bakeReference(cfg *config.Config, cat *config.Catalog, slug string, be catalog.Backend) string {
	names := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(cfg.Workflows)) {
		sel, err := catalog.JobImage(catalog.ImageRequest{Catalog: cat, Canonical: slug, Workflow: cfg.Workflows[name], Backend: be})
		if err != nil || sel.Source != catalog.SourceCatalog {
			continue
		}
		names[sel.Entry.Name] = true
	}
	if len(names) != 1 {
		return ""
	}
	for name := range names {
		return name
	}
	return ""
}

// noteBakePlan is the line a build prints about its bake decision: the two
// things a person cannot read off the Dockerfile are which repositories the
// image carries a checkout of and where each of them was written (D2301). Which
// plans are worth a line is the plan's own answer (imagebake.Plan.Notable), so
// the rule that decides the bake and the rule that decides what is said about it
// cannot drift apart.
func noteBakePlan(cmd *cobra.Command, entry string, p imagebake.Plan) {
	if !p.Notable {
		return
	}
	if len(p.Baked) == 0 {
		// Note-only gate: the switch reads an absent bake_repos as true, but a
		// build that never wrote it asked for nothing, so it has no refusal to
		// explain.
		if !p.Asked {
			return
		}
		line := fmt.Sprintf("note: %s: no checkout baked (%s)", pluginwire.Printable(entry), p.Reason)
		if p.Fix != "" {
			line += ". " + p.Fix
		}
		fmt.Fprintln(cmd.ErrOrStderr(), line)
		return
	}
	// What the line claims is what the image carries and where. That a job of a
	// repository reads its own checkout is not a promise this command has to
	// hedge: IS8's reader is in main (runner.openBakedCheckout, over
	// runner.BakedDir), so a job whose image carries a checkout opens the
	// per-slug path instead of cloning, and the one it opens is the one its own
	// slug names.
	repos := make([]string, len(p.Baked))
	for i, r := range p.Baked {
		dir, err := imagebake.Path(r.Slug)
		if err != nil {
			return // Decide refused this slug, so this cannot happen; a note is not worth a refusal of the build
		}
		repos[i] = pluginwire.Printable(r.Repo) + " at " + dir
	}
	if len(p.Baked) == 1 {
		fmt.Fprintf(cmd.ErrOrStderr(), "note: the catalog entry %s bakes the checkout of %s, so the image carries that repository's source\n",
			pluginwire.Printable(entry), repos[0])
		return
	}
	// Each repository travels with the directory its checkout is at, rather than
	// one list of names and one of paths a reader has to zip up by position.
	fmt.Fprintf(cmd.ErrOrStderr(), "note: the catalog entry %s bakes the checkouts of %s, so the image carries the source of every repository the project's map puts on it\n",
		pluginwire.Printable(entry), strings.Join(repos, ", "))
}
