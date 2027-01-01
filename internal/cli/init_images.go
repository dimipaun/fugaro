package cli

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/dimipaun/fugaro/internal/basepin"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mirror"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/safetext"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// The images stage (stage 5, design m11-setup-and-skills.md §3.3) puts this
// release's images where the installation can read them, as the person
// running init: the history image is COPIED into the project's own registry
// (with --firebase-project, which is what deploys its job), and each base kind that
// is asked for (--base) or that the checkout's fugaro.yaml names is PINNED
// by digest through the project's remote (pull-through) repository, with
// nothing copied (design registry-remote-repository.md §3.1-§3.2). The copy
// is internal/mirror's: digest-verified, idempotent, source-allowlisted, no
// credential to the source.
//
// The two halves do not rest on the same anchor, and the difference is the
// point (design registry-remote-repository.md §3.2, §7):
//
//   - a base kind is resolved at the release's "-pinned" tag, its cosign
//     signature is verified against the release's own key, and the digest
//     that signature covers is read back THROUGH the remote repository
//     before it is recorded. The trust anchor is the signature, not the tag;
//   - a history image is COPIED, and ACCEPTED RISK (design §7, §12) still
//     applies to it: the trust anchor is the release tag in ghcr.io as it
//     resolves now. Whoever can write ghcr.io/dimipaun/fugaro-history:X.Y.Z
//     can make the image this copies, and so the user's cloud, run their
//     code. Digest verification proves the copy equals what the registry
//     served, not that the registry served the release. --expect-digest
//     pins a digest got out of band; a signed digest list in the release is
//     the planned fix (plan, follow-up to T2), not in this change.
//
// A kind whose base image the local config already points elsewhere (a dev
// tag, a hand-pushed image, --base-image) is left alone: nothing is
// mirrored for it. A development build has no published image, so nothing
// is mirrored at all and the stage says what to do instead; there is no
// fallback to some other version.

// releaseVersionRE is a release version's own shape, unanchored: the
// version marker a base pin keeps in its tag. Every reader of a pin works
// from it, so a pin whose tag is not one — "latest", a dev sha — is not a
// pin this tool wrote (cover.go's pinVersionRE is the same shape, on the
// other side of the fence).
const releaseVersionRE = `[0-9]+\.[0-9]+\.[0-9]+`

// releaseRE is a published CLI version; anything else is a development
// build.
var releaseRE = regexp.MustCompile(`^` + releaseVersionRE + `$`)

// storagePerGBMonth is Artifact Registry's storage price (about; the first
// 0.5 GB a month is free), for the cost line only.
const storagePerGBMonth = 0.10

// newMirror builds the copier with the person's Application Default
// Credentials (what the other Google calls of init use). Tests replace it.
// UNVERIFIED against the real services: ghcr.io's anonymous pull and
// Artifact Registry taking the OAuth2 access token as a Bearer credential
// for uploads (see internal/mirror); the live check covers both.
var newMirror = func(ctx context.Context, lc *localcfg.Config, allow []string) (*mirror.Mirror, error) {
	if lc.Endpoints.NoAuth {
		return nil, userErr("endpoints: no_auth is set, and the images come from a real registry with real credentials: unset it or use --base-image")
	}
	ts, err := google.DefaultTokenSource(ctx, "https://www.googleapis.com/auth/cloud-platform")
	if err != nil {
		return nil, userErr("no Google credentials to write the registry: run gcloud auth application-default login (%v)", err)
	}
	return &mirror.Mirror{Token: oauth2.ReuseTokenSource(nil, ts), Allow: allow}, nil
}

// resolvePinnedBase is the resolve-and-verify step of a base kind (design
// §3.2 steps 1-2): it reads the release's "-pinned" tag at source, verifies
// the cosign signature of the digest that tag names, and returns the bare
// digest — never a value that was not verified, and never a fallback to the
// plain version tag a nightly rebuild moves. Tests replace it; it is the
// only thing that may produce a digest this stage pins.
//
// The "-pinned" tag and its signature come from #318's release side; until
// a release publishes one, this refuses with the registry's own reason
// (there is no such tag), which is the design's intended state (§8: the
// live checks are unrunnable until such a release exists).
var resolvePinnedBase = func(ctx context.Context, source, kind, version string) (string, error) {
	ts, err := google.DefaultTokenSource(ctx, "https://www.googleapis.com/auth/cloud-platform")
	if err != nil {
		return "", userErr("no Google credentials to verify the base image: run gcloud auth application-default login (%v)", err)
	}
	owner, repo, err := basepinSource(source)
	if err != nil {
		return "", err
	}
	m := &mirror.Mirror{Token: oauth2.ReuseTokenSource(nil, ts), Allow: []string{source}}
	ref, err := basepin.Resolve(ctx, basepin.MirrorResolver{M: m}, basepin.CosignVerifier{What: verifiedWhat(kind)}, owner, repo, source, kind, version)
	if err != nil {
		return "", err
	}
	_, digest, _ := strings.Cut(ref, "@")
	if digest == "" {
		return "", userErr("verifying %s: no digest came back", ref)
	}
	return digest, nil
}

// verifiedWhat is the artifact a missing cosign's message names for a kind
// resolved through resolvePinnedBase, and "" for a base image's own wording.
//
// The credentials service's image is resolved exactly as a base kind's is, and
// it is not a base: `--base-image` avoids verifying a base image and does
// nothing for this one, so a message offering it sends the operator after a
// flag that cannot help. The base wording stays where a base image is what is
// verified, which is every other kind.
func verifiedWhat(kind string) string {
	if kind == credentialsKind {
		return "the credentials service's image"
	}
	return ""
}

// basepinSource splits an allowed source prefix into the GitHub owner whose
// images.yml is trusted and the repository name to expect. The owner is the
// prefix's own second segment (never hard-coded), and the repository is
// "fugaro" by the same convention the release uses.
func basepinSource(source string) (owner, repo string, err error) {
	if err := mirror.ValidSourcePrefix(source); err != nil {
		return "", "", userErr("%v", err)
	}
	_, owner, _ = strings.Cut(source, "/")
	return owner, "fugaro", nil
}

// newARClient is the client the read-back through the remote repository
// uses: the person's Application Default Credentials, which carry their
// reader grant on that repository (Task 1, design §5.3). It refuses a
// redirect off the registry's own host — so the credential cannot be
// carried somewhere else — and it refuses any redirect that is not https,
// because a same-host redirect from https to http would carry the Bearer
// token in cleartext over a connection anyone on the path can read.
// Tests replace it.
var newARClient = func(ctx context.Context, m *mirror.Mirror) (*http.Client, error) {
	if m == nil || m.Token == nil {
		return nil, userErr("no Google credentials to read the base image back through the registry")
	}
	c := oauth2.NewClient(ctx, m.Token)
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) == 0 {
			return nil
		}
		if req.URL.Host != via[0].URL.Host {
			return fmt.Errorf("refusing a redirect to %s: the registry credential stays on the registry's own host", req.URL.Host)
		}
		if req.URL.Scheme != "https" {
			return fmt.Errorf("refusing a redirect to %s: the registry credential is sent over https only, and following this one would put it on the wire in cleartext", req.URL)
		}
		return nil
	}
	return c, nil
}

// registryParts splits the installation's registry host
// ("<region>-docker.pkg.dev/<project>", infra.RegistryHost) into the bare
// host and the project, which the remote repository's path needs
// separately.
func registryParts(host string) (regHost, project string) {
	regHost, project, _ = strings.Cut(host, "/")
	return regHost, project
}

