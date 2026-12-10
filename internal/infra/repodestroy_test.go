package infra

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	terraform "github.com/dimipaun/fugaro/deploy/terraform"
)

// TestPrepareRepoDestroyWorkdir: the root a retirement plans from when this
// machine holds no copy of the tree the state was applied with (#5124). It has
// to be a root terraform can init and plan in -- the provider block, the two
// provider inputs and the dependency lock -- and it has to declare no resource,
// because the whole of what the plan destroys is the state.
func TestPrepareRepoDestroyWorkdir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "repos", "sandbox-0123456789abcdef")
	wd, err := PrepareRepoDestroyWorkdir(dir, "proj-1234", "us-east5")
	if err != nil {
		t.Fatal(err)
	}
	if wd.Root != filepath.Join(dir, RepoDestroyDir, "roots", "repo") {
		t.Errorf("the workdir runs in %s, want the destroy-only root below %s", wd.Root, dir)
	}
	// ReuseWorkdir's own root is never this one: that seam is the copy the
	// release behind left, and a --forget reads it too.
	if _, err := os.Stat(filepath.Join(dir, "gcp", "roots", "repo")); !os.IsNotExist(err) {
		t.Errorf("the destroy-only root landed in ReuseWorkdir's own path: %v", err)
	}
	main, err := os.ReadFile(filepath.Join(wd.Root, "main.tf"))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"resource ", "module ", "data "} {
		if strings.Contains(string(main), forbidden) {
			t.Errorf("the destroy-only root declares %q, so the plan is not the state's alone:\n%s", forbidden, main)
		}
	}
	for _, want := range []string{`source  = "hashicorp/google"`, `backend "gcs" {}`} {
		if !strings.Contains(string(main), want) {
			t.Errorf("the destroy-only root does not carry %q:\n%s", want, main)
		}
	}
	// The lock is the installation root's, byte for byte: it is what settles the
	// provider version, and a copy of it here would be a second thing to keep in
	// step.
	lock, err := os.ReadFile(filepath.Join(wd.Root, ".terraform.lock.hcl"))
	if err != nil {
		t.Fatal(err)
	}
	want, err := fs.ReadFile(terraform.FS, "gcp/roots/installation/.terraform.lock.hcl")
	if err != nil {
		t.Fatal(err)
	}
	if string(lock) != string(want) {
		t.Error("the destroy-only root is not written with the installation root's dependency lock")
	}
	// The tfvars hold the two provider inputs and nothing else: a key of no
	// variable is one terraform refuses.
	vars, err := os.ReadFile(filepath.Join(wd.Root, VarsFile))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(vars, &doc); err != nil {
		t.Fatal(err)
	}
	if keys := slices.Sorted(maps.Keys(doc)); !slices.Equal(keys, []string{"project", "region"}) {
		t.Errorf("the tfvars carry %v, want the provider's two inputs", keys)
	}
	if doc["project"] != "proj-1234" || doc["region"] != "us-east5" {
		t.Errorf("the tfvars carry %v, want the project and region they were prepared with", doc)
	}
	// A second call writes the same root: the retirement is idempotent, and a
	// later update that reaches it again is not a change.
	again, err := PrepareRepoDestroyWorkdir(dir, "proj-1234", "us-east5")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"main.tf", "variables.tf", VarsFile, ".terraform.lock.hcl"} {
		a, err := os.ReadFile(filepath.Join(wd.Root, name))
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(again.Root, name))
		if err != nil {
			t.Fatal(err)
		}
		if string(a) != string(b) {
			t.Errorf("a second PrepareRepoDestroyWorkdir wrote a different %s", name)
		}
	}
}

// TestPrepareRepoDestroyWorkdirRefusesARelativePath: the workdir is a
// filesystem root this package refuses to guess, the way PrepareWorkdir does.
func TestPrepareRepoDestroyWorkdirRefusesARelativePath(t *testing.T) {
	if _, err := PrepareRepoDestroyWorkdir("repos/sandbox-0123456789abcdef", "proj-1234", "us-east5"); err == nil {
		t.Error("a relative workdir was accepted")
	}
}
