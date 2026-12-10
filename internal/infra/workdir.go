package infra

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	terraform "github.com/dimipaun/fugaro/deploy/terraform"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// The files and state prefixes of a root's workdir.
const (
	// StatePrefixInstallation is where the installation's state lives in
	// the state bucket; each repository's is under StatePrefixRepos.
	StatePrefixInstallation = "fugaro/installation"
	// StatePrefixFirebase is the Firebase root's state (operator-only, like
	// the installation's).
	StatePrefixFirebase = "fugaro/firebase"
	StatePrefixRepos    = "fugaro/repos/"
	// StatePrefixWorkspace is the workspace root's state: the workspace's OWN
	// project's root (internal/cli/workspace_create.go, W3 of the workspaces
	// plan), a workdir of its own so the installation's tfvars and saved plan
	// are never written by an apply of this root.
	StatePrefixWorkspace = "fugaro/workspace"
	// StatePrefixManaged is where the agent-authored root's state lives in
	// D77's dedicated bucket (managed.ManagedStateBucketName). It is a prefix
	// of a bucket of its own, so it carries none of the installation's state
	// and no part of the managed resource prefix (tf.ManagedPrefix, "fmgd-"):
	// the deployer's project-level role is conditioned on the latter, and its
	// access to the state is a binding on that bucket alone.
	StatePrefixManaged = "fugaro/managed"
	VarsFile           = "terraform.tfvars.json"
	BackendFile        = "backend.hcl"
	// BackendBlockFile is the root's own backend block: the file
	// Workdir.WriteBackendBlock writes, and the only backend terraform reads
	// in a managed apply's workdir.
	BackendBlockFile = "fugaro_backend.tf"
	// PlanFile is the saved plan that is shown, guarded and applied.
	PlanFile = "fugaro.tfplan"
)

// The roots the embedded tree holds. The repository root is not one of them
// since ground-rules UO6: no installation applies a per-repository root any
// more, and the only thing that still runs one is the retirement of the root a
// release behind left behind, which reads the tree THAT release wrote into the
// workdir (ReuseWorkdir) rather than one this binary would have to ship.
var terraformRoots = map[string]bool{"installation": true, "firebase": true, "compute": true, "workspace": true}

var projectIDRE = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)

// stateDir and cacheDir are the two directories this package's workdirs are
// built in, through localcfg.UserDir: $XDG_STATE_HOME and $XDG_CACHE_HOME
// first, else the platform's own (%LOCALAPPDATA% on Windows), else
// ~/.local/state and ~/.cache. localcfg owns that rule because it owns the
// config directory the same way; this package used to carry a copy of the
// XDG half of it.
func stateDir(getenv func(string) string) (string, error) {
	d, err := localcfg.UserDir(getenv, runtime.GOOS, localcfg.DirState)
	if err != nil {
		return "", fmt.Errorf("%w, so there is no state directory for the terraform workdirs", err)
	}
	return d, nil
}

func cacheDir(getenv func(string) string) (string, error) {
	d, err := localcfg.UserDir(getenv, runtime.GOOS, localcfg.DirCache)
	if err != nil {
		return "", fmt.Errorf("%w, so there is no cache directory for terraform's provider cache", err)
	}
	return d, nil
}

// InstallationWorkdir is where fugaro update plans the installation of
// project: $XDG_STATE_HOME/fugaro/terraform/<project>/installation, by
// default under ~/.local/state (%LOCALAPPDATA% on Windows).
func InstallationWorkdir(getenv func(string) string, project string) (string, error) {
	if !projectIDRE.MatchString(project) {
		return "", fmt.Errorf("project %q is not a GCP project ID", project)
	}
	state, err := stateDir(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(state, "fugaro", "terraform", project, "installation"), nil
}

// FirebaseWorkdir is where fugaro update --firebase-project plans the Firebase root of
// project: $XDG_STATE_HOME/fugaro/terraform/<project>/firebase. It is a
// workdir of its own, so the installation's tfvars and saved plan are never
// overwritten by the Firebase root's.
func FirebaseWorkdir(getenv func(string) string, project string) (string, error) {
	dir, err := InstallationWorkdir(getenv, project)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(dir), "firebase"), nil
}

