package infra

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"
)

// FingerprintMaxAge is how long a stored fingerprint may skip a root's plan
// before the root is planned anyway. A change made by hand in the cloud is
// visible in no input this program renders, so with no maximum age a
// fingerprint would renew itself against one forever (O5). 24 hours is the
// answer D3464 gave.
const FingerprintMaxAge = 24 * time.Hour

// Fingerprint is one Terraform root's inputs, hashed, and the outputs the
// plan or apply that wrote it produced.
//
// Root is the root's state prefix in the state bucket (StatePrefixInstallation,
// RepoStatePrefix): the fingerprint lives beside that root's state and names
// the generation of that state object, so an apply by anything else — another
// command, an older binary, another machine — voids it (F35).
//
// Outputs are the root's `terraform output -json` document as it stood when
// the fingerprint was written, so a stage that skips its plan can still serve
// the outputs later stages read (F29).
type Fingerprint struct {
	Root    string          `json:"root"`
	Hash    string          `json:"hash"`
	Outputs json.RawMessage `json:"outputs,omitempty"`
}

// fingerprintModulesDir is the embedded tree directory every root's modules
// live under: a change to any of them is a change to every root that calls
// it, so the hash covers it beside the root's own directory.
const fingerprintModulesDir = "gcp/modules"

// FingerprintInputs are what ComputeFingerprint hashes. Every one of them is
// a file or a version, never a clock, a path on this machine or a value read
// from the cloud, so two machines that hold the same tree, tfvars and
// versions compute the same hash.
type FingerprintInputs struct {
	// Tree is the embedded Terraform tree (terraform.FS), and Dir the root's
	// directory in it, such as "gcp/roots/installation".
	Tree fs.FS
	Dir  string
	// Tfvars are the root's rendered terraform.tfvars.json, byte for byte:
	// what the run is about to plan with, not what the workdir held before.
	Tfvars []byte
	// Release is this fugaro release, and TerraformVersion the terraform
	// binary's version: a plan made by a different pair of them is not the
	// plan this fingerprint stands for.
	Release          string
	TerraformVersion string
}

// ComputeFingerprint hashes a root's inputs: the rendered tfvars, the
// embedded tree of the root and its shared modules, the fugaro release and
// the terraform binary's version. The digest is hex sha256, and it moves when
// any one input moves.
func ComputeFingerprint(in FingerprintInputs) (string, error) {
	h := sha256.New()
	field := func(b []byte) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(b)))
		h.Write(n[:])
		h.Write(b)
	}
	field([]byte(in.Release))
	field([]byte(in.TerraformVersion))
	field(in.Tfvars)
	for _, dir := range []string{in.Dir, fingerprintModulesDir} {
		names, err := fingerprintFiles(in.Tree, dir)
		if err != nil {
			return "", err
		}
		for _, name := range names {
			b, err := fs.ReadFile(in.Tree, name)
			if err != nil {
				return "", fmt.Errorf("reading the embedded %s: %w", name, err)
			}
			field([]byte(name))
			field(b)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// fingerprintFiles lists the files under dir, sorted, so the same tree hashes
// the same way whatever order WalkDir happens to visit it in.
func fingerprintFiles(tree fs.FS, dir string) ([]string, error) {
	var out []string
	err := fs.WalkDir(tree, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walking the embedded %s: %w", dir, err)
	}
	slices.Sort(out)
	return out, nil
}

// FingerprintStale reports whether a fingerprint object last updated at
// updated may no longer skip its root's plan at now. The age is the object's
// own server time, never a local clock, and an updated in the future — a
// clock this program cannot trust — is stale rather than fresh.
func FingerprintStale(updated, now time.Time) bool {
	age := now.Sub(updated)
	return age < 0 || age > FingerprintMaxAge
}

// FingerprintStore reads and writes the fingerprints of one project's
// Terraform roots. Read's time is the fingerprint object's own Updated; its
// bool is false when there is no usable fingerprint — none at all, or one the
// root's state has moved past.
type FingerprintStore interface {
	Read(ctx context.Context, root string) (Fingerprint, time.Time, bool, error)
	Write(ctx context.Context, fp Fingerprint) error
}

// checkRoot refuses a root that names no state prefix: the fingerprint is
// keyed by that prefix, and an empty one is the key of every root at once, so
// two roots would share one fingerprint and one of them would skip a plan it
// needed.
func checkRoot(root string) error {
	if strings.TrimSuffix(root, "/") == "" {
		return fmt.Errorf("a fingerprint names a root's state prefix, and %q names none", root)
	}
	return nil
}

// fingerprintObject is where a root's fingerprint lives in the state bucket:
// beside the state it names, under fugaro/, which only operators may write
// (google_storage_bucket_iam_member.state).
func fingerprintObject(root string) string {
	return strings.TrimSuffix(root, "/") + "/fingerprint.json"
}

// fingerprintStateObject is the root's state object the fingerprint names the
// generation of: terraform's own `default.tfstate` under the root's prefix.
func fingerprintStateObject(root string) string {
	return strings.TrimSuffix(root, "/") + "/default.tfstate"
}

// fingerprintDocument is what the store actually writes: the Fingerprint plus
// the generation of the root's state object it was written against. The
// generation is the store's tie and not part of the Fingerprint a caller
// compares or hands back, so no caller can carry a stale one into a write.
type fingerprintDocument struct {
	Fingerprint
	StateGeneration int64 `json:"state_generation"`
}
