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
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/image"
	"github.com/dimipaun/fugaro/internal/imagebake"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// The ARM half of each catalog image (D4521, D4523): an operator's update on
// an arm64 machine builds it. Nothing here fails the update.

// armRegistryReader is catalogRegistry's answer when it can read an index.
type armRegistryReader interface {
	image.Platforms
	image.ArmRegistry
}

var (
	armHostArch = runtime.GOARCH
	armRunner   image.Runner // nil is image.ExecRunner
	armGitToken = serviceReadGitToken
	armAuth     = adcDockerConfig
)

// armEntry is a catalog entry whose latest holds no ARM half of its build.
type armEntry struct {
	entry config.Entry
	repo  catalogCheckRepo
	rec   *imagecheck.CatalogRecordState
}

// armDue lists the entries to build. Anything it cannot read is left out:
// the x86 image is what runs without the ARM half.
func (s *imagesStage) armDue(ctx context.Context) []armEntry {
	lc := s.e.lc
	reg, ok := catalogRegistry().(armRegistryReader)
	if !ok || lc == nil || releaseVersion() == "" || s.only != nil {
		return nil
	}
	cat := lc.ImageCatalogEffective(nil)
	if cat == nil || len(cat.Entries) == 0 || fakeEndpointsOnGS(lc, recordReadURL(lc)) {
		return nil
	}
	repos, err := infra.CatalogRepos(lc)
	if err != nil || len(repos) == 0 {
		return nil
	}
	rb, err := openRecordBucket(ctx, recordReadURL(lc))
	if err != nil {
		return nil
	}
	defer func() { _ = rb.Close() }()
	var due []armEntry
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
			children, err := reg.Platforms(ctx, rec.Image+":latest")
			if err != nil || (children["linux/amd64"] == rec.ImageDigest && children["linux/arm64"] != "") {
				continue
			}
			at, assigned, err := catalogResubmitAssignment(lc, e)
			if err != nil || !assigned {
				continue
			}
			due = append(due, armEntry{entry: e, repo: at, rec: rec})
		}
	}
	return due
}

func armElsewhere(due []armEntry) string {
	names := make([]string, len(due))
	for i, d := range due {
		names[i] = pluginwire.Printable(d.entry.Name)
	}
	return fmt.Sprintf("no ARM half for %s: update on an ARM Mac builds it", strings.Join(names, ", "))
}

func armPlanDetail(due []armEntry) string {
	return fmt.Sprintf("builds the ARM half of %d catalog image(s) on this machine", len(due))
}

// armOutcome builds what is due and adds one line per entry to out.
func (s *imagesStage) armOutcome(ctx context.Context, out initflow.Outcome) initflow.Outcome {
	due := s.armDue(ctx)
	if len(due) == 0 {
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
	if armHostArch != "arm64" {
		say(armElsewhere(due))
		return done()
	}
	if err := image.ArmReady(ctx, armRunner); err != nil {
		say("no ARM half built: " + oneLine(err.Error()))
		return done()
	}
	env := s.catalogLeases(ctx)
	defer env.close()
	if env.store == nil {
		say("no ARM half built: this session takes no catalog build lease (operators only)")
		return done()
	}
	for _, d := range due {
		name := pluginwire.Printable(d.entry.Name)
		fmt.Fprintf(w, "  building the ARM half of %s\n", name)
		var log strings.Builder
		if err := s.armBuild(ctx, env, d, &log); err != nil {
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
func (s *imagesStage) armBuild(ctx context.Context, env catalogLeaseEnv, d armEntry, log io.Writer) error {
	lc, name := s.e.lc, d.entry.Name
	switch {
	case d.repo.Provider != gitprov.KindGitHub:
		return errors.New("its source is not on GitHub, which your read token cannot clone")
	case len(d.entry.Downloads) > 0:
		return errors.New("its downloads are fetched only by Cloud Build")
	}
	hold, err := imagecheck.TakeLease(ctx, env.store, imagecheck.NewLease(name, catalogLeaseHolder(), time.Now()))
	switch {
	case errors.Is(err, imagecheck.ErrLeaseHeld):
		return errors.New("another update holds its build lease")
	case err != nil:
		return fmt.Errorf("its build lease needs an operator: %w", err)
	}
	defer func() { _ = imagecheck.ReleaseLease(ctx, env.store, hold) }()

	rb, err := openRecordBucket(ctx, recordReadURL(lc))
	if err != nil {
		return err
	}
	defer func() { _ = rb.Close() }()
	key, err := config.CatalogDockerfileKey(name)
	if err != nil {
		return err
	}
	def, _, err := rb.ReadMax(ctx, key, catalog.MaxDockerfileBytes)
	if err != nil {
		return fmt.Errorf("reading its definition: %w", err)
	}
	if sum := sha256.Sum256(def); hex.EncodeToString(sum[:]) != d.rec.DefinitionSHA256 {
		return errors.New("its definition changed since the last build")
	}
	// The catalog's own reading of an inline definition refuses a secret mount
	// (D4525: no build secret reaches a Mac).
	if _, err := catalog.Resolve(ctx, nil, "", config.Entry{Name: name, Source: config.Source{Kind: config.SourceInline, Inline: string(def)}}); err != nil {
		return err
	}
	baked, err := catalogBakedRepos(def, name)
	if err != nil {
		return err
	}
	if len(baked) > 1 {
		return errors.New("it bakes several repositories, and your read token covers one")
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
	token, err := armGitToken(ctx, lc, d.repo.Repo)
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
		Credential: "https://x-access-token:" + token + "@github.com\n",
		Context:    d.entry.Source.Context,
		RepoURL:    d.repo.RepoURL, Branch: d.repo.BaseBranch, Commit: commit,
		Selftest: selftest, Env: auth, Log: log, Run: armRunner,
		Registry: catalogRegistry().(armRegistryReader),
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

// serviceReadGitToken is the operator's own read mint for one repository
// (GitHubReadPath), through the credentials service.
func serviceReadGitToken(ctx context.Context, lc *localcfg.Config, repo string) (string, error) {
	open := serviceRepoOpener(lc, openSurveyProvider, "building a catalog image's ARM half", func(string) {})
	p, _, err := open(ctx, gitprov.KindGitHub, repo)
	if err != nil {
		return "", err
	}
	auth, err := p.GitAuth(ctx, 10*time.Minute)
	return auth.Token, err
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