// InstallationOutputsWorkdir is where fugaro update reads the
// installation's outputs: a workdir of its own inside the installation's
// (which keeps only its gcp tree and terraform's data directory), so the
// installation's tfvars, imports and saved plan are never rewritten by a
// repository's run.
func InstallationOutputsWorkdir(getenv func(string) string, project string) (string, error) {
	dir, err := InstallationWorkdir(getenv, project)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "outputs"), nil
}

// PluginCache is terraform's provider cache,
// $XDG_CACHE_HOME/fugaro/terraform-plugins (by default under ~/.cache, or
// %LOCALAPPDATA% on Windows).
func PluginCache(getenv func(string) string) (string, error) {
	cache, err := cacheDir(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "fugaro", "terraform-plugins"), nil
}

// WorkspaceWorkdir is where fugaro setup and fugaro update plan the
// workspace root of project: $XDG_STATE_HOME/fugaro/terraform/<project>/workspace,
// beside the installation's workdir and the Firebase root's. It applies to the
// project the WORKSPACE is named after — a project of the workspace's own, not
// of a member's — and its root creates the workspace's own service account and
// the one grant that reaches the workspace's database. A workdir of its own,
// for the reason the Firebase root's is one: the installation's tfvars, imports
// and saved plan must never be written by an apply of another root, and a plan
// saved by one root must never be gated and applied as another's.
func WorkspaceWorkdir(getenv func(string) string, project string) (string, error) {
	dir, err := InstallationWorkdir(getenv, project)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(dir), "workspace"), nil
}

// ManagedWorkdir is where fugaro managed apply works on the agent-authored
// root of project: $XDG_STATE_HOME/fugaro/terraform/<project>/managed, beside
// the installation's workdir and never the checkout the root is read from
// (docs/managed-projects/spec.md, D76). A workdir of its own, for the same
// reason the Firebase root's is one: the installation's tfvars, imports and
// saved plan must never be written by an apply of another root, and a plan
// saved by one root must never be gated and applied as another's.
func ManagedWorkdir(getenv func(string) string, project string) (string, error) {
	dir, err := InstallationWorkdir(getenv, project)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(dir), "managed"), nil
}

// Workdir is a disposable directory terraform runs a root in: Dir holds the
// CLI config and terraform's data directory, Root the root's files.
type Workdir struct {
	Dir, Root string
	// PrevVars is the root's terraform.tfvars.json as the workdir held it
	// BEFORE this one was prepared, or nil when it held none (a first run).
	//
	// PrepareWorkdir rebuilds the tree afresh, so by the time a caller runs
	// the file is gone — and a caller that has to carry ONE key of it forward
	// (infra.CarriedCredentialsService, the credentials service's block) has
	// only this copy. Reading it after the rebuild is the bug this field
	// exists to prevent: the read answers "there is no tfvars", the key is
	// dropped from the rewritten document, and the next plan is the service's
	// destruction — which the bundle container's prevent_destroy refuses, so
	// the run fails rather than applies anything.
	PrevVars []byte
}

// WorkdirVarsPath is where the root's tfvars live inside a workdir dir.
func WorkdirVarsPath(dir, root string) string {
	return filepath.Join(dir, "gcp", "roots", root, VarsFile)
}

// ReadWorkdirVars reads the tfvars a workdir dir holds for root: nil when it
// holds none, and an error when one is there and cannot be read — a tfvars
// this program cannot read is not permission to carry nothing forward.
func ReadWorkdirVars(dir, root string) ([]byte, error) {
	return readVarsFile(WorkdirVarsPath(dir, root))
}

// WriteWorkdirVars writes the tfvars of root into a workdir dir, for the one
// writer that holds no Workdir of its own: a stage that converges another
// root's own tree and owes the installation's document a change — the
// repository retirement dropping the credentials rows of the per-repository
// jobs it took down (ForgetRetiredRepoJobAccounts) comes through here. The
// mode is Workdir.WriteVars' own, because the document is the same file
// whichever way it is written.
func WriteWorkdirVars(dir, root string, data []byte) error {
	return os.WriteFile(WorkdirVarsPath(dir, root), data, 0o600)
}

// Vars reads the tfvars this workdir holds for its own root RIGHT NOW, or nil
// when it holds none: the document as some stage of the run has left it, which
// is not the same as Workdir.PrevVars — the snapshot PrepareWorkdir took
// before it rebuilt the tree.
//
// The difference is the whole reason this exists: the deploy writes the
// credentials service's block into these tfvars in the middle of a run, and a
// LATER stage that rebuilds the document from its spec (prepare, called by the
// compute stage's read of the installation's outputs) has to carry that key
// forward from the document as it stands, not from the run's opening snapshot.
func (w *Workdir) Vars() ([]byte, error) {
	return readVarsFile(filepath.Join(w.Root, VarsFile))
}

