package cli

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/oauth2/google"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/image"
	"github.com/dimipaun/fugaro/internal/imagebake"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// The ARM half of each catalog image (D4521, D4523): an operator's update on
// an arm64 machine builds it. Nothing here fails the update.

// armRegistryReader is catalogRegistry's answer when it can read an index.
type armRegistryReader interface {
	image.Platforms
	image.ArmRegistry
	CanPush(ctx context.Context, ref string) error
}

const (
	armReadyTimeout = 20 * time.Second
	armBuildTimeout = 30 * time.Minute
)

var (
	armHostArch = runtime.GOARCH
	armRunner   image.Runner // nil is image.ExecRunner
	armGitCred  = serviceGitCredential
	armAuth     = adcDockerConfig
)

// armEntry is a catalog entry whose latest holds no ARM half of its build.
type armEntry struct {
	entry config.Entry
	repo  catalogCheckRepo
	rec   *imagecheck.CatalogRecordState
	def   []byte
	baked []imagebake.Repo
}

// armDue lists the entries to build, and one line for each that never gets an
// ARM half. Anything it cannot read is left out: the x86 image is what runs
// without it. Nothing is due while the project's local_runs.mode is off.
func (s *imagesStage) armDue(ctx context.Context) (due []armEntry, skips []string) {
	lc := s.e.lc
	reg, ok := catalogRegistry().(armRegistryReader)
	if !ok || lc == nil || releaseVersion() == "" || s.only != nil || s.e.newMachine != "" {
		return nil, nil
	}
	cat := lc.ImageCatalogEffective(nil)
	if cat == nil || len(cat.Entries) == 0 || fakeEndpointsOnGS(lc, recordReadURL(lc)) || !s.localRunsOn(ctx) {
		return nil, nil
	}
	repos, err := infra.CatalogRepos(lc)
	if err != nil || len(repos) == 0 {
		return nil, nil
	}
	rb, err := openRecordBucket(ctx, recordReadURL(lc))
	if err != nil {
		return nil, nil
	}
	defer func() { _ = rb.Close() }()
	for _, rs := range repos {
		for _, name := range rs.Entries {
			e, ok := catalogEntryNamed(cat, name)
			if !ok || e.Source.Kind == config.SourceImage {
				continue
			}
			rec, err := catalogEntryRecord(ctx, rb, []string{rs.Slug}, name)
			if err != nil || rec == nil || !gcp.IsDigest(rec.ImageDigest) || !strings.Contains(rec.Image, "-docker.pkg.dev/") {
				continue
			}
			latest := rec.Image + ":latest"
			children, err := reg.Platforms(ctx, latest)
			if err != nil || (children["linux/amd64"] == rec.ImageDigest && children["linux/arm64"] != "") {
				continue
			}
			// A latest that is not the recorded build has nothing to sit beside.
			if now, err := reg.AMD64Digest(ctx, latest); err != nil || now != rec.ImageDigest {
				continue
			}
			at, assigned, err := catalogResubmitAssignment(lc, e)
			if err != nil || !assigned {
				continue
			}
			d := armEntry{entry: e, repo: at, rec: rec}
			key, err := config.CatalogDockerfileKey(name)
			if err != nil {
				continue
			}
			if d.def, _, err = rb.ReadMax(ctx, key, catalog.MaxDockerfileBytes); err != nil {
				continue
			}
			if why := d.refusal(ctx); why != "" {
				skips = append(skips, pluginwire.Printable(name)+": no ARM half: "+why)
				continue
			}
			due = append(due, d)
		}
	}
	return due, skips
}

// refusal is why an entry can never be built here, "" when it can; it also
// reads the checkouts the definition bakes.
func (d *armEntry) refusal(ctx context.Context) string {
	switch {
	case d.repo.Provider != gitprov.KindGitHub && d.repo.Provider != gitprov.KindBitbucket:
		return "its source is on neither GitHub nor Bitbucket"
	case len(d.entry.Downloads) > 0:
		return "its downloads are fetched only by Cloud Build"
	}
	// The catalog's own reading of an inline definition refuses a secret mount
	// (D4525: no build secret reaches a Mac).
	name := d.entry.Name
	if _, err := catalog.Resolve(ctx, nil, "", config.Entry{Name: name, Source: config.Source{Kind: config.SourceInline, Inline: string(d.def)}}); err != nil {
		return "its definition mounts a secret or is not buildable"
	}
	baked, err := catalogBakedRepos(d.def, name)
	if err != nil {
		return "its definition needs a rebuild first"
	}
	if len(baked) > 1 {
		return "it bakes several repositories"
	}
	d.baked = baked
	return ""
}