// imageItem is one image this run handles: a copy (history) or a pin (a
// base kind).
type imageItem struct {
	label string // history, or the base kind
	kind  string // the base kind; "" for history
	// src and dst are the copy's source and destination, for history. A
	// base kind is not copied anywhere (design §3.1), so it has neither:
	// what it carries instead is where the remote repository serves it.
	src, dst mirror.Ref
	// upstream is a base kind's path through the remote repository,
	// "<owner>/fugaro-<kind>", built from the allowed source prefix rather
	// than hard-coded so a fork's mirror keeps working.
	upstream string
	// version is a base kind's release version: the tag half of the pin,
	// which managedVersion, baseRefReleaseRE and refreshVerdict's
	// never-downgrade rule read.
	version string
}

type imagesStage struct {
	e *initEngine
	// only, when non-nil, is every base kind the stage handles (fugaro
	// image refresh's workflows'): --base and the checkout's kinds are not
	// added.
	// Nil means the default kinds; non-nil but empty means NO base kinds.
	// It limits base kinds only: the history image (--firebase-project) is unaffected.
	// Kinds are de-duplicated and unknown ones (not in config.Bases) dropped.
	only []string
	// historyOnly limits the stage to the history image's copy and nothing
	// else: copyHistoryFirst's own, which runs before the installation apply.
	historyOnly bool
	// basePinned is the base kind's verified read, kept so the stage's own
	// read reuses the one pinBaseFirst made before the first plan.
	basePinned *planned
}

func newImagesStage(e *initEngine) *imagesStage {
	s := &imagesStage{e: e}
	e.afterServiceMoves(initflow.Images, s.recheck)
	return s
}

// reapplyInstallation is the installation root's second apply, which deploys
// from the pins the images stage records; tests replace it.
var reapplyInstallation = func(ctx context.Context, e *initEngine) error {
	st := newInstallation2Stage(e)
	s, err := st.Check(ctx)
	if err != nil || s.State != initflow.Todo {
		if err == nil && s.State != initflow.Done {
			why := s.Detail
			if why == "" {
				why = string(s.State)
			}
			fmt.Fprintln(e.r.w, "installation not re-applied: "+safetext.Clip(oneLine(why), 140-len("installation not re-applied: ")))
		}
		return err
	}
	_, err = st.Apply(ctx, initflow.Env{Yes: e.r.o.yes})
	return err
}

// copyHistoryFirst moves the history image's tag to this release before the
// installation root's apply: that apply takes the App key off the coordinator
// job, and a coordinator still on the release behind's image reads it. The
// images stage finds the tag current. A foreign image or a failed copy is left
// to that stage, which asks or refuses.
func (e *initEngine) copyHistoryFirst(ctx context.Context) {
	if e.lc == nil || !e.budgetDatabaseKnown() || releaseVersion() == "" || e.r.o.planOnly {
		return
	}
	// The images stage asks and refuses where this does not: an agent session
	// writes no registry, --ask keeps its question, a digest pin is read against
	// the whole of that stage's items, and where nothing can confirm (--json, a
	// pipe, --non-interactive) that stage refuses, so this writes nothing.
	if agentMarker(os.Getenv, e.r.stdinTerminal()) != "" || e.r.o.ask || len(e.r.o.expectDigests) > 0 || !(e.r.o.yes || e.r.canType()) {
		return
	}
	s := &imagesStage{e: e, historyOnly: true}
	m, items, err := s.prepare(ctx)
	if err != nil || m == nil {
		return
	}
	// A read that fails, a foreign image's refusal among them, is the images
	// stage's to report: it reads the same registry next.
	pl, err := s.read(ctx, m, items)
	if err != nil {
		return
	}
	for _, p := range pl {
		if p.plan.Present || p.replacesForeign() {
			continue
		}
		res, err := m.Copy(ctx, p.plan)
		if err != nil {
			fmt.Fprintln(e.r.w, "warning: history image not moved before the apply: "+safetext.Clip(oneLine(err.Error()), 80))
			return
		}
		fmt.Fprintf(e.r.w, "  %s: %s\n", p.item.label, res.Description)
	}
}

// pinBaseFirst resolves and verifies the base pin the images stage is about to
// record, before the installation root's first plan, and returns the local
// config as that stage will leave it, so the first apply deploys the scheduled
// and profile jobs from it and the second apply has nothing to plan (D4443).
// It writes nothing: the images stage records the pin, reusing this read. It
// keeps copyHistoryFirst's guards, and a read that fails leaves the jobs to
// the second apply, as before.
func (e *initEngine) pinBaseFirst(ctx context.Context) (*localcfg.Config, bool) {
	if e.lc == nil || e.images == nil || !e.budgetDatabaseKnown() || e.r.o.planOnly || !e.images.pinsBase() {
		return nil, false
	}
	if agentMarker(os.Getenv, e.r.stdinTerminal()) != "" || e.r.o.ask || len(e.r.o.expectDigests) > 0 || !(e.r.o.yes || e.r.canType()) {
		return nil, false
	}
	s := e.images
	items, _, err := s.items(ctx)
	if err != nil {
		return nil, false
	}
	i := slices.IndexFunc(items, func(it imageItem) bool { return it.kind == config.BaseKind })
	if i < 0 {
		return nil, false
	}
	m, err := newMirror(ctx, e.lc, s.allow())
	if err != nil {
		return nil, false
	}
	p, err := s.readBase(ctx, m, items[i], nil)
	if err != nil {
		fmt.Fprintf(e.r.progress(), "the base image is pinned after the installation's first apply: %v\n", err)
		return nil, false
	}
	host, err := infra.RegistryHost(e.lc)
	if err != nil {
		return nil, false
	}
	next := *e.lc
	next.BaseImages = maps.Clone(e.lc.BaseImages)
	if next.BaseImages == nil {
		next.BaseImages = map[string]string{}
	}
	next.BaseImages[config.BaseKind] = p.pin
	next.ImageCatalog, _ = repinnedDefaultCatalog(e.lc.ImageCatalog, host, baseOwner(e.lc), config.BaseKind, p.pin, p.item.version)
	return &next, true
}

// recheck pins a base kind that only a repository read after the service moved
// uses, and deploys it in the same update: the stages that deploy from the pins
// have run by now (F24).
func (s *imagesStage) recheck(ctx context.Context, fresh []repoView) error {
	lc, ver := s.e.lc, releaseVersion()
	if lc == nil || ver == "" || s.only != nil {
		return nil
	}
	host, err := infra.RegistryHost(lc)
	if err != nil {
		return nil
	}
	added := false
	for _, v := range fresh {
		if !v.Read() {
			continue
		}
		for _, w := range v.Cfg.Workflows {
			if _, pin, err := s.basePinItem(lc, host, w.BaseKind(), baseOwner(lc), ver); err == nil && pin {
				added = true
			}
		}
	}
	if !added {
		return nil
	}
	out, err := s.Apply(ctx, initflow.Env{Yes: s.e.r.o.yes})
	if err != nil || !out.Changed {
		return err
	}
	return reapplyInstallation(ctx, s.e)
}