// readVarsFile is the one read both of the above are: a missing file is
// "nothing there" (nil, no error), and any other failure is returned, because
// a tfvars this program cannot read is not permission to carry nothing
// forward.
func readVarsFile(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("reading the workdir's %s: %w", VarsFile, err)
	}
	return b, nil
}

// PrepareWorkdir makes dir (mode 0700) and writes the embedded tree into
// it afresh, so no file of an earlier run (or an older fugaro) is planned.
// Terraform's data directory (dir/.terraform) is kept. The root named root
// is where terraform runs.
//
// What it removes is exactly one thing: dir/gcp, the tree it is about to
// write again. Everything else under dir stays — above all the root's own
// lock file (workdirlock.go), which the run took at the door and holds
// while this rebuilds the tree — and no other directory is touched at all,
// so preparing one root never deletes another root's files, nor its own
// lock. TestPrepareWorkdirTouchesOnlyItsRoot is that promise.
func PrepareWorkdir(dir, root string) (*Workdir, error) {
	if !terraformRoots[root] {
		return nil, fmt.Errorf("no Terraform root %q", root)
	}
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("the workdir %s is not an absolute path", dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// MkdirAll leaves an existing directory's mode alone.
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	// The root's tfvars of the run before this one, read BEFORE the tree is
	// rebuilt: os.RemoveAll below deletes them with everything else, and a
	// caller that has to carry a key forward (CarriedCredentialsService) can
	// only do that from this copy (Workdir.PrevVars).
	prev, err := ReadWorkdirVars(dir, root)
	if err != nil {
		return nil, err
	}
	tree := filepath.Join(dir, "gcp")
	if err := os.RemoveAll(tree); err != nil {
		return nil, err
	}
	err = fs.WalkDir(terraform.FS, "gcp", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		out := filepath.Join(dir, filepath.FromSlash(p))
		if d.IsDir() {
			return os.MkdirAll(out, 0o700)
		}
		b, err := fs.ReadFile(terraform.FS, p)
		if err != nil {
			return err
		}
		return os.WriteFile(out, b, 0o600)
	})
	if err != nil {
		return nil, fmt.Errorf("writing the Terraform tree into %s: %w", dir, err)
	}
	return &Workdir{Dir: dir, Root: filepath.Join(tree, "roots", root), PrevVars: prev}, nil
}

// ErrNoTree is ReuseWorkdir's answer when dir holds no copy of the root: the
// tree a release behind wrote there is not on this machine (ground-rules UO6).
// A caller must not fail on it — the retirement, whose run goes on — and each
// names what it does instead: the retirement plans the destroy from a root of
// its own (PrepareRepoDestroyWorkdir, #5124), and --forget, which was asked for
// a rollback this machine cannot make, names the manual removal the release
// notes describe (D3457).
var ErrNoTree = errors.New("the workdir holds no copy of the root")

// ReuseWorkdir opens the tree dir ALREADY holds for root, without writing one:
// the workdir as the release behind left it. It answers an error when dir
// holds no tree of that root, and it never removes anything.
//
// It is what the repository root is left with since ground-rules UO6: the
// binary ships no repository root any more, so the only run that can still
// need one is the retirement of the root a release behind applied
// (retireSharedRoot), and the tree that release wrote into its own workdir is
// exactly the configuration that state was applied with — a binary of a later
// release rebuilding it from its own tree could plan something else, and
// PrepareWorkdir's RemoveAll would delete the one tree there is. What it is
// NOT a fence: a workdir this release finds empty is a machine that never ran
// the release behind's update for this repository, and each caller names what
// it does instead (ErrNoTree): the retirement writes a destroy-only root of its
// own and goes on (#5124), and --forget names the manual removal the release
// notes describe (D3457). The tree it does open is held to CopyRoot's rule — no
// symlink under it — because it is a tree this binary did not write and a plan
// reads the root's own files.
func ReuseWorkdir(dir, root string) (*Workdir, error) {
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("the workdir %s is not an absolute path", dir)
	}
	tree := filepath.Join(dir, "gcp", "roots", root)
	switch st, err := os.Stat(tree); {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("the workdir %s holds no %s root: %w", dir, root, ErrNoTree)
	case err != nil:
		return nil, err
	case !st.IsDir():
		return nil, fmt.Errorf("%s is not a directory", tree)
	}
	// This tree is one this binary did not write, so it is held to the rule
	// CopyRoot holds a tree it copies to: a plan reads the root's own files,
	// and a symlink under it is a file that is somewhere else. The tree is the
	// workdir's own, owned by the user the run is, so this is a mistake caught
	// rather than an attack refused.
	if err := noSymlinksUnder(tree); err != nil {
		return nil, err
	}
	return &Workdir{Dir: dir, Root: tree}, nil
}

