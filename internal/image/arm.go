package image

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov/github"
)

// ArmRegistry reads what a catalog tag resolves to.
type ArmRegistry interface {
	Digest(ctx context.Context, ref string) (string, error)
	AMD64Digest(ctx context.Context, ref string) (string, error)
}

// ArmBuild is one catalog entry's linux/arm64 build on this machine, and its
// publication beside the recorded x86 image under latest (D4521, D4522).
type ArmBuild struct {
	Image string // the entry's image, without a tag
	Amd64 string // the recorded x86 digest, the only one latest is indexed with
	Base  string // the base image, pinned

	Dockerfile []byte
	// The clone build of the cloud's own clone step, which alone is handed
	// Credential, a git credential-store line.
	CloneDockerfile, CloneScript, Credential string
	Baked                                    string // the image tag of the baked checkouts, "" for none
	Context                                  string // the checkout's subdirectory to build, "" for none
	RepoURL, Branch, Commit                  string
	Selftest                                 []byte

	Env      []string // added to every docker command
	Log      io.Writer
	Run      Runner // nil means ExecRunner
	Registry ArmRegistry
	// Written runs once latest has been written.
	Written func(ctx context.Context) error
	// Recorded is the x86 digest the entry's build record names now.
	Recorded func(ctx context.Context) (string, error)
}

// ArmReady reports why this machine cannot build: no Docker daemon or no buildx.
func ArmReady(ctx context.Context, run Runner) error {
	if run == nil {
		run = ExecRunner
	}
	if err := run(ctx, Cmd{Name: "docker", Args: []string{"buildx", "version"}, Stdout: io.Discard}); err != nil {
		return errors.New("docker buildx is not available")
	}
	if err := run(ctx, Cmd{Name: "docker", Args: []string{"info"}, Stdout: io.Discard}); err != nil {
		return errors.New("Docker is not running")
	}
	return nil
}