// localRunsOn is whether the project lets anything run on a person's machine.
func (s *imagesStage) localRunsOn(ctx context.Context) bool {
	var node *projectpolicy.LocalRuns
	if p := nodePolicy(ctx, s.e.r.policyMemo(), s.e.lc); p != nil {
		node = p.LocalRuns
	}
	l := localRunsForPublish(s.e.lc, node)
	return l != nil && l.Mode != "" && l.Mode != projectpolicy.LocalRunsOff
}

func armElsewhere(due []armEntry) string {
	names := make([]string, len(due))
	for i, d := range due {
		names[i] = pluginwire.Printable(d.entry.Name)
	}
	return fmt.Sprintf("no ARM half for %s: update on an ARM Mac builds it", strings.Join(names, ", "))
}

// admitArm is the managed gate's judgement of one operator's build, its kill
// switch read first (D1013).
func (s *imagesStage) admitArm(ctx context.Context, gate *buildManaged, conds initflow.Conditions, d armEntry) error {
	if !gate.standsIn(conds) {
		return nil
	}
	lc := s.e.lc
	caller, err := userCallerLookup(ctx)
	if err != nil {
		return errors.New("who is building it could not be read")
	}
	p := buildPlan{
		Repo: d.repo.Repo, Slug: d.repo.Slug, Origin: d.repo.Repo, Entry: d.entry.Name, Entries: []string{d.entry.Name},
		Kind: config.BaseKind, Base: d.rec.BaseRef, Account: caller, Registry: d.rec.Image, Machine: "linux/arm64",
		What: fmt.Sprintf("%s builds the ARM half of %s on this machine and writes %s:latest", caller, d.entry.Name, d.rec.Image),
	}
	err = gate.admitWith(ctx, s.e.r.cmd, conds, d.entry, p, func(p buildPlan, killRule string) ([]string, []string) {
		return armRules(lc, p, killRule)
	})
	if err != nil {
		fmt.Fprintln(s.e.r.stageDetail(), oneLine(err.Error()))
		return errors.New("the managed project's gate refused it")
	}
	return nil
}

// armRules is the row of an operator's own build: a person, not the build
// identity, pushes into this installation's registry with the switches off.
func armRules(lc *localcfg.Config, p buildPlan, killRule string) (rules, refused []string) {
	rule := func(ok bool, text string) {
		if ok {
			rules = append(rules, text)
		} else {
			refused = append(refused, text)
		}
	}
	rule(p.Account != "" && !strings.Contains(p.Account, gcp.BuildIdentityEmail(lc.GCPProject)), "the build is a person's own, never the build identity's ("+safetext.Field(p.Account)+")")
	host, err := infra.RegistryHost(lc)
	rule(err == nil && strings.HasPrefix(p.Registry, host+"/"), "the build pushes into this installation's own registry ("+safetext.Field(p.Registry)+")")
	if killRule != "" {
		refused = append(refused, killRule)
	} else {
		rules = append(rules, "the project's kill switch is off")
	}
	return rules, refused
}

func armPlanDetail(due []armEntry) string {
	return fmt.Sprintf("builds the ARM half of %d catalog image(s) on this machine", len(due))
}

