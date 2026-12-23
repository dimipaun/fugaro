package cli

//fugaro:labels update

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/repofiles"
)

// update_catalog_guard_test.go is the config guard of `fugaro update`
// (update_catalog_guard.go): the read-only stage that judges the local config's
// image catalog before the first cloud step, fixes the one entry whose fix is
// unambiguous, and names every other one.
//
// The fixture is the update door's own project fixture (newProjectFixture, the
// local config the door reads) with a catalog appended to it, and the catalog
// build's provider seam pointed at a fake repository (stubGuardRepository: the
// build's own seam, with the repository's ref read answering as the host does
// for a branch the repository no longer has — guardRepository). The read the
// guard makes is the build's own, so the test drives it through the same seam.
// The credential is in the environment (EnvGitHubAppID and EnvGitHubAppKey), so
// no secret is read and no policy node is consulted — the two reads
// catalogProviderEnv would otherwise make, and neither of them is what these
// tests are about.

// The definition the fake repository holds, and the commit the default branch
// resolves to: a full SHA, because a resolved ref is held to one
// (catalog.resolveRef).
const (
	guardDef = "FROM example.invalid/base\nRUN true\n"
	guardSHA = "3f2b1c0d9e8a7b6c5d4e3f2a1b0c9d8e7f6a5b4c"
)

// guardPinnedYAML is the catalog the guard's own edit is about: one entry
// pinned to a branch, with comments around it — the bytes a splice has to leave
// where they are.
const guardPinnedYAML = `# The images this project's jobs run.
image_catalog:
  entries:
    - name: agent
      # The Dockerfile a job clones from.
      source:
        kind: dockerfile
        repo: acme/app
        path: docker/agent.Dockerfile
        branch: fugaro/2026-11-01-abc
`

// guardCleanYAML is the same entry with no pin, written in flow style: the
// catalog an update has nothing to say about.
const guardCleanYAML = `# The images this project's jobs run.
image_catalog:
  entries:
    - name: plain
      source: { kind: dockerfile, repo: acme/app, path: docker/plain.Dockerfile }
`

// guardSecretYAML is the definition a catalog entry may not carry (D2311): the
// entry's own bytes, so no repository is read for it at all.
const guardSecretYAML = `image_catalog:
  entries:
    - name: secretive
      source:
        kind: inline
        inline: |
          FROM example.invalid/base
          RUN --mount=type=secret,id=npm true
`

// guardState is a repository whose default branch holds guardDef at both paths
// and whose only branch is main: a ref it does not name is a branch the
// repository no longer has (guardRepository.Commit).
func guardState() fake.State {
	files := map[string]string{"docker/agent.Dockerfile": guardDef, "docker/plain.Dockerfile": guardDef}
	return fake.State{
		Branches: map[string]map[string]string{"main": files},
		Commits:  map[string]string{"": guardSHA},
		Trees:    map[string]map[string]string{guardSHA: files},
	}
}

// guardRepository is the repository the guard's reads happen on: a fake.Provider
// whose ref read refuses a ref the state models no branch and no commit for —
// the host's 404 for a branch the repository no longer has. The fake's own
// Commit answers a commit derived from any ref, so a test that does not care
// which commit a branch is at writes no entry; the guard's unpin condition is
// exactly that read, so the repository has to say it here.
type guardRepository struct{ *fake.Provider }

func (p guardRepository) Commit(ctx context.Context, ref string) (string, error) {
	if _, ok := p.State.Branches[ref]; ok {
		return p.Provider.Commit(ctx, ref)
	}
	if _, ok := p.State.Commits[ref]; ok {
		return p.Provider.Commit(ctx, ref)
	}
	return "", fmt.Errorf("%w: fake repository %s has no branch %q", github.ErrRefNotFound, p.Repo, ref)
}