// RunsBefore is UP3's one conditional edge (D3475): the image builds read the
// installation's own outputs, and on a run whose installation root the
// fingerprint the last converged run stored already covers, the plan that would
// write those outputs has nothing to find — so `fugaro update` submits the
// builds while the root is still being looked at rather than after it
// (installationRootCovered, D3464).
//
// The record of a budget database is the cheap half of that question and one
// door earlier: a machine that records none has never converged the root, so
// there is nothing for a fingerprint to cover and the cloud reads of the probe
// are not worth making. The fingerprint is the real answer, though: an upgrade
// moves the release, which is one of its inputs, so a run whose record the
// stored fingerprint does not cover — one whose plan may add the registry
// repository, the deployer's grants or the outputs the builds read — waits for
// the root as every other stage does. A run that records nothing, the first
// install, waits for both.
//
// The history leg is why the Firebase stage is in the same answer: on a run
// whose root the fingerprint covers the history image is a copy through the
// registry the installation root's own repository serves, so the root it would
// otherwise wait for is one nothing in this stage reads.
//
// It is a reading of what this run already has and never a plan: the stages it
// runs before are the ones that would make the plan.
func (s *imagesStage) RunsBefore(ctx context.Context, needed string) bool {
	switch needed {
	case initflow.Installation, initflow.Firebase:
	default:
		return false
	}
	return s.e.lc != nil && s.e.budgetDatabaseKnown() && s.e.installationRootCovered(ctx)
}

func (s *imagesStage) Name() string                 { return initflow.Images }
func (s *imagesStage) SelfConfirming()              {}
func (s *imagesStage) Verify(context.Context) error { return nil }
func (s *imagesStage) Left() initflow.Left {
	return promptLeft(initflow.Images, "run the command below: it asks you nothing and pins this release's base images and copies the release images", s.e.r.o.doorName())
}

// baseSourceHost is the only host a base kind's source may be on: the
// remote (pull-through) repository's own upstream is https://ghcr.io
// (design §3.1), so a pin through it can only name an owner there.
const baseSourceHost = "ghcr.io"

// releaseVersion is the CLI's published version, "" for a development build.
func releaseVersion() string {
	v := strings.TrimPrefix(Version, "v")
	if releaseRE.MatchString(v) {
		return v
	}
	return ""
}

// allow is the source prefix this run's images come from: --image-source,
// else the one the local config records, else the built-in default.
//
// The record is the fallback because the flag is installation-only (a
// `fugaro update` run refuses it, and every refresh runs without it):
// with the flag alone, a fork's own recorded pin could not even be resolved
// on the run that re-pins it, and every reader would fall back to the
// default owner's images (design §3.6).
func (s *imagesStage) allow() []string {
	if p := s.e.r.o.imageSource; p != "" {
		return []string{p}
	}
	if lc := s.e.lc; lc != nil && lc.ImageSource != "" {
		return []string{lc.ImageSource}
	}
	return mirror.DefaultSources
}

// kinds are the base kinds to mirror: --base's, the union of the workflows of
// every repository this run read (R9), and base when the project's own image
// catalog has an entry this installation builds. That last one is what makes
// `fugaro image add <entry>` a state the next `fugaro update` converges on its
// own (#1843): every catalog build is built FROM base_images.base, nothing else
// names that kind, and the catalog lives in the project config rather than in
// any checkout.
//
// The workflows are every read repository's and not the checkout's: the kinds
// are the project's, so the same union comes back from any directory (C1), and
// a repository the reader could not read adds none — a stage never plans from a
// repository it did not read (R13).
//
// An entry this installation builds is CatalogHasBuildEntries' question and
// not CatalogBuilds': the check job is deployed for a catalog of prebuilt
// images too, and it names those entries and passes them over without a build.
// The project whose only entry is the default one `fugaro update` writes
// (D2305, S10) is that catalog, and it must not be what pins a base image in a
// run outside a checkout: the entry's image is the recorded base pin, so such
// a run would re-pin the image it just read the entry out of.
func (s *imagesStage) kinds(ctx context.Context) []string {
	if s.only != nil {
		only := slices.DeleteFunc(slices.Clone(s.only), func(k string) bool { return !slices.Contains(config.Bases, k) })
		return slices.Compact(slices.Sorted(slices.Values(only)))
	}
	set := map[string]bool{}
	for _, k := range s.e.r.o.baseKinds {
		set[k] = true
	}
	views, _ := s.e.repos(ctx)
	for _, v := range views {
		if !v.Read() {
			continue
		}
		for _, w := range v.Cfg.Workflows {
			set[w.BaseKind()] = true
		}
	}
	if s.e.lc != nil && infra.CatalogHasBuildEntries(s.e.lc) {
		set[config.BaseKind] = true
	}
	return slices.Sorted(maps.Keys(set))
}

// baseOwner is the trusted owner a base pin under the remote repository is
// checked against: the owner half of the local config's recorded
// image_source (design §3.6). It is deliberately never derived from the
// reference being checked — the pin is the value the rule tests, so taking
// the owner out of it would accept any owner. "" means none is recorded,
// and every remote-shaped entry then refuses.
func baseOwner(lc *localcfg.Config) string {
	_, owner, _ := strings.Cut(lc.ImageSource, "/")
	return owner
}

// pinnedVersion is the release version of ref when ref is this
// installation's base pin, and only in exactly this shape (design §3.6):
//
//	<host>/<fugaro-ghcr>/<owner>/fugaro-<kind>:<version>@sha256:<64 hex>
//
// The owner is the recorded one (another owner's image is not ours to
// keep, and fails closed into customBaseRefusal's escape hatch), the tag
// is a release version, and the digest is required — a remote-repository
// reference without one is not this installation's pin.
func pinnedVersion(ref, host, kind, owner string) (string, bool) {
	if owner == "" {
		return "", false
	}
	rest, ok := strings.CutPrefix(ref, host+"/"+infra.GhcrRegistry+"/"+owner+"/fugaro-"+kind+":")
	if !ok {
		return "", false
	}
	v, d, ok := strings.Cut(rest, "@")
	return v, ok && releaseRE.MatchString(v) && expectRE.MatchString(d)
}

// baseIsCurrent reports whether ref — a base image this tool put in place
// for kind — is already what this release's run would pin: this release's
// own pin, or a NEWER pin an earlier, newer CLI made (never downgraded;
// that is why the version tag stays in the reference at all, design §3.1).
// A copy in the installation's own base registry is not: it is the
// pre-migration shape, so it is stale and the run re-pins it (design §5.4's
// B3).
func baseIsCurrent(ref, host, kind, owner, ver string) bool {
	if v, ok := pinnedVersion(ref, host, kind, owner); ok && !newer(ver, v) {
		return true
	}
	return newer(curVersion(ref, host, kind, owner), ver)
}

// foreignProxyRef is a base reference that lives under this installation's
// remote (pull-through) repository without being a pin this tool wrote for
// kind: a path whose owner is not the recorded one, or whose tag is not a
// release version, or which carries no digest. The proxy serves all of
// ghcr.io, so such a path is NOT "the operator's own base image" — its
// owner is whoever wrote the entry, and a run that used it would build and
// run their code. It is never used as a custom base: a custom base belongs
// in the installation's own registry (fugaro-base) or in --base-image.
func foreignProxyRef(ref, host, kind, owner string) bool {
	return strings.HasPrefix(ref, host+"/"+infra.GhcrRegistry+"/") && !isManaged(ref, host, kind, owner)
}

