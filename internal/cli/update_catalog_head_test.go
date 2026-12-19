package cli

//fugaro:labels update

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/imagebake"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/spf13/cobra"
)

const headRecorded = "1111111111111111111111111111111111111111"

var headBake = imagebake.Plan{Baked: []imagebake.Repo{{Repo: "acme/app", Slug: "app-1234abcd", URL: "https://example.invalid/acme/app.git", Branch: "main"}}}

// headBucket is the runs bucket of an entry recorded at headRecorded, holding
// oldCopy (none when ""), and the guard's reads pointed at it.
func headBucket(t *testing.T, entry, oldCopy string) string {
	t.Helper()
	dir := t.TempDir()
	put := func(key string, data []byte) {
		p := filepath.Join(dir, key)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rec, _ := json.Marshal(imagecheck.CatalogRecordState{Version: imagecheck.CatalogRecordVersion, Entry: entry, SourceCommit: headRecorded})
	rkey, err := gcp.CatalogRecordKey(entry)
	if err != nil {
		t.Fatal(err)
	}
	put(rkey, rec)
	if oldCopy != "" {
		ckey, _ := config.CatalogDockerfileKey(entry)
		put(ckey, []byte(oldCopy))
	}
	was := openRecordBucket
	openRecordBucket = func(ctx context.Context, _ string) (*blobx.Bucket, error) { return blobx.Open(ctx, "file://"+dir) }
	t.Cleanup(func() { openRecordBucket = was })
	return dir
}

func headCopy(t *testing.T, dir, entry string) string {
	t.Helper()
	key, _ := config.CatalogDockerfileKey(entry)
	data, err := os.ReadFile(filepath.Join(dir, key))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// headEntry is the one catalog entry of the guard fixtures, as the stage reads it.
func headEntry(t *testing.T, h *migrationRig) config.Entry {
	t.Helper()
	return h.s.e.lc.ImageCatalog.Entries[0]
}

// guarded runs the guard, which only reads, and answers what the images stage
// stages from it.
func guarded(t *testing.T, h *migrationRig) config.Entry {
	t.Helper()
	h.s.e.guardCatalogEntries(context.Background())
	if _, ok := h.s.e.catalogBehind["plain"]; !ok {
		t.Fatalf("the guard did not read the entry as behind:\n%s", h.out.String())
	}
	return headEntry(t, h)
}

func TestUpdateCatalogGuardWritesNothing(t *testing.T) {
	const oldDef = "FROM example.invalid/base\nRUN old\n"
	h, _ := newGuardRig(t, guardCleanYAML, guardState())
	dir := headBucket(t, "plain", oldDef)
	guarded(t, h)
	if got := headCopy(t, dir, "plain"); got != oldDef {
		t.Fatalf("the guard wrote the copy: %q", got)
	}
	if b := h.s.e.catalogBehind["plain"]; b.Built != headRecorded || b.Head != guardSHA {
		t.Fatalf("behind = %+v", b)
	}
}

func TestUpdateCatalogStagesTheHeadDefinition(t *testing.T) {
	h, _ := newGuardRig(t, guardCleanYAML, guardState())
	dir := headBucket(t, "plain", "FROM example.invalid/base\nRUN old\n")
	ent := guarded(t, h)
	head, info := h.s.e.stageCatalogHead(context.Background(), ent)
	if head.Commit != guardSHA || info != "" {
		t.Fatalf("head, info = %+v, %q", head, info)
	}
	if got := headCopy(t, dir, "plain"); got != guardDef {
		t.Fatalf("copy = %q, want the head definition", got)
	}
	if strings.Contains(h.out.String(), "image build") {
		t.Fatalf("a command is advised:\n%s", h.out.String())
	}
}

func TestUpdateCatalogKeepsTheBake(t *testing.T) {
	h, _ := newGuardRig(t, guardCleanYAML, guardState())
	old, err := imagebake.Append([]byte("FROM example.invalid/base\nRUN old\n"), headBake)
	if err != nil {
		t.Fatal(err)
	}
	dir := headBucket(t, "plain", string(old))
	ent := guarded(t, h)
	if head, info := h.s.e.stageCatalogHead(context.Background(), ent); head.Commit != guardSHA {
		t.Fatalf("head, info = %+v, %q", head, info)
	}
	want, _ := imagebake.Append([]byte(guardDef), headBake)
	if got := headCopy(t, dir, "plain"); got != string(want) {
		t.Fatalf("copy = %q, want the head definition with its checkout stage %q", got, want)
	}
}

func TestUpdateCatalogBehindNamesNoCommand(t *testing.T) {
	const want = "plain: built at 1111111, its branch is at 3f2b1c0"
	h, _ := newGuardRig(t, guardCleanYAML, guardState())
	headBucket(t, "plain", "") // no copy to compose from: kept at its commit
	ent := guarded(t, h)
	head, info := h.s.e.stageCatalogHead(context.Background(), ent)
	if head.Commit != "" || info != want {
		t.Fatalf("head, info = %+v, %q", head, info)
	}
	// An entry the stage does not rebuild is named in the step's result.
	st := &imagesStage{e: h.s.e}
	out, err := st.catalogOutcome(context.Background(), catalogStaleSet{}, initflow.Outcome{})
	if err != nil || !strings.Contains(out.Detail, want) || strings.Contains(out.Detail, "fugaro image build") {
		t.Fatalf("detail = %q, %v", out.Detail, err)
	}
}

func TestUpdateCatalogCopyRefusedKeepsItsCommit(t *testing.T) {
	const oldDef = "FROM example.invalid/base\nRUN old\n"
	h, _ := newGuardRig(t, guardCleanYAML, guardState())
	dir := headBucket(t, "plain", oldDef)
	key, _ := config.CatalogDockerfileKey("plain")
	d := filepath.Dir(filepath.Join(dir, key))
	ent := guarded(t, h)
	if err := os.Chmod(d, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(d, 0o755) })
	head, info := h.s.e.stageCatalogHead(context.Background(), ent)
	if head.Commit != "" || info != "plain: built at 1111111, its branch is at 3f2b1c0" {
		t.Fatalf("head, info = %+v, %q", head, info)
	}
	if got := headCopy(t, dir, "plain"); got != oldDef {
		t.Fatalf("copy changed to %q", got)
	}
}

func TestUpdateCatalogPlanOnlyWritesNoCopy(t *testing.T) {
	const oldDef = "FROM example.invalid/base\nRUN old\n"
	h, _ := newGuardRig(t, guardCleanYAML, guardState())
	dir := headBucket(t, "plain", oldDef)
	ent := guarded(t, h)
	h.s.e.r.o.planOnly = true
	head, info := h.s.e.stageCatalogHead(context.Background(), ent)
	if head.Commit != "" || info == "" {
		t.Fatalf("head, info = %+v, %q", head, info)
	}
	if got := headCopy(t, dir, "plain"); got != oldDef {
		t.Fatalf("--plan-only wrote the copy: %q", got)
	}
}

func headContext(t *testing.T) (*migrationRig, string) {
	t.Helper()
	state := guardState()
	files := map[string]string{"docker/plain.Dockerfile": guardDef, "docker/a.txt": "a"}
	state.Branches["main"] = files
	state.Trees[guardSHA] = files
	h, _ := newGuardRig(t, headContextYAML, state)
	return h, headBucket(t, "plain", "FROM example.invalid/base\nRUN old\n")
}

const headContextYAML = `image_catalog:
  entries:
    - name: plain
      source: { kind: dockerfile, repo: acme/app, path: docker/plain.Dockerfile, context: docker }
`

func TestUpdateCatalogContextEntryAtHead(t *testing.T) {
	h, dir := headContext(t)
	ent := guarded(t, h)
	head, info := h.s.e.stageCatalogHead(context.Background(), ent)
	if head.Commit != guardSHA || info != "" {
		t.Fatalf("head, info = %+v, %q", head, info)
	}
	ckey, _ := config.CatalogContextCommitKey("plain")
	hkey, _ := config.CatalogContextHashKey("plain")
	commit, err := os.ReadFile(filepath.Join(dir, ckey))
	if err != nil || string(commit) != guardSHA {
		t.Fatalf("staged commit = %q, %v", commit, err)
	}
	if hash, err := os.ReadFile(filepath.Join(dir, hkey)); err != nil || len(hash) != 64 {
		t.Fatalf("staged digest = %q, %v", hash, err)
	}
}

// Another publisher's copy landing between this one's write and its read-back
// is refused, never built.
func TestUpdateCatalogRefusesAMixedCopy(t *testing.T) {
	h, _ := headContext(t)
	ent := guarded(t, h)
	was := catalogCopyRace
	catalogCopyRace = func(ctx context.Context, b *blobx.Bucket, e config.Entry) {
		key, _ := config.CatalogContextCommitKey(e.Name)
		if err := b.Put(ctx, key, []byte("other"), catalogIdentityType); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { catalogCopyRace = was })
	if head, info := h.s.e.stageCatalogHead(context.Background(), ent); head.Commit != "" || info == "" {
		t.Fatalf("head, info = %+v, %q", head, info)
	}
}

// A copy whose checkout stage another writer changed is not built from.
func TestUpdateCatalogRefusesABakeChangedUnderIt(t *testing.T) {
	h, _ := newGuardRig(t, guardCleanYAML, guardState())
	old, _ := imagebake.Append([]byte("FROM example.invalid/base\nRUN old\n"), headBake)
	headBucket(t, "plain", string(old))
	ent := guarded(t, h)
	other := imagebake.Plan{Baked: []imagebake.Repo{{Repo: "acme/other", Slug: "other-1234abcd", URL: "https://example.invalid/acme/other.git", Branch: "main"}}}
	was := catalogCopyRace
	catalogCopyRace = func(ctx context.Context, b *blobx.Bucket, e config.Entry) {
		key, _ := config.CatalogDockerfileKey(e.Name)
		data, _ := imagebake.Append([]byte(guardDef), other)
		if err := b.Put(ctx, key, data, catalogDockerfileType); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { catalogCopyRace = was })
	if head, info := h.s.e.stageCatalogHead(context.Background(), ent); head.Commit != "" || info == "" {
		t.Fatalf("head, info = %+v, %q", head, info)
	}
}

// The rebuild runs the head hook once per entry it takes, and its line names
// the head it built.
func TestUpdateCatalogRebuildNamesTheHead(t *testing.T) {
	h, _ := newGuardRig(t, guardCleanYAML, guardState())
	dir := headBucket(t, "plain", "FROM example.invalid/base\nRUN old\n")
	ent := guarded(t, h)
	prev := catalogRebuild
	var got string
	catalogRebuild = func(_ *cobra.Command, _ string, o imageBuildOptions) error {
		got = o.head(context.Background(), ent).Commit
		return nil
	}
	t.Cleanup(func() { catalogRebuild = prev })
	st := &imagesStage{e: h.s.e}
	out, err := st.catalogOutcome(context.Background(), catalogStaleSet{entries: []catalogStaleEntry{{entry: ent, repo: infra.CatalogCheckRepoSpec{Repo: "acme/app", Slug: "acme-app"}}}}, initflow.Outcome{})
	if err != nil {
		t.Fatal(err)
	}
	if got != guardSHA || headCopy(t, dir, "plain") != guardDef {
		t.Fatalf("head = %q, copy = %q", got, headCopy(t, dir, "plain"))
	}
	if !strings.Contains(out.Detail, "plain@3f2b1c0") || strings.Contains(out.Detail, "built at") {
		t.Fatalf("detail = %q", out.Detail)
	}
}