// stubGuardRepository is stubCatalogProviderState with the repository above: a
// catalog entry whose branch is gone is what the guard's one edit is about, and
// the fixture is what says the branch is gone.
func stubGuardRepository(t *testing.T, state fake.State) {
	t.Helper()
	p := guardRepository{Provider: &fake.Provider{Repo: "acme/app", State: state}}
	was := openCatalogProvider
	openCatalogProvider = func([]string, func(string)) (string, gitprov.Opener, error) {
		return "", func(context.Context, string, string) (gitprov.Provider, []string, error) { return p, nil, nil }, nil
	}
	bitbucketReadsThrough(t, openCatalogProvider)
	t.Cleanup(func() { openCatalogProvider = was })
}

// stubCatalogCredential gives a door that reads a catalog entry's repository
// what it reads through: the App's ID and a service address.
// No secret value is read (gcpfake's Secrets refuses an access call unless a
// test allowed it).
func stubCatalogCredential(t *testing.T) {
	t.Helper()
	t.Setenv(providers.EnvGitHubAppID, "12345")
	was := repoServiceURL
	repoServiceURL = func(*localcfg.Config, string) string { return catalogServiceURLPlaceholder }
	t.Cleanup(func() { repoServiceURL = was })
}

// newGuardRig is the fixture the guard is called on, and the bytes of the file
// as the run found them.
func newGuardRig(t *testing.T, catalog string, state fake.State) (*migrationRig, string) {
	t.Helper()
	f := newProjectFixture(t, "")
	appendConfig(t, catalog)
	stubCatalogCredential(t)
	stubGuardRepository(t, state)
	h := newMigrationRig(t, f, &initOptions{})
	before, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	return h, string(before)
}

// guardLines is what the guard printed, one line each, so a test can hold the
// whole of its output to one line per finding.
func guardLines(out string) []string {
	trimmed := strings.TrimSuffix(out, "\n")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}