// foreignProxyRefusal is that refusal, in one wording for every caller:
// what the reference is, the shape that was wanted, and the two repairs.
func foreignProxyRefusal(what, ref, host, kind, owner string) error {
	return userErr("%s, %s, is under this installation's remote repository but is not a pin this tool wrote for it (want %s/%s/%s/fugaro-%s:<version>@sha256:<digest>): the proxy serves all of %s, so a path there is not your own image — every job would pull whatever its owner publishes. Remove the entry (fugaro update --base %s writes the pin), or point the kind at an image of your own with --base-image %s=IMAGE",
		what, pluginwire.Printable(ref), host, infra.GhcrRegistry, owner, kind, baseSourceHost, kind, kind)
}

// basePlanItem decides, offline, what this run does about one kind's
// recorded base image: pin it (pin true, note ""), or leave it alone (pin
// false, with the note the run prints). It never decides WHICH reference to
// pin — that is a digest through the remote repository, and it cannot be
// computed offline.
//
// err is a refusal, not a note: a foreign path under the remote
// repository's ID (foreignProxyRef) is not a custom base and the run does
// not go on with it.
func basePlanItem(cur, host, kind, owner, ver string) (note string, pin bool, err error) {
	switch {
	case cur == "":
		return "", true, nil
	case foreignProxyRef(cur, host, kind, owner):
		return "", false, foreignProxyRefusal("the local config's base image for "+kind, cur, host, kind, owner)
	case !isManaged(cur, host, kind, owner):
		return fmt.Sprintf("base %s: the local config's base image %s is used; nothing mirrored (--base-image KIND=IMAGE changes it)", kind, pluginwire.Printable(cur)), false, nil
	case baseIsCurrent(cur, host, kind, owner, ver):
		return fmt.Sprintf("base %s already has %s", kind, pluginwire.Printable(cur)), false, nil
	default:
		return "", true, nil
	}
}

// managedVersion is the release version of ref when ref is a base image
// this tool put in place for kind (so a newer CLI may move it on): a
// release image an earlier run copied into the installation's own base
// registry, or this release's pin through the remote repository. It is
// not a dev tag, a hand-pushed image, or another owner's image.
func managedVersion(ref, host, kind, owner string) (string, bool) {
	if rest, ok := strings.CutPrefix(ref, host+"/"+mirror.BaseRepository+"/fugaro-"+kind+":"); ok && releaseRE.MatchString(rest) {
		return rest, true
	}
	return pinnedVersion(ref, host, kind, owner)
}

// newer reports whether release version a is newer than b.
func newer(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < 3 && i < len(pa) && i < len(pb); i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x > y
		}
	}
	return false
}

// parseExpectDigests reads --expect-digest KIND=sha256:<hex>.
func parseExpectDigests(vs []string) (map[string]string, error) {
	out := map[string]string{}
	for _, v := range vs {
		k, d, ok := strings.Cut(v, "=")
		if ok && slices.Contains(config.LegacyBaseKinds, k) {
			return nil, fmt.Errorf("--expect-digest %q: want KIND=sha256:<64 hex digits>, KIND one of history, %s: %s was removed in 0.7.0 (%s)", v, strings.Join(config.Bases, ", "), k, config.MigrationDoc)
		}
		if !ok || !(k == "history" || slices.Contains(config.Bases, k)) || !expectRE.MatchString(d) {
			return nil, fmt.Errorf("--expect-digest %q: want KIND=sha256:<64 hex digits>, KIND one of history, %s", v, strings.Join(config.Bases, ", "))
		}
		out[k] = d
	}
	return out, nil
}

var expectRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func isManaged(ref, host, kind, owner string) bool {
	_, ok := managedVersion(ref, host, kind, owner)
	return ok
}

func curVersion(ref, host, kind, owner string) string {
	v, _ := managedVersion(ref, host, kind, owner)
	return v
}

// items are the images this run mirrors, and the notes of kinds it leaves
// alone. Nothing is read from the network.
func (s *imagesStage) items(ctx context.Context) (items []imageItem, notes []string, err error) {
	lc := s.e.lc
	host, err := infra.RegistryHost(lc)
	if err != nil {
		return nil, nil, userErr("%v", err)
	}
	ver := releaseVersion()
	if ver == "" {
		ver = "0.0.0" // refs are built only to name items; a dev build mirrors none
	}
	allow := s.allow()
	mk := func(label, kind, name, srcTag, dstName, dstTag string) error {
		src, err := mirror.ParseSource(allow, allow[0]+"/"+name+":"+srcTag)
		if err != nil {
			return userErr("%v", err)
		}
		dst, err := mirror.Dest(host, lc.GCPProject, dstName, dstTag)
		if err != nil {
			return userErr("%v", err)
		}
		items = append(items, imageItem{label: label, kind: kind, src: src, dst: dst})
		return nil
	}
	// The history image is the coordinator's too, and it must match this
	// release: it is mirrored where this run deploys the history job (F29) and
	// for every installation that records its database, so a plain update
	// moves it; only the tag moves, no job is rewritten.
	if s.e.historyJobOfThisRun() || s.e.budgetDatabaseKnown() {
		if err := mk("history", "", "fugaro-history", ver, infra.HistoryImagePackage, "latest"); err != nil {
			return nil, nil, err
		}
	}
	if s.historyOnly {
		return items, nil, nil
	}
	_, srcOwner, _ := strings.Cut(allow[0], "/")
	owner := baseOwner(lc)
	for _, k := range s.kinds(ctx) {
		note, pin, err := s.basePinItem(lc, host, k, owner, ver)
		if err != nil {
			return nil, nil, err
		}
		if !pin {
			notes = append(notes, note)
			continue
		}
		// A base kind is pinned, not copied: the item names the path the
		// remote repository serves it at, and the digest comes from the
		// resolve-and-verify step in read().
		//
		// The pin is read through a repository whose upstream is
		// https://ghcr.io (design §3.1), so a source on any other host
		// could never be served: refused here, where the pin is formed,
		// rather than on --image-source itself — the history image is a
		// direct pull and keeps any host ValidSourcePrefix allows.
		if srcHost, _, _ := strings.Cut(allow[0], "/"); srcHost != baseSourceHost {
			return nil, nil, userErr("base %s is pinned through the remote repository, whose upstream is https://%s, so the base image's source must be %s/<owner>, and this run's is %s: pass --image-source %s/<owner>, or point the kind at your own image with --base-image %s=IMAGE",
				k, baseSourceHost, baseSourceHost, allow[0], baseSourceHost, k)
		}
		items = append(items, imageItem{
			label:    "base " + k,
			kind:     k,
			upstream: srcOwner + "/fugaro-" + k,
			version:  ver,
		})
	}
	return items, notes, nil
}

// basePinItem is items()'s offline decision for one base kind: the note the
// run prints when it leaves the kind alone, or pin true when this run records
// base_images.<kind>. It is the one copy of that decision — --base-image
// pointing the kind at an image of its own, then basePlanItem's reading of
// what the config records now — so a stage behind the images stage can ask
// whether this run moves the base image (pinsBase) and act on the answer
// items() gives.
func (s *imagesStage) basePinItem(lc *localcfg.Config, host, kind, owner, ver string) (note string, pin bool, err error) {
	for _, v := range s.e.r.o.baseImages {
		if k, _, err := localcfg.ParseBaseImageFlag(v); err == nil && k == kind {
			return fmt.Sprintf("base %s: --base-image points it at its own image; nothing mirrored", kind), false, nil
		}
	}
	return basePlanItem(lc.BaseImage(kind), host, kind, owner, ver)
}