// armOutcome builds what is due and adds one line per entry to out.
func (s *imagesStage) armOutcome(ctx context.Context, out initflow.Outcome) initflow.Outcome {
	due, skips := s.armDue(ctx)
	if len(due) == 0 && len(skips) == 0 {
		return out
	}
	w := s.e.r.w
	var parts []string
	if out.Detail != "" && out.Detail != "No changes" {
		parts = append(parts, out.Detail)
	}
	say := func(line string) {
		fmt.Fprintf(w, "  %s\n", line)
		parts = append(parts, line)
	}
	done := func() initflow.Outcome {
		out.Detail = strings.Join(parts, "; ")
		return out
	}
	for _, line := range skips {
		say(line)
	}
	if len(due) == 0 {
		return done()
	}
	if armHostArch != "arm64" {
		say(armElsewhere(due))
		return done()
	}
	refuse := func(why string) initflow.Outcome {
		say("no ARM half built: " + why)
		return done()
	}
	ready, cancel := context.WithTimeout(ctx, armReadyTimeout)
	err := image.ArmReady(ready, armRunner)
	cancel()
	if err != nil {
		return refuse(err.Error())
	}
	lc := s.e.lc
	// The catalog's images are the project admin's (F19), as their rebuild is.
	if err := accessGateProject(ctx, lc, nil, "nothing was built", "building a catalog image's ARM half"); err != nil {
		var denied *accessDenied
		if errors.As(err, &denied) {
			return refuse("project admins only")
		}
		return refuse(oneLine(err.Error()))
	}
	env := s.catalogLeases(ctx)
	defer env.close()
	if env.store == nil {
		return refuse("this session takes no catalog build lease (operators only)")
	}
	reg, ok := catalogRegistry().(armRegistryReader)
	if !ok {
		return done()
	}
	if err := reg.CanPush(ctx, due[0].rec.Image); err != nil {
		return refuse(oneLine(err.Error()) + "; `fugaro update` grants listed operators")
	}
	cmd := s.e.r.cmd
	conds := initflow.Conditions{Terminal: stdinIsTerminal(cmd.InOrStdin()), Agent: agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin()))}
	gate := openBuildManaged(ctx, &cloudEnv{lc: lc}, conds)
	for _, d := range due {
		name := pluginwire.Printable(d.entry.Name)
		fmt.Fprintf(w, "  building the ARM half of %s\n", name)
		var log strings.Builder
		build, cancel := context.WithTimeout(ctx, armBuildTimeout)
		err := s.armBuild(build, env, gate, conds, d, &log)
		cancel()
		if err != nil {
			fmt.Fprint(s.e.r.stageDetail(), log.String())
			say(name + ": no ARM half: " + oneLine(err.Error()))
			continue
		}
		out.Changed = true
		say(name + ": ARM half built")
	}
	return done()
}

// armBuild builds one entry's ARM half under its catalog build lease.
func (s *imagesStage) armBuild(ctx context.Context, env catalogLeaseEnv, gate *buildManaged, conds initflow.Conditions, d armEntry, log io.Writer) error {
	lc, name := s.e.lc, d.entry.Name
	hold, err := imagecheck.TakeLease(ctx, env.store, imagecheck.NewLease(name, catalogLeaseHolder(), time.Now()))
	switch {
	case errors.Is(err, imagecheck.ErrLeaseHeld):
		return errors.New("another update holds its build lease")
	case err != nil:
		return fmt.Errorf("its build lease needs an operator: %w", err)
	}
	defer func() {
		// The build's own context may be spent or cancelled by now.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), armReadyTimeout)
		defer cancel()
		_ = imagecheck.ReleaseLease(ctx, env.store, hold)
	}()
	if err := s.admitArm(ctx, gate, conds, d); err != nil {
		return err
	}

	rb, err := openRecordBucket(ctx, recordReadURL(lc))
	if err != nil {
		return err
	}
	defer func() { _ = rb.Close() }()
	def, baked := d.def, d.baked
	if sum := sha256.Sum256(def); hex.EncodeToString(sum[:]) != d.rec.DefinitionSHA256 {
		return errors.New("its definition changed since the last build")
	}
	commit := d.rec.SourceCommit
	if d.entry.Source.Context != "" {
		commit = d.rec.ContextCommit
	}
	cloneDockerfile, cloneScript, err := gcp.CatalogCloneFiles(gcp.CatalogBuildSpec{
		GitProvider: d.repo.Provider, RepoURL: d.repo.RepoURL, Baked: baked, Context: d.entry.Source.Context,
	})
	if err != nil {
		return err
	}
	bakedDir, _ := imagebake.BakedDir(def)
	selftest, err := catalogSmokeSpec(d.repo, commit, bakedDir)
	if err != nil {
		return err
	}
	host, err := infra.RegistryHost(lc)
	if err != nil {
		return err
	}
	auth, cleanup, err := armAuth(ctx, strings.Split(host, "/")[0])
	if err != nil {
		return fmt.Errorf("signing Docker in to the registry: %w", err)
	}
	defer cleanup()
	credential, err := armGitCred(ctx, lc, d.repo)
	if err != nil {
		return fmt.Errorf("reading its source: %w", err)
	}
	base := d.rec.BaseRef
	if d.rec.BaseDigest != "" {
		base, _, _ = strings.Cut(base, "@")
		base += "@" + d.rec.BaseDigest
	}
	b := image.ArmBuild{
		Image: d.rec.Image, Amd64: d.rec.ImageDigest, Base: base,
		Dockerfile: def, CloneDockerfile: cloneDockerfile, CloneScript: cloneScript,
		Credential: credential,
		Context:    d.entry.Source.Context,
		RepoURL:    d.repo.RepoURL, Branch: d.repo.BaseBranch, Commit: commit,
		Selftest: selftest, Env: auth, Log: log, Run: armRunner,
		Registry: catalogRegistry().(armRegistryReader),
		Written:  gate.recorded,
		Recorded: func(ctx context.Context) (string, error) {
			rec, err := catalogEntryRecord(ctx, rb, []string{d.repo.Slug}, name)
			if err != nil || rec == nil {
				return "", cmp.Or(err, errors.New("its build record is gone"))
			}
			return rec.ImageDigest, nil
		},
	}
	if len(baked) > 0 {
		b.Baked = imagebake.BakedImage
	}
	return b.Publish(ctx)
}