// guardRead is the file the run holds, after the guard ran.
func guardRead(t *testing.T, h *migrationRig) string {
	t.Helper()
	data, err := localcfg.ReadConfigFile(h.s.e.path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestUpdateCatalogGuardRemovesAStalePin is the edit the stage makes itself: an
// entry pinned to a branch its repository no longer has, whose file the default
// branch also has, loses the pin — in the file, in one splice, with every other
// byte of it (the comment above the source among them) where it was written, and
// with the file the run replaced kept beside it. The line says which value went
// and where that copy is, so nothing the pin held is lost.
func TestUpdateCatalogGuardRemovesAStalePin(t *testing.T) {
	h, before := newGuardRig(t, guardPinnedYAML, guardState())

	h.s.e.guardCatalogEntries(context.Background())

	lines := guardLines(h.out.String())
	if len(lines) != 1 {
		t.Fatalf("the guard printed %d line(s), want one per finding:\n%s", len(lines), h.out.String())
	}
	line := lines[0]
	for _, want := range []string{"image catalog:", `entry "agent"`, "fugaro/2026-11-01-abc", "acme/app no longer has", "the pin was removed from"} {
		if !strings.Contains(line, want) {
			t.Errorf("the line does not say %q: %s", want, line)
		}
	}
	// The pin is out of the file, and nothing else about it moved: the comment
	// above the source and every other byte are the bytes they were.
	after := guardRead(t, h)
	canon, err := localcfg.CanonicalConfig(h.s.e.path, []byte(strings.Replace(before, "        branch: fugaro/2026-11-01-abc\n", "", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if want := string(canon); after != want {
		t.Errorf("the file after the guard:\n%s\nwant the pin's line gone and nothing else moved:\n%s", after, want)
	}
	// The value that went is not lost: the file the run replaced is beside it,
	// named by the line, and holds the pin.
	at := strings.LastIndex(line, " is at ")
	if at < 0 {
		t.Fatalf("the line names no backup file: %s", line)
	}
	backup := strings.TrimSuffix(line[at+len(" is at "):], ")")
	if !strings.Contains(filepath.Base(backup), ".bak-") {
		t.Fatalf("the line names no backup file: %s", line)
	}
	kept, err := os.ReadFile(backup)
	if err != nil {
		t.Fatalf("reading the file the line names: %v", err)
	}
	if string(kept) != before {
		t.Errorf("the backup is not the file the run replaced:\n%s", kept)
	}
	// And the config the run holds follows the file, so the run's own write of
	// it cannot put the pin back (unpinCatalogEntry).
	if got := h.s.e.lc.ImageCatalog.Entries[0].Source.Branch; got != "" {
		t.Errorf("the config the run holds still pins the entry to %q", got)
	}
}

// TestUpdateCatalogGuardNamesWhatItCannotFix is the other half: an entry this
// release will refuse whose fix is not the guard's to make — a branch the
// repository no longer has whose file the default branch does not have either,
// a branch that is there whose file is not (the file moved or was deleted on
// it), the issue's own entry, whose definition asks a build for a secret the
// pin is not the reason for, and the same definition written inline. Each is
// named in one line with the edit, and the file is left exactly as it was: a
// pin this run removed over one of these would move the entry onto the default
// branch's revision and report a branch the repository still has as one it
// does not.
func TestUpdateCatalogGuardNamesWhatItCannotFix(t *testing.T) {
	const asksForASecret = "FROM example.invalid/base\nRUN --mount=type=secret,id=npm true\n"
	// The branch is gone and the default branch does not have the file either:
	// only docker/other.Dockerfile is there.
	elsewhere := fake.State{
		Branches: map[string]map[string]string{"main": {"docker/other.Dockerfile": guardDef}},
		Commits:  map[string]string{"": guardSHA},
		Trees:    map[string]map[string]string{guardSHA: {"docker/other.Dockerfile": guardDef}},
	}
	// The branch is there and its file is not: the file was moved on it, which
	// is not a branch the repository no longer has, so the pin is not this run's
	// to remove — the entry would read the default branch's revision without a
	// word about what was wrong.
	movedFile := fake.State{
		Branches: map[string]map[string]string{
			"main":                  {"docker/agent.Dockerfile": guardDef},
			"fugaro/2026-11-01-abc": {"docker/other.Dockerfile": guardDef},
		},
		Commits: map[string]string{"": guardSHA},
		Trees:   map[string]map[string]string{guardSHA: {"docker/agent.Dockerfile": guardDef}},
	}
	// The pinned branch is there and its definition asks for a secret, while the
	// default branch's definition is one this release reads: the pin is not what
	// the entry is refused for, and the run that took it out would say the
	// repository no longer has the branch and never say the real finding.
	pinnedRefused := fake.State{
		Branches: map[string]map[string]string{
			"main":                  {"docker/agent.Dockerfile": guardDef},
			"fugaro/2026-11-01-abc": {"docker/agent.Dockerfile": asksForASecret},
		},
		Commits: map[string]string{"": guardSHA},
		Trees:   map[string]map[string]string{guardSHA: {"docker/agent.Dockerfile": guardDef}},
	}
	// The issue's shape: the pinned branch has the file, and the file asks for a
	// secret — so the pin is not what this release refuses, and taking it out
	// would lose the revision for nothing.
	bothBranches := fake.State{
		Branches: map[string]map[string]string{"main": {"docker/agent.Dockerfile": asksForASecret}},
		Commits:  map[string]string{"": guardSHA, "fugaro/2026-11-01-abc": guardSHA},
		Trees:    map[string]map[string]string{guardSHA: {"docker/agent.Dockerfile": asksForASecret}},
	}
	for _, tc := range []struct {
		name, catalog string
		state         fake.State
		want          []string
	}{
		{
			name: "a pin whose branch is gone and whose file the default branch has not either", catalog: guardPinnedYAML, state: elsewhere,
			want: []string{"image catalog:", "catalog entry agent", "fugaro/2026-11-01-abc"},
		},
		{
			name: "a pin whose branch is there and has no such file", catalog: guardPinnedYAML, state: movedFile,
			want: []string{"image catalog:", "catalog entry agent", "docker/agent.Dockerfile"},
		},
		{
			name: "a definition that asks for a secret", catalog: guardPinnedYAML, state: pinnedRefused,
			want: []string{"image catalog:", "catalog entry agent", "asks for a secret"},
		},
		{
			name: "a definition that asks for a secret on both branches", catalog: guardPinnedYAML, state: bothBranches,
			want: []string{"image catalog:", "catalog entry agent", "asks for a secret"},
		},
		{
			name: "an inline definition that asks for a secret", catalog: guardSecretYAML, state: guardState(),
			want: []string{"image catalog:", "catalog entry secretive", "line 2 of its Dockerfile asks for a secret"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, before := newGuardRig(t, tc.catalog, tc.state)
			h.s.e.guardCatalogEntries(context.Background())

			lines := guardLines(h.out.String())
			if len(lines) != 1 {
				t.Fatalf("the guard printed %d line(s), want one per finding:\n%s", len(lines), h.out.String())
			}
			for _, want := range append(tc.want, "image_catalog.entries[name:", h.s.e.path) {
				if !strings.Contains(lines[0], want) {
					t.Errorf("the line does not say %q: %s", want, lines[0])
				}
			}
			if after := guardRead(t, h); after != before {
				t.Errorf("the guard changed a file it only had to name:\n%s", after)
			}
		})
	}
}

// TestUpdateCatalogGuardIsSilentOnACleanCatalog: an entry this release reads
// prints nothing at all. The stage is measured by that as much as by the lines
// it does print — it runs before every update, and an update with nothing wrong
// with it is the ordinary one.
func TestUpdateCatalogGuardIsSilentOnACleanCatalog(t *testing.T) {
	// An inline entry alone: the entry's own bytes, no repository read at all.
	const clean = "image_catalog:\n  entries:\n    - name: plain\n      source:\n        kind: inline\n        inline: FROM example.invalid/base\n"
	for _, tc := range []struct {
		name, catalog string
		state         fake.State
	}{
		{"an inline entry", clean, guardState()},
		{"an entry with no pin", guardCleanYAML, guardState()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, before := newGuardRig(t, tc.catalog, tc.state)
			h.s.e.guardCatalogEntries(context.Background())
			if got := h.out.String(); got != "" {
				t.Errorf("the guard printed over a catalog it reads:\n%s", got)
			}
			if after := guardRead(t, h); after != before {
				t.Errorf("the guard changed a clean config:\n%s", after)
			}
		})
	}
}

// TestUpdateCatalogGuardIsSilentOnAnotherDoor: the stage is the update door's.
// `fugaro setup` reads the same file and has its own wizard, and a guard that
// ran there would report a catalog the person is in the middle of writing.
func TestUpdateCatalogGuardIsSilentOnAnotherDoor(t *testing.T) {
	h, before := newGuardRig(t, guardPinnedYAML, guardState())
	h.s.e.r.o.door = setupDoor.name
	h.s.e.guardCatalogEntries(context.Background())
	if got := h.out.String(); got != "" {
		t.Errorf("the guard ran on the setup door:\n%s", got)
	}
	if after := guardRead(t, h); after != before {
		t.Errorf("the guard changed the config on the setup door:\n%s", after)
	}
}

// TestUpdateConvergesWithACatalog is the door's own claim about the stage, and
// the wiring: the run is the converge fixture's (an installation one release
// behind, doctor clean afterwards — convergeOn asserts both), with a catalog in
// its local config, and the guard's line is part of that run's transcript. The
// pin is gone from the file the run left, which is the other half: the run's own
// write of the local config is made from the fixed copy, so a pin the guard took
// out does not come back with it.
func TestUpdateConvergesWithACatalog(t *testing.T) {
	screenOnly(t)
	r := newConvergeRig(t, currentNode())
	// The catalog goes into the file the door reads — the installation's own,
	// which this rig clears FUGARO_CONFIG for — and the installation is
	// re-registered over it, as the rig's other config writes do.
	r.appendConfig(t, guardPinnedYAML)
	registerInstallation(t, r.initRig)
	stubCatalogCredential(t)
	stubGuardRepository(t, guardState())

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if n := strings.Count(out, "image catalog:"); n != 1 {
		t.Errorf("the run printed %d guard line(s), want the one the stale pin gets:\n%s", n, out)
	}
	lc := updatedConfig(t)
	if lc.ImageCatalog == nil || len(lc.ImageCatalog.Entries) != 1 {
		t.Fatalf("after one fugaro update the local config's catalog is %+v, want the entry it had", lc.ImageCatalog)
	}
	if got := lc.ImageCatalog.Entries[0].Source.Branch; got != "" {
		t.Errorf("the entry is still pinned to %q after the run, want the pin gone", got)
	}
}

// guardRefusing is a repository whose ref read is refused by the credentials
// service the way a 0.38 service refuses a person's read.
type guardRefusing struct{ guardRepository }

func (guardRefusing) Commit(context.Context, string) (string, error) {
	return "", fmt.Errorf("%w: the service answered 403, refused: unverified_run_identity", bitbucket.ErrServiceRead)
}

type guardTimeout struct{ guardRepository }

func (guardTimeout) Commit(context.Context, string) (string, error) {
	return "", fmt.Errorf("reading the ref: %w", &net.DNSError{Err: "i/o timeout", IsTimeout: true})
}

func TestCatalogGuardTransportWording(t *testing.T) {
	h, _ := newGuardRig(t, guardCleanYAML, guardState())
	stubGuardProvider(t, guardTimeout{guardRepository{Provider: &fake.Provider{Repo: "acme/app", State: guardState()}}})
	h.s.e.guardCatalogEntries(context.Background())

	lines := guardLines(h.out.String())
	if len(lines) != 1 || !strings.Contains(lines[0], "plain not checked: ") || strings.Contains(lines[0], "edit ") {
		t.Fatalf("a network failure is not an edit to the entry:\n%s", h.out.String())
	}
}

// guardUnreadable fails every read of a named branch with err, and reads the
// default branch.
type guardUnreadable struct {
	guardRepository
	err error
}

func (g guardUnreadable) Commit(ctx context.Context, ref string) (string, error) {
	if ref != "" {
		return "", g.err
	}
	return guardSHA, nil
}

// A failed read is not a branch that is gone: the pin stays.
func TestCatalogGuardKeepsThePinOnAFailedRead(t *testing.T) {
	until := time.Date(2026, 12, 22, 14, 5, 0, 0, time.Local)
	for _, tc := range []struct {
		name, want string
		err        error
	}{
		{"server error", "", &httpjson.StatusError{Method: "GET", URL: "/x", Status: 503}},
		{"a hidden repository", "", &httpjson.StatusError{Method: "GET", URL: "/x", Status: 404}},
		{"throttle", "image catalog: agent not checked: Bitbucket rate limit reached; retry after 14:05", repofiles.Throttled{Until: until}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, before := newGuardRig(t, guardPinnedYAML, guardState())
			stubGuardProvider(t, guardUnreadable{guardRepository{Provider: &fake.Provider{Repo: "acme/app", State: guardState()}}, tc.err})
			h.s.e.guardCatalogEntries(context.Background())

			after, err := os.ReadFile(h.s.e.path)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) {
				t.Errorf("the config was rewritten:\n%s", after)
			}
			lines := guardLines(h.out.String())
			if len(lines) != 1 || !strings.HasSuffix(lines[0], tc.want) {
				t.Errorf("want one line ending %q, got:\n%s", tc.want, h.out.String())
			}
		})
	}
}

func stubGuardProvider(t *testing.T, p gitprov.Provider) {
	t.Helper()
	was := openCatalogProvider
	openCatalogProvider = func([]string, func(string)) (string, gitprov.Opener, error) {
		return "", func(context.Context, string, string) (gitprov.Provider, []string, error) { return p, nil, nil }, nil
	}
	bitbucketReadsThrough(t, openCatalogProvider)
	t.Cleanup(func() { openCatalogProvider = was })
}

func TestCatalogGuardRefusalWording(t *testing.T) {
	h, _ := newGuardRig(t, guardCleanYAML, guardState())
	stubGuardProvider(t, guardRefusing{guardRepository{Provider: &fake.Provider{Repo: "acme/app", State: guardState()}}})
	h.s.e.guardCatalogEntries(context.Background())

	lines := guardLines(h.out.String())
	if len(lines) != 1 || !strings.Contains(lines[0], "image catalog: plain not checked: ") {
		t.Fatalf("want one 'not checked' line, got:\n%s", h.out.String())
	}
	if strings.Contains(lines[0], "remove the entry") || len(lines[0]) > 160 {
		t.Errorf("a refusal is not an edit to the entry, and the line is short: %s", lines[0])
	}
}

func TestCatalogGuardDefinitionWording(t *testing.T) {
	h, _ := newGuardRig(t, guardSecretYAML, guardState())
	h.s.e.guardCatalogEntries(context.Background())

	lines := guardLines(h.out.String())
	if len(lines) != 1 || !strings.Contains(lines[0], "or remove the entry") || strings.Contains(lines[0], "not checked") {
		t.Fatalf("a definition error keeps the edit wording:\n%s", h.out.String())
	}
}

func TestCatalogGuardCopyBehind(t *testing.T) {
	const recorded = "1111111111111111111111111111111111111111"
	for _, tc := range []struct {
		name, commit string
		want         bool
	}{
		{"the head is past the record", recorded, true},
		{"the head is the record", guardSHA, false},
		{"no commit recorded", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newGuardRig(t, guardCleanYAML, guardState())
			dir := t.TempDir()
			data, err := json.Marshal(imagecheck.CatalogRecordState{Version: imagecheck.CatalogRecordVersion, Entry: "plain", SourceCommit: tc.commit})
			if err != nil {
				t.Fatal(err)
			}
			key, err := gcp.CatalogRecordKey("plain")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, key)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, key), data, 0o600); err != nil {
				t.Fatal(err)
			}
			was := openRecordBucket
			openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return blobx.Open(ctx, "file://"+dir) }
			t.Cleanup(func() { openRecordBucket = was })

			h.s.e.guardCatalogEntries(context.Background())

			_, behind := h.s.e.catalogBehind["plain"]
			if behind != tc.want {
				t.Fatalf("behind = %v, want %v", behind, tc.want)
			}
			if out := h.out.String(); strings.Contains(out, "built at") || strings.Contains(out, "image build") {
				t.Fatalf("the guard says it:\n%s", out)
			}
			if got := h.s.e.catalogBuiltAt["plain"]; got != tc.commit {
				t.Fatalf("recorded %q, want %q", got, tc.commit)
			}
		})
	}
}