// pinsBase reports whether this run's images stage records base_images.base:
// the kind is one this run handles — every base kind, unless the run names its
// own set (image refresh's workflows') — what the config records is not this
// release's, and the run is of a release at all, since a development build
// pins nothing.
//
// The installation-2 stage asks it (#1843): the project's catalog check job
// runs FROM base_images.base and every catalog build is built FROM it, so
// whether that stage has anything to deploy is a question about what the
// images stage is about to do, and the config cannot answer it — at preview it
// still holds the pin the run started with, which is why a release upgrade of
// a catalog project asks here rather than comparing the installation's spec
// with the config.
func (s *imagesStage) pinsBase() bool {
	ver, lc := releaseVersion(), s.e.lc
	if ver == "" || lc == nil || (s.only != nil && !slices.Contains(s.only, config.BaseKind)) {
		return false
	}
	host, err := infra.RegistryHost(lc)
	if err != nil {
		return false
	}
	_, pin, err := s.basePinItem(lc, host, config.BaseKind, baseOwner(lc), ver)
	return err == nil && pin
}

func (s *imagesStage) Check(ctx context.Context) (initflow.Status, error) {
	items, notes, err := s.items(ctx)
	if err != nil {
		return initflow.Status{}, err
	}
	switch {
	case len(items) == 0 && len(notes) > 0:
		// "No changes" is the stage's word for nothing to do (design
		// image-refresh.md's step 2); the notes say which kind and why.
		return initflow.Status{State: initflow.Skipped, Detail: "No changes: " + strings.Join(notes, "; ")}, nil
	case len(items) == 0:
		return initflow.Status{State: initflow.Skipped, Detail: "no image to pin or copy: the history image goes with the history job (which this run deploys where it has just created or adopted the budget database, or where --firebase-project names it), and a base image with --base KIND, with a checkout whose fugaro.yaml names it, or with a project image catalog whose entries this installation builds"}, nil
	case releaseVersion() == "":
		return initflow.Status{State: initflow.Skipped, Detail: "development build, no published images to pin or copy: build one from a checkout (sh images/build-base.sh <kind> <tag> and docker push <tag>), then fugaro update --base-image KIND=<tag>"}, nil
	}
	return initflow.Status{State: initflow.Todo, Detail: "pins this release's base images by digest and copies the release images your registry lacks"}, nil
}

func unpinnedText(u []string) string {
	if len(u) == 0 {
		return "none (every image this run copies is pinned with --expect-digest)"
	}
	return strings.Join(u, ", ")
}

// planned is one image's read-only plan: a copy's mirror.Plan for history,
// or a base kind's pin — the reference to record and the digest the
// signature was verified for, with no plan at all because there is nothing
// to copy.
type planned struct {
	item imageItem
	plan *mirror.Plan // nil for a base kind
	pin  string       // a base kind: what record() writes into base_images
	// digest is a base kind's verified digest, and for a copy it is the
	// plan's own; digestOf is the one reader.
	digest string
}

func (p planned) digestOf() string {
	if p.plan != nil {
		return p.plan.Digest
	}
	return p.digest
}

// replacesForeign is a copy that would move a tag off an image this source
// never published: the one replacement that needs a person's word.
func (p planned) replacesForeign() bool {
	return p.plan != nil && !p.plan.Present && p.plan.DestDigest != "" && !p.plan.OwnEarlier
}

// pins are the base kinds this run records a pin for.
func pins(pl []planned) []planned {
	var out []planned
	for _, p := range pl {
		if p.item.kind != "" {
			out = append(out, p)
		}
	}
	return out
}

// key is what --expect-digest names the image by.
func (it imageItem) key() string {
	if it.kind == "" {
		return "history"
	}
	return it.kind
}

func (s *imagesStage) read(ctx context.Context, m *mirror.Mirror, items []imageItem) ([]planned, error) {
	expect, err := parseExpectDigests(s.e.r.o.expectDigests)
	if err != nil {
		return nil, userErr("%v", err)
	}
	have := map[string]bool{}
	for _, it := range items {
		have[it.key()] = true
	}
	for _, k := range slices.Sorted(maps.Keys(expect)) {
		if !have[k] {
			return nil, userErr("--expect-digest %s=... matches no image this run handles (it handles: %s): a pin that is not used would be a false assurance", k, strings.Join(slices.Sorted(maps.Keys(have)), ", "))
		}
	}
	for _, k := range slices.Sorted(slices.Values(s.e.r.o.replaceImages)) {
		if slices.Contains(config.Bases, k) {
			return nil, userErr("--replace-image %s: a base kind is not copied anywhere any more, so there is nothing to replace — it is pinned by digest through the remote repository (design registry-remote-repository.md §5.1). To use your own image for it, pass --base-image %s=IMAGE", k, k)
		}
		if !have[k] {
			return nil, userErr("--replace-image %s matches no image this run copies (it copies: %s): an intent that is not used would read as done", k, strings.Join(slices.Sorted(maps.Keys(have)), ", "))
		}
	}
	var out []planned
	for _, it := range items {
		if it.kind != "" {
			p, err := s.readBase(ctx, m, it, expect)
			if err != nil {
				return nil, err
			}
			out = append(out, p)
			continue
		}
		p, err := m.Plan(ctx, it.src, it.dst, expect[it.key()])
		if err != nil {
			return nil, remote(fmt.Errorf("%s: %w", it.label, err))
		}
		// A tag in your registry that names a foreign image (no Fugaro label) is
		// never moved without --replace-image.
		replace := slices.Contains(s.e.r.o.replaceImages, it.key())
		// An image carrying Fugaro's own licence label — one this source
		// published for an earlier release, or one built on top of such an
		// image, which inherits the label — is Fugaro's own, and moving the
		// tag off it to this release's replaces nothing that is not ours: no
		// flag and no confirmation, which is the whole of `fugaro update` for
		// an installation one release behind. An image with no label (a
		// foreign digest) is refused below.
		p.OwnEarlier = m.OwnEarlier(ctx, p)
		if p.OwnEarlier {
			p.AllowReplace = true
			out = append(out, planned{item: it, plan: p})
			continue
		}
		if p.DestDigest != "" && !p.Present && !replace {
			return nil, userErr("%s: %s is %s in your registry and the release's image is %s: it is never replaced silently; pass --replace-image %s to replace it, and confirm it at a real terminal (a base kind can instead be pointed at your own image with --base-image KIND=IMAGE)", it.label, it.dst, p.DestDigest, p.Digest, it.key())
		}
		p.AllowReplace = replace
		out = append(out, planned{item: it, plan: p})
	}
	return out, nil
}

// readBase is a base kind's read (design §3.2), in this order and no other:
// resolve the release's "-pinned" tag and verify its signature, check
// --expect-digest against that digest, then read the digest back THROUGH
// the remote repository — which is what proves the path the jobs will pull
// by works, with the operator's own reader grant on it. Any failure refuses
// and nothing is written. What comes out is the reference to record, not a
// copy: the proxy serves those bytes, and the pin names them by digest.
func (s *imagesStage) readBase(ctx context.Context, m *mirror.Mirror, it imageItem, expect map[string]string) (planned, error) {
	if p := s.basePinned; p != nil && p.item.kind == it.kind && p.item.version == it.version && p.item.upstream == it.upstream {
		if e := expect[it.key()]; e != "" && e != p.digest {
			return planned{}, userErr("%s: --expect-digest says %s and the verified digest is %s: a pin is never written against a value that disagrees with the signature", it.label, e, p.digest)
		}
		return planned{item: it, pin: p.pin, digest: p.digest}, nil
	}
	p, err := s.readBaseOnce(ctx, m, it, expect)
	if err == nil {
		s.basePinned = &p
	}
	return p, err
}