// noSymlinksUnder refuses a symlink anywhere under root, `.terraform` aside
// (the provider cache an init wrote there, which is no part of the tree).
func noSymlinksUnder(root string) error {
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p != root && d.IsDir() && d.Name() == ".terraform" {
			return fs.SkipDir
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symlink, and a managed apply reads the root's own tree alone", p)
		}
		return nil
	})
}

// WriteVars writes the root's terraform.tfvars.json.
func (w *Workdir) WriteVars(data []byte) error {
	return os.WriteFile(filepath.Join(w.Root, VarsFile), data, 0o600)
}

var bucketNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,61}[a-z0-9]$`)

// WriteBackend writes backend.hcl, the GCS backend's configuration (for
// anyone running terraform in the workdir by hand), and returns the same
// settings for terraform init.
func (w *Workdir) WriteBackend(bucket, prefix string) (map[string]string, error) {
	if !bucketNameRE.MatchString(bucket) {
		return nil, fmt.Errorf("the state bucket %q is not a bucket name", bucket)
	}
	if prefix == "" {
		return nil, errors.New("the state prefix is empty")
	}
	hcl := "bucket = " + strconv.Quote(bucket) + "\nprefix = " + strconv.Quote(prefix) + "\n"
	if err := os.WriteFile(filepath.Join(w.Root, BackendFile), []byte(hcl), 0o600); err != nil {
		return nil, err
	}
	return map[string]string{"bucket": bucket, "prefix": prefix}, nil
}

// WriteBackendBlock writes the root's backend block: the file terraform reads
// the backend from, and the one this program sets itself rather than taking
// from the configuration it is about to apply (D77, Task 3.1's residual (a)).
//
// Why a block and not only the -backend-config settings: terraform's
// -backend-config configures a backend the CONFIGURATION declares, and a root
// that declares none keeps the implicit local backend and ignores the settings
// (init warns and carries on). The managed apply's state is D77's bucket or it
// is not an apply, so the block is written here, and the root's own files are
// refused before init if they carry one (managed's preflight), which leaves
// exactly one.
func (w *Workdir) WriteBackendBlock() error {
	hcl := "terraform {\n  backend \"gcs\" {}\n}\n"
	return os.WriteFile(filepath.Join(w.Root, BackendBlockFile), []byte(hcl), 0o600)
}

// managedLockSource is the embedded lock file a managed root's own is cut
// from: the Firebase root's, the one embedded root that pins both of Google's
// providers (hashicorp/google and hashicorp/google-beta), with the versions
// and hashes this release of fugaro was built and tested against.
const managedLockSource = "gcp/roots/firebase/.terraform.lock.hcl"

// LockFile is the name of terraform's dependency lock file in a root.
const LockFile = ".terraform.lock.hcl"

// WriteManagedLock writes the root's dependency lock file: the entries of the
// embedded lock for exactly the providers named (registry addresses, such as
// "registry.terraform.io/hashicorp/google"), in that file's own words.
//
// Why this program writes it rather than taking the root's: terraform init
// runs with -lockfile=readonly (tf.Init), so the lock file decides which
// provider package is accepted — its hashes are what a downloaded or cached
// package is checked against — and a lock the agent wrote would let the agent
// choose the binary that runs, at init and plan, with the deployer's
// credential. The root's own lock is refused by the managed preflight before
// this runs, and this one names the embedded versions and nothing else.
//
// Only the providers the root uses are written, because terraform refuses a
// read-only lock file that carries a provider the configuration does not
// require. A provider the embedded lock does not carry is an error: there is
// no hash this program can vouch for.
func (w *Workdir) WriteManagedLock(providers []string) error {
	src, err := fs.ReadFile(terraform.FS, managedLockSource)
	if err != nil {
		return err
	}
	blocks, err := lockBlocks(string(src))
	if err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("# Written by fugaro managed apply from the lock file embedded in fugaro.\n\n")
	for i, p := range providers {
		body, ok := blocks[p]
		if !ok {
			return fmt.Errorf("the lock file embedded in fugaro carries no entry for %s, so its package cannot be checked", p)
		}
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(body)
	}
	return os.WriteFile(filepath.Join(w.Root, LockFile), []byte(b.String()), 0o600)
}

// lockBlocks splits a lock file into its provider blocks, by address. The
// file is terraform's own output (embedded, never a root's), so the shape is
// fixed: a block opens with `provider "ADDR" {` at the start of a line and
// closes with `}` alone on a line.
func lockBlocks(src string) (map[string]string, error) {
	out := map[string]string{}
	lines := strings.SplitAfter(src, "\n")
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if !strings.HasPrefix(l, "provider \"") {
			continue
		}
		addr, _, ok := strings.Cut(strings.TrimPrefix(l, "provider \""), "\"")
		if !ok {
			return nil, fmt.Errorf("the embedded lock file: a provider line with no closing quote")
		}
		var b strings.Builder
		for ; i < len(lines); i++ {
			b.WriteString(lines[i])
			if strings.TrimRight(lines[i], "\r\n") == "}" {
				break
			}
		}
		out[addr] = b.String()
	}
	return out, nil
}

// CopyRoot prepares dir as the workdir of an agent-authored root read from
// src: the root's files are copied into dir/root afresh, so no file of an
// earlier run (or an older fugaro) is planned, and a .terraform directory
// already there is left alone rather than deleted, as PrepareWorkdir leaves
// the one beside its root. (That is not terraform's data directory here:
// TF_DATA_DIR is <workdir>/.terraform — internal/infra/tf/env.go — and the
// managed apply passes the workdir itself as that workdir while running
// terraform in the root, so the directory this keeps is not the one terraform
// reads.)
//
// The copy is not a convenience: the checkout belongs to the agent and to the
// user, and terraform writes into the directory it runs in (a plan file, a
// .terraform directory, the lock file). Running in the checkout would put
// those beside the configuration under review, and would let a later run of
// this command plan a workdir another root left behind.
//
// What it refuses: src that is not a directory, a symlink in src (a file or a
// directory — a managed apply reads the root's own tree, and a link out of it
// is not that), and a dir inside src — a workdir the copy would write while it
// reads the root. What it does not do: it does not read src's files, so what
// they contain is the preflight's question and not this function's.
func CopyRoot(dir, src string) (*Workdir, error) {
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("the workdir %s is not an absolute path", dir)
	}
	absSrc, err := filepath.Abs(src)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(absSrc)
	switch {
	case err != nil:
		return nil, fmt.Errorf("the root %s: %w", src, err)
	case !st.IsDir():
		return nil, fmt.Errorf("the root %s is not a directory", src)
	}
	root := filepath.Join(dir, "root")
	if rel, err := filepath.Rel(absSrc, root); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("the workdir %s is inside the root %s, and the copy would read what it writes", root, src)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	// The root's own directory is replaced, and a .terraform directory in it is
	// kept rather than deleted with the rest. It is not what saves the provider
	// downloads: terraform consults TF_DATA_DIR, which this workdir's own
	// directory is (the doc comment above), and the plugin cache the CLI config
	// names (tf.terraformrc) is what reuses providers across applies. The skip
	// is left as it stands, so this is the honest description of it rather than
	// a reason.
	data := filepath.Join(root, ".terraform")
	if err := os.MkdirAll(data, 0o700); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Name() == ".terraform" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
			return nil, err
		}
	}
	err = filepath.WalkDir(absSrc, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(absSrc, p)
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symlink, and a managed apply reads the root's own tree alone", p)
		}
		out := filepath.Join(root, rel)
		if d.IsDir() {
			if rel == ".git" {
				return fs.SkipDir
			}
			return os.MkdirAll(out, 0o700)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(out, b, 0o600)
	})
	if err != nil {
		return nil, fmt.Errorf("copying the root %s into %s: %w", src, dir, err)
	}
	return &Workdir{Dir: dir, Root: root}, nil
}