// serviceGitCredential is what the clone step reads one repository with, as the
// operator: GitHub's read mint, or for Bitbucket a git config that sends the
// fetch through the service's proxy with their own ID token.
func serviceGitCredential(ctx context.Context, lc *localcfg.Config, r catalogCheckRepo) (string, error) {
	const what = "building a catalog image's ARM half"
	if r.Provider == gitprov.KindBitbucket {
		service, err := checkBuildServiceURL(repoServiceURL(lc, r.Repo))
		if err != nil {
			return "", err
		}
		id, err := sharedPersonTokens(what)(service).present(ctx)
		if err != nil {
			return "", err
		}
		return bitbucketPersonGitConfig(service, id)
	}
	open := serviceRepoOpener(lc, openSurveyProvider, what, func(string) {})
	p, _, err := open(ctx, gitprov.KindGitHub, r.Repo)
	if err != nil {
		return "", err
	}
	auth, err := p.GitAuth(ctx, 10*time.Minute)
	if err != nil {
		return "", err
	}
	return "https://x-access-token:" + auth.Token + "@github.com\n", nil
}

func bitbucketPersonGitConfig(service, id string) (string, error) {
	// A JWT's alphabet: anything else could write a second config line.
	if id == "" || strings.Trim(id, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-") != "" {
		return "", errors.New("your identity token is not one clean value")
	}
	proxy := service + credsvc.BitbucketProxyPrefix
	return fmt.Sprintf("[url %q]\n\tinsteadOf = %s\n[http %q]\n"+
		"\textraHeader = Authorization: Bearer %s\n\textraHeader = %s: %s\n\textraHeader = %s: 1\n",
		proxy, buildGrantOrigin, proxy, id, credsvc.HeaderPersonIdentity, id, credsvc.HeaderPersonProxy), nil
}

// adcDockerConfig signs docker in to the registry with the operator's ADC in a
// config of its own, so the person's Docker config is never written. It keeps
// their context, builders and plugins.
func adcDockerConfig(ctx context.Context, host string) ([]string, func(), error) {
	ts, err := google.DefaultTokenSource(ctx, "https://www.googleapis.com/auth/cloud-platform")
	if err != nil {
		return nil, nil, err
	}
	tok, err := ts.Token()
	if err != nil {
		return nil, nil, err
	}
	own := os.Getenv("DOCKER_CONFIG")
	if own == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, nil, err
		}
		own = filepath.Join(home, ".docker")
	}
	var user struct {
		CurrentContext string `json:"currentContext,omitempty"`
	}
	if data, err := os.ReadFile(filepath.Join(own, "config.json")); err == nil {
		_ = json.Unmarshal(data, &user)
	}
	data, err := json.Marshal(map[string]any{
		"currentContext": user.CurrentContext,
		"auths":          map[string]any{host: map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte("oauth2accesstoken:" + tok.AccessToken))}},
	})
	if err != nil {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp("", "fugaro-docker-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	if err := os.WriteFile(filepath.Join(dir, "config.json"), data, 0o600); err != nil {
		cleanup()
		return nil, nil, err
	}
	for _, sub := range []string{"contexts", "cli-plugins", "buildx"} {
		if _, err := os.Stat(filepath.Join(own, sub)); err == nil {
			if err := os.Symlink(filepath.Join(own, sub), filepath.Join(dir, sub)); err != nil {
				cleanup()
				return nil, nil, err
			}
		}
	}
	return []string{"DOCKER_CONFIG=" + dir}, cleanup, nil
}