func (s *imagesStage) readBaseOnce(ctx context.Context, m *mirror.Mirror, it imageItem, expect map[string]string) (planned, error) {
	digest, err := resolvePinnedBase(ctx, s.allow()[0], it.kind, it.version)
	if err != nil {
		return planned{}, remote(fmt.Errorf("%s: %w", it.label, err))
	}
	if e := expect[it.key()]; e != "" && e != digest {
		return planned{}, userErr("%s: --expect-digest says %s and the verified digest is %s: a pin is never written against a value that disagrees with the signature", it.label, e, digest)
	}
	host, err := infra.RegistryHost(s.e.lc)
	if err != nil {
		return planned{}, userErr("%v", err)
	}
	regHost, project := registryParts(host)
	c, err := newARClient(ctx, m)
	if err != nil {
		return planned{}, err
	}
	if err := mirror.VerifyThroughRemote(ctx, c, regHost, project, infra.GhcrRegistry, it.upstream, digest); err != nil {
		return planned{}, remote(fmt.Errorf("%s: %w", it.label, err))
	}
	return planned{item: it, pin: mirror.RemoteRef(regHost, project, infra.GhcrRegistry, it.upstream, it.version, digest), digest: digest}, nil
}

// pending is the copies that have something to do: the destination tag is
// not yet the release image. Whether blobs are missing does not matter (a
// copy may be the manifest alone). A base kind is never here: there is
// nothing to copy, and whether it needs pinning is decided before this.
func pending(pl []planned) (n int, bytes int64) {
	for _, p := range pl {
		if p.plan != nil && !p.plan.Present {
			n++
			bytes += p.plan.TransferBytes
		}
	}
	return n, bytes
}

func (s *imagesStage) show(pl []planned) {
	r := s.e.r
	for _, p := range pl {
		r.sayShort(showLine(p, true), showLine(p, false))
	}
}

// showLine is the plan line of one image: the screen's has short references,
// the log's the full ones.
func showLine(p planned, short bool) string {
	ref, dg := func(s string) string { return s }, func(s string) string { return s }
	if short {
		ref, dg = shortImageRef, hex7
	}
	if p.item.kind != "" {
		return fmt.Sprintf("  %s: pin %s (this release's base image, its signature verified and read back through the remote repository: nothing is copied)\n", p.item.label, ref(p.pin))
	}
	d := p.item.dst
	to := ref(d.Host + "/" + d.Repo + ":" + d.Tag)
	src := ref(p.item.src.String())
	size := fmt.Sprintf("%.1f MB to send of %.1f MB, %d blobs", float64(p.plan.TransferBytes)/1e6, float64(p.plan.TotalBytes)/1e6, len(p.plan.Blobs))
	switch {
	case p.plan.Present:
		return fmt.Sprintf("  %s: %s is already the release image %s, nothing to copy\n", p.item.label, to, dg(p.plan.Digest))
	case p.plan.OwnEarlier:
		return fmt.Sprintf("  %s: copy %s to %s: moves it from an earlier release's image %s to this release's %s (%s)\n", p.item.label, src, to, dg(p.plan.DestDigest), dg(p.plan.Digest), size)
	case p.plan.DestDigest != "":
		return fmt.Sprintf("  %s: copy %s to %s: REPLACES %s with %s (%s)\n", p.item.label, src, to, dg(p.plan.DestDigest), dg(p.plan.Digest), size)
	}
	return fmt.Sprintf("  %s: copy %s to %s: adds %s (%s)\n", p.item.label, src, to, dg(p.plan.Digest), size)
}