// putGuardRecord stores an entry's build record, stating commit, in a file
// bucket the guard's record read is pointed at.
func putGuardRecord(t *testing.T, entry, commit string) {
	t.Helper()
	dir := t.TempDir()
	data, err := json.Marshal(imagecheck.CatalogRecordState{Version: imagecheck.CatalogRecordVersion, Entry: entry, SourceCommit: commit})
	if err != nil {
		t.Fatal(err)
	}
	key, err := gcp.CatalogRecordKey(entry)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, key)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, key), data, 0o600); err != nil {
		t.Fatal(err)
	}
	was := openRecordBucket
	openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return blobx.Open(ctx, "file://"+dir) }
	t.Cleanup(func() { openRecordBucket = was })
}

// TestUpdateCatalogNoRecordHasNoSha: a record the guard cannot read, or one
// that states no commit, leaves the entry unrecorded rather than guessed.
func TestUpdateCatalogNoRecordHasNoSha(t *testing.T) {
	for _, commit := range []string{"", "not-a-commit"} {
		h, _ := newGuardRig(t, guardCleanYAML, guardState())
		putGuardRecord(t, "plain", commit)
		h.s.e.guardCatalogEntries(context.Background())
		if got := h.s.e.catalogBuiltAt["plain"]; got != "" {
			t.Errorf("commit %q: the guard recorded %q", commit, got)
		}
	}
	h, _ := newGuardRig(t, guardCleanYAML, guardState())
	was := openRecordBucket
	openRecordBucket = func(context.Context, string) (*blobx.Bucket, error) { return nil, fmt.Errorf("no bucket") }
	t.Cleanup(func() { openRecordBucket = was })
	h.s.e.guardCatalogEntries(context.Background())
	if len(h.s.e.catalogBuiltAt) != 0 {
		t.Errorf("an unreadable bucket recorded %v", h.s.e.catalogBuiltAt)
	}
}