// Publish builds the ARM image, smoke-tests and pushes it, and points latest
// at an index of it and the recorded x86 image. It never writes latest over an
// x86 digest other than the one just read (O5).
func (b ArmBuild) Publish(ctx context.Context) error {
	if b.Run == nil {
		b.Run = ExecRunner
	}
	docker := func(stdin []byte, out io.Writer, args ...string) error {
		c := Cmd{Name: "docker", Args: args, Env: b.Env, Stdout: out, Stderr: b.Log}
		if stdin != nil {
			c.Stdin = bytes.NewReader(stdin)
		}
		err := b.Run(ctx, c)
		if err != nil && b.Log != nil {
			fmt.Fprintln(b.Log, err)
		}
		return err
	}
	dir, err := os.MkdirTemp("", "fugaro-arm-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	clone, entry, cred := filepath.Join(dir, "clone"), filepath.Join(dir, "entry"), filepath.Join(dir, "git-credentials")
	for _, d := range []string{clone, entry} {
		if err := os.Mkdir(d, 0o755); err != nil {
			return err
		}
	}
	for name, data := range map[string]string{
		filepath.Join(clone, "Dockerfile"): b.CloneDockerfile,
		filepath.Join(clone, "clone.sh"):   b.CloneScript,
		filepath.Join(entry, "Dockerfile"): string(b.Dockerfile),
		cred:                               b.Credential,
	} {
		if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
			return err
		}
	}
	// COPY keeps the mode and makes root the owner; the clone step runs as 1000.
	if err := os.Chmod(filepath.Join(clone, "clone.sh"), 0o644); err != nil {
		return err
	}
	// The docker context's own builder sees local images, which the entry's
	// COPY --from=fugaro-checkout needs; a container builder does not.
	var current bytes.Buffer
	if err := docker(nil, &current, "context", "show"); err != nil {
		return errors.New("docker context show failed")
	}
	build := []string{"buildx", "build", "--builder", strings.TrimSpace(current.String()), "--platform", "linux/arm64", "--provenance=false", "--progress", "plain"}
	args := func(more ...string) []string { return append(append([]string{}, build...), more...) }

	u := strings.TrimPrefix(b.RepoURL, "https://")
	host, _, _ := strings.Cut(u, "/")
	cloneArgs := func(more ...string) []string {
		return args(append([]string{
			"--file", filepath.Join(clone, "Dockerfile"),
			"--build-arg", "FUGARO_BASE=" + b.Base,
			"--build-arg", "REPO_URL=" + b.RepoURL,
			"--build-arg", "COMMIT=" + b.Commit,
			"--build-arg", "REPO_HOST=" + host,
			"--build-arg", "GITHUB_API=" + github.DefaultBaseURL,
			"--secret", "id=git-credentials,src=" + cred,
		}, append(more, clone)...)...)
	}
	if err := docker(nil, b.Log, cloneArgs("--load", "--target", "checkout", "--tag", "fugaro-checkout")...); err != nil {
		return errors.New("the clone failed")
	}
	if b.Baked != "" {
		if err := docker(nil, b.Log, cloneArgs("--load", "--target", "baked", "--tag", b.Baked)...); err != nil {
			return errors.New("the clone failed")
		}
	}
	contextDir := entry
	if b.Context != "" {
		src := filepath.Join(dir, "src")
		if err := docker(nil, b.Log, cloneArgs("--target", "checkout", "--output", "type=local,dest="+src)...); err != nil {
			return errors.New("the clone failed")
		}
		if contextDir, err = inside(src, b.Context); err != nil {
			return err
		}
	}

	arm := b.Image + ":latest-arm64"
	created := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	if err := docker(nil, b.Log, args("--load",
		"--build-arg", "FUGARO_BASE="+b.Base,
		"--build-arg", "REPO_URL="+b.RepoURL,
		"--build-arg", "BASE_BRANCH="+b.Branch,
		"--build-arg", "FUGARO_BUILT_AT="+created,
		"--build-arg", "FUGARO_COMMIT="+b.Commit,
		"--label", "org.opencontainers.image.revision="+b.Commit,
		"--label", "org.opencontainers.image.created="+created,
		"--file", filepath.Join(entry, "Dockerfile"), "--tag", arm, contextDir)...); err != nil {
		return errors.New("the build failed")
	}

	o := LocalOptions{Tag: arm, Platform: "linux/arm64", Log: b.Log}
	var out bytes.Buffer
	runErr := docker(b.Selftest, &out, "run", "--rm", "-i", "--pull=never", "--platform", o.Platform, "--network", "none", arm, "fugaro", "image", "selftest")
	var rep Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		fmt.Fprintln(b.Log, errors.Join(runErr, err))
		return errors.New("the smoke test printed no report")
	}
	// The root scan reaches docker through b.Env too.
	rep, err = rootScan(ctx, func(ctx context.Context, c Cmd) error {
		c.Env = append(c.Env, b.Env...)
		c.Args = slices.Insert(slices.Clone(c.Args), 1, "--pull=never")
		return b.Run(ctx, c)
	}, o, rep)
	if err != nil {
		fmt.Fprintln(b.Log, err)
		return errors.New("the root filesystem scan failed")
	}
	if !rep.Passed {
		return errors.New("the ARM image failed its smoke test")
	}

	if err := docker(nil, b.Log, "push", arm); err != nil {
		return errors.New("the push was refused")
	}
	armDigest, err := b.Registry.Digest(ctx, arm)
	if err != nil {
		return err
	}
	point := func(tag string, more ...string) error {
		if err := docker(nil, b.Log, append([]string{"buildx", "imagetools", "create", "--tag", b.Image + ":" + tag}, more...)...); err != nil {
			return fmt.Errorf("tagging %s was refused", tag)
		}
		return nil
	}
	// The registry's cleanup removes untagged manifests, so both children are
	// tagged (U6), and before the read below, which the write of latest follows
	// at once.
	if err := point("latest-amd64", "--prefer-index=false", b.Image+"@"+b.Amd64); err != nil {
		return err
	}
	latest := b.Image + ":latest"
	now, err := b.Registry.AMD64Digest(ctx, latest)
	if err != nil {
		return err
	}
	if now != b.Amd64 {
		return errors.New("latest moved while it was building")
	}
	if err := point("latest", b.Image+"@"+b.Amd64, b.Image+"@"+armDigest); err != nil {
		return err
	}
	if b.Written != nil {
		if err := b.Written(ctx); err != nil {
			return err
		}
	}
	// A build that landed between the read and the write was just overwritten:
	// its record says so. A latest somebody has written since is left alone.
	if now, err = b.Registry.AMD64Digest(ctx, latest); err != nil || now != b.Amd64 {
		return err
	}
	recorded, err := b.Recorded(ctx)
	if err != nil || recorded == b.Amd64 {
		return err
	}
	if err := point("latest", "--prefer-index=false", b.Image+"@"+recorded); err != nil {
		return err
	}
	return errors.New("a newer build landed; latest points at it")
}

// inside is root's subdirectory sub, refused when a link takes it out of root.
func inside(root, sub string) (string, error) {
	r, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	d, err := filepath.EvalSymlinks(filepath.Join(r, sub))
	if err != nil {
		return "", fmt.Errorf("the context %s is not a directory of the checkout", sub)
	}
	if rel, err := filepath.Rel(r, d); err != nil || !filepath.IsLocal(rel) {
		return "", fmt.Errorf("the context %s resolves outside the checkout", sub)
	}
	return d, nil
}