func (s *imagesStage) prepare(ctx context.Context) (*mirror.Mirror, []imageItem, error) {
	items, notes, err := s.items(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, n := range notes {
		fmt.Fprintln(s.e.r.w, "  "+n)
	}
	if releaseVersion() == "" || len(items) == 0 {
		return nil, nil, nil
	}
	// With no published document image_source is the agent's own to edit, and
	// its owner's unsigned history image would be copied.
	if r := s.e.r; r.agentPub == nil && agentMarker(os.Getenv, r.stdinTerminal()) != "" && !slices.Contains(mirror.DefaultSources, s.allow()[0]) {
		return nil, nil, userErr("an agent session takes only the default image_source until a project config is published: run it in your own terminal")
	}
	m, err := newMirror(ctx, s.e.lc, s.allow())
	if err != nil {
		return nil, nil, err
	}
	// The mirror's own lines are the copy's progress — a raw stream of the
	// same kind Terraform's is — so they go to the run's log and not the
	// screen (D3438): the step's line and the plan view above it are what a
	// person reads while the copy goes past.
	m.Log = func(l string) { fmt.Fprintln(s.e.r.progress(), "    "+l) }
	return m, items, nil
}

func (s *imagesStage) Plan(ctx context.Context, env initflow.Env) (initflow.Plan, error) {
	m, items, err := s.prepare(ctx)
	if err != nil || m == nil {
		return initflow.Plan{NothingToDo: true}, err
	}
	pl, err := s.read(ctx, m, items)
	if err != nil {
		return initflow.Plan{}, err
	}
	s.show(pl)
	n, bytes := pending(pl)
	base := pins(pl)
	if n == 0 && len(base) == 0 {
		return initflow.Plan{NothingToDo: true, Detail: "No changes"}, nil
	}
	return initflow.Plan{Detail: changeDetail(n, bytes, len(base))}, nil
}

// changeDetail is one line saying what the stage will do: how many images it
// copies and how many base kinds it pins.
func changeDetail(n int, bytes int64, base int) string {
	var parts []string
	if n > 0 {
		parts = append(parts, fmt.Sprintf("%d image(s) to copy, %.1f MB to send", n, float64(bytes)/1e6))
	}
	if base > 0 {
		parts = append(parts, fmt.Sprintf("%d base image(s) to pin by digest", base))
	}
	return strings.Join(parts, ", ")
}

// applyDetail is changeDetail's past tense, and it is built the same way:
// each clause appears only when the run did that thing. A base kind is
// pinned, never copied, and it never reaches the Copy loop — so a run that
// pinned a base image and copied nothing (a base-only run, or a rerun whose
// history tag is already the release image) must not say a copy happened.
func applyDetail(copied bool, base int) string {
	var parts []string
	if copied {
		parts = append(parts, "images copied and verified by digest")
	}
	if base > 0 {
		parts = append(parts, "base images pinned by digest through the remote repository")
	}
	return strings.Join(parts, "; ")
}

func (s *imagesStage) Apply(ctx context.Context, env initflow.Env) (initflow.Outcome, error) {
	if err := s.e.newMachineGuard(initflow.Images); err != nil {
		return initflow.Outcome{}, err
	}
	r := s.e.r
	m, items, err := s.prepare(ctx)
	if err != nil {
		return initflow.Outcome{}, err
	}
	if m == nil {
		return initflow.Outcome{Detail: "No changes"}, nil
	}
	pl, err := s.read(ctx, m, items)
	if err != nil {
		return initflow.Outcome{}, err
	}
	s.show(pl)
	n, bytes := pending(pl)
	changed := false
	expect, _ := parseExpectDigests(r.o.expectDigests)
	var unpinned []string
	for _, p := range pl {
		if p.plan != nil && !p.plan.Present && expect[p.item.key()] == "" {
			unpinned = append(unpinned, p.item.key())
		}
	}
	if err := s.confirmReplace(pl); err != nil {
		return initflow.Outcome{}, err
	}
	base := pins(pl)
	var done []planned // the plans whose destination tag is, now, the release image
	if n > 0 || len(base) > 0 {
		o := r.o
		yes := o.yes
		o.yes = env.Yes
		notCovered := ""
		for _, p := range pl {
			if p.replacesForeign() {
				notCovered = "it replaces a tag in your registry"
			}
		}
		var err error
		// A managed project's gate stands in for the owner in an agent's
		// session too (the hard rule: every stage of update runs there); a
		// replaced tag stays theirs.
		if c := r.conditions(); c.Agent != "" && r.gateStandsIn() && notCovered == "" {
			r.willDo(s.confirmText(pl, n, bytes, unpinned))
			fmt.Fprintf(r.stageDetail(), "  %s\n", initflow.AgentProceeded(c.Agent))
		} else {
			err = r.confirmOrdinary(s.confirmText(pl, n, bytes, unpinned), s.undone(), notCovered)
		}
		o.yes = yes
		if err != nil {
			return initflow.Outcome{}, err
		}
	}
	for _, p := range pl {
		if p.item.kind != "" {
			// Nothing to copy: the remote repository serves the bytes, and
			// the pin names them by digest.
			done = append(done, p)
			continue
		}
		if p.plan.Present {
			done = append(done, p)
			continue
		}
		res, err := m.Copy(ctx, p.plan)
		if err != nil {
			return initflow.Outcome{}, remote(fmt.Errorf("%s: %w (a rerun resumes: blobs already copied are not sent again)", p.item.label, err))
		}
		fmt.Fprintf(r.w, "  %s: %s\n", p.item.label, res.Description)
		changed = changed || res.Changed
		done = append(done, p)
	}
	moved, to, err := s.record(ctx, done)
	if err != nil {
		return initflow.Outcome{}, err
	}
	// The pin the first apply recorded is this stage's change too.
	replaced := s.e.baseReplaced
	s.e.baseReplaced = nil
	if len(replaced) > 0 {
		moved, to = append(replaced, moved...), releaseVersion()
	}
	pinned := len(base) + len(replaced)
	if !changed && pinned == 0 {
		return initflow.Outcome{Detail: "No changes"}, nil
	}
	return initflow.Outcome{Changed: true, Detail: applyDetail(changed, pinned), Summary: applySummary(changed, moved, to)}, nil
}

// applySummary is the screen's words for what the stage did, at most 60
// characters. from holds the replaced version of each pin that moved, "" for a
// first pin.
func applySummary(copied bool, from []string, to string) string {
	var base string
	switch {
	case len(from) > 1:
		base = fmt.Sprintf("%d base images → %s", len(from), to)
	case len(from) == 1 && from[0] != "" && from[0] != to:
		base = fmt.Sprintf("base %s → %s", from[0], to)
	case len(from) == 1:
		base = "base " + to
	}
	switch {
	case !copied:
		return base
	case base == "":
		return "release images copied"
	}
	return base + ", release images copied"
}

// confirmText is the stage's own confirmation: what it copies (and how big,
// and how it is trusted) and what it pins. The two halves say different
// things about trust, and the difference is the point — a copy's digest is
// what the registry says, while a base pin's digest is what a signature
// was verified for — so they are never merged into one claim.
func (s *imagesStage) confirmText(pl []planned, n int, bytes int64, unpinned []string) string {
	r := s.e.r
	var parts []string
	if n > 0 {
		parts = append(parts, fmt.Sprintf("copies %d image(s), %.1f MB, from %s into your registry %s/%s/%s as you, exactly as listed above (about $%.2f a month of registry storage at $%.2f per GB). The digests above are what the release tags resolve to now, which is what the registry says, not a signature. NOT pinned with --expect-digest: %s",
			n, float64(bytes)/1e6, s.allow()[0], pl[0].item.dst.Host, r.gcpProject, mirror.BaseRepository, float64(bytes)/1e9*storagePerGBMonth, storagePerGBMonth, unpinnedText(unpinned)))
	}
	if base := pins(pl); len(base) > 0 {
		var refs []string
		for _, p := range base {
			refs = append(refs, fmt.Sprintf("base_images.%s = %s", p.item.kind, p.pin))
		}
		// Which verifier ran is part of what the pin rests on, so the
		// confirmation names it when it resolves; the verification itself
		// has already happened by now (read() runs before this), and a
		// missing binary refuses there rather than here.
		verifier := ""
		if p := basepin.CosignPath(); p != "" {
			verifier = fmt.Sprintf(" (verified by %s)", p)
		}
		parts = append(parts, fmt.Sprintf("pins %d base image(s) to this release's image at the digest its cosign signature was verified for%s, read back through the remote repository %s/%s (nothing is copied, and nothing is pushed into %s): %s",
			len(base), verifier, r.gcpProject, infra.GhcrRegistry, mirror.BaseRepository, strings.Join(refs, "; ")))
	}
	return strings.Join(parts, " — and it ") + " (as you, with your own credentials)"
}

// confirmReplace is the confirmation of moving a tag in the registry that
// names another image, a release tag or history:latest. --replace-image KIND
// names the intent; the project's name typed at a real terminal confirms it,
// or --yes, and --non-interactive, --json, a pipe and a coding agent never do.
// --yes is the answer in BOTH front doors (askCovered): D12's answer of
// 2026-10-20 keeps only three steps typed, and this is not one of them. It is
// asked before anything is copied or pinned.
func (s *imagesStage) confirmReplace(pl []planned) error {
	var kinds, lines []string
	for _, p := range pl {
		if p.replacesForeign() {
			kinds = append(kinds, p.item.key())
			lines = append(lines, fmt.Sprintf("%s (%s) from %s to %s", p.item.dst, p.item.label, p.plan.DestDigest, p.plan.Digest))
		}
	}
	if len(kinds) == 0 {
		return nil
	}
	r := s.e.r
	ok, reachable, err := r.askCovered("REPLACES " + strings.Join(lines, "; ") + " in your registry: whatever uses those tags (jobs, builds) then runs the new image, and the old digest is no longer named by the tag")
	if err != nil {
		return err
	}
	if !reachable {
		args := []string{r.o.doorName()}
		if r.o.firebase != "" {
			args = append(args, "--firebase-project", quoteWord(r.o.firebaseProject()))
		}
		for _, k := range kinds {
			if k != "history" {
				args = append(args, "--base", quoteWord(k))
			}
			args = append(args, "--replace-image", quoteWord(k))
		}
		return &initflow.NeedsYouError{Left: promptLeft(initflow.Images, "run the command below: it asks you nothing and replaces "+strings.Join(kinds, ", ")+" when the plan is applied", args...)}
	}
	if !ok {
		return userErr("not confirmed (the question was answered no); %s", s.undone())
	}
	return nil
}

// undone is what a refusal at this stage leaves: the base pin the first apply
// deployed is already recorded.
func (s *imagesStage) undone() string {
	if s.e.basePinRecorded {
		return "nothing was copied; the base pin stands"
	}
	return "nothing was copied and nothing was pinned"
}

// record writes the base images whose destination tag is the release image
// into the local config's base_images (what the image builds start from),
// re-reading the file the earlier stages wrote, and prints the digest each
// tag resolved to. The history image is named by the installation, not
// recorded. A recorded mirrored image newer than this CLI's is kept.
func (s *imagesStage) record(ctx context.Context, pl []planned) (from []string, to string, err error) {
	r := s.e.r
	want := map[string]planned{}
	for _, p := range pl {
		if p.item.kind != "" {
			want[p.item.kind] = p
		}
	}
	old, err := localcfg.ReadConfigFile(s.e.path)
	if err != nil {
		return nil, "", userErr("reading the local config to record the base images: %v", err)
	}
	cur, err := localcfg.ParseJoined(old)
	if err != nil {
		return nil, "", userErr("%s: %v", s.e.path, err)
	}
	if r.agentPub != nil {
		cur = r.agentViewOf(cur)
	}
	if len(want) == 0 && cur.ImageSource != "" {
		return nil, "", nil
	}
	next := *cur
	next.BaseImages = maps.Clone(cur.BaseImages)
	if next.BaseImages == nil {
		next.BaseImages = map[string]string{}
	}
	host, err := infra.RegistryHost(s.e.lc)
	if err != nil {
		return nil, "", userErr("%v", err)
	}
	owner := baseOwner(s.e.lc)
	for _, k := range slices.Sorted(maps.Keys(want)) {
		p := want[k]
		if c := next.BaseImages[k]; c != "" && !isManaged(c, host, k, owner) {
			continue // pointed elsewhere since: not ours to change
		} else if c != "" && newer(curVersion(c, host, k, owner), p.item.version) {
			continue
		}
		from, to = append(from, curVersion(next.BaseImages[k], host, k, owner)), p.item.version
		next.BaseImages[k] = p.pin
		r.sayShort(fmt.Sprintf("  base_images.%s = %s\n", k, shortImageRef(p.pin)), fmt.Sprintf("  base_images.%s = %s (digest %s)\n", k, p.pin, p.digest))
	}
	// The trusted owner the pin is checked against is recorded with the pin
	// (design §3.6): --image-source sets it on the run that pins, and every
	// later reader takes it from here rather than from the flag, which an
	// update run does not even accept.
	next.ImageSource = s.allow()[0]
	// The project's default catalog entry is the base image this run just
	// pinned, so it moves with it: an entry left on the release behind is the
	// runner image every shared job of the project runs, and this stage is the
	// only one that knows the pin the base moved to.
	//
	// The catalog moved is the run's own and not the file's: the entry this
	// run composed before the loop is `e.lc`'s (writeDefaultCatalogEntry,
	// migrateJobModelImages), the file has not it yet, and this stage may run
	// before the stage that writes one either way (RunsBefore, D3475).
	next.ImageCatalog = s.e.lc.ImageCatalog
	for _, k := range slices.Sorted(maps.Keys(want)) {
		s.e.repinDefaultCatalogEntry(&next, host, owner, k, want[k].pin, want[k].item.version)
	}
	// The stage's own confirmation covered the copy; the config line it
	// records is shown as a diff like every config write.
	if err := r.writeLocalConfig(&next, s.e.path, old, true); err != nil {
		return nil, "", err
	}
	// The engine's own view of the local config follows the file it just
	// wrote, so a rerun of this stage in the same process sees the pin and
	// says No changes rather than resolving and confirming it again. Only the
	// members this stage wrote are taken from the file's copy, and never the
	// whole of it: the file is a moment behind the run, and the members the
	// run holds in memory and has not written yet — the profiles
	// createDefaultJobShapes composed before the loop, the catalog entry the
	// same step wrote — are the run's, not this stage's to drop. Which of
	// them are here is why this stage may run before the installation root
	// plans at all (RunsBefore, D3475): it must leave what that stage reads
	// exactly as it found it.
	engine := *s.e.lc
	engine.BaseImages = next.BaseImages
	engine.ImageSource = next.ImageSource
	engine.ImageCatalog = next.ImageCatalog
	*s.e.lc = engine // in place: the run holds the same config, and a publish merges into it
	if !r.o.planOnly {
		r.publishSharedConfig(ctx, &next)
	}
	return from, to, nil
}

// reviewLine is the images stage's line of the run's review screen: what it
// will copy and at what size, read now (read-only), else what it does in
// general when the registries cannot be read yet.
func (s *imagesStage) reviewLine(ctx context.Context) string {
	general := "images:         pins this release's base images by digest through the remote repository and copies the release images your registry lacks (sizes are shown when it copies)"
	items, _, err := s.items(ctx)
	if err != nil || len(items) == 0 || releaseVersion() == "" {
		return general
	}
	m, err := newMirror(ctx, s.e.lc, s.allow())
	if err != nil {
		return general
	}
	pl, err := s.read(ctx, m, items) // m.Log is nil: nothing printed
	if err != nil {
		return general
	}
	n, bytes := pending(pl)
	base := pins(pl)
	if n == 0 && len(base) == 0 {
		return "images:         nothing to copy (the release images are in your registry)"
	}
	var names []string
	for _, p := range base {
		names = append(names, p.item.kind+" (pinned by digest through the remote repository)")
	}
	for _, p := range pl {
		if p.plan != nil && !p.plan.Present {
			names = append(names, strings.TrimPrefix(p.item.label, "base ")+" "+p.item.dst.Tag)
		}
	}
	if n == 0 {
		return "images:         " + strings.Join(names, ", ")
	}
	return fmt.Sprintf("images:         %s (%.1f MB, about $%.2f/month)", strings.Join(names, ", "), float64(bytes)/1e6, float64(bytes)/1e9*storagePerGBMonth)
}

// sourceLine is where the images come from and whether their digests are
// pinned, for the review screen (before the typed name). Two trust anchors
// are named separately, because they are not the same one: a base kind is
// resolved at its release's "-pinned" tag and its cosign signature is
// verified, while a copy's digest is what the source registry says unless
// --expect-digest pins it.
func (s *imagesStage) sourceLine(ctx context.Context) string {
	items, _, err := s.items(ctx)
	expect, _ := parseExpectDigests(s.e.r.o.expectDigests)
	var copied, unpinned, verified []string
	for _, it := range items {
		switch {
		case it.kind != "":
			verified = append(verified, it.kind)
		default:
			copied = append(copied, it.key())
			if expect[it.key()] == "" {
				unpinned = append(unpinned, it.key())
			}
		}
	}
	src := pluginwire.Printable(s.allow()[0])
	var parts []string
	if len(verified) > 0 {
		parts = append(parts, fmt.Sprintf("the base image(s) %s are signature-verified at %s's -pinned tag and pinned by digest through the remote repository", strings.Join(verified, ", "), src))
	}
	// The copy clause belongs to a run that copies, exactly as applyDetail's
	// does: a base-only run (fugaro update --base base, no --firebase-project) pins a
	// base and copies nothing, so "every image copied is pinned with
	// --expect-digest" would claim a copy that did not happen — and a copy
	// is the only thing --expect-digest has anything to do with.
	if len(copied) > 0 {
		if err == nil && len(unpinned) == 0 {
			parts = append(parts, "every image copied is pinned with --expect-digest")
		} else {
			parts = append(parts, "the release tag as it resolves now is the trust anchor for what is copied; NOT pinned with --expect-digest: "+pluginwire.Printable(unpinnedText(unpinned)))
		}
	}
	return "image source: " + src + "; " + strings.Join(parts, "; ")
}
