package cli

//fugaro:labels image

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/imagebake"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// catalogYAML is the image catalog a catalog fixture's project names: two
// entries, one of them the default and one carrying a description, and the
// two source kinds a person writes by hand (D1145).
const catalogYAML = `image_catalog:
  entries:
    - name: base
      tags: [node, postgres]
      default: true
      description: the everyday image
      source: { kind: dockerfile, repo: acme/app, path: .fugaro/base.Dockerfile }
    - name: tools
      tags: [node]
      source: { kind: inline, inline: "FROM scratch\n" }
`

// catalogFixture is newCloudFixture with the catalog above appended to the
// project config, which is where a person writes it (the published node is
// fugaro update's copy of this file, D1140).
func catalogFixture(t *testing.T) *cloudFixture {
	t.Helper()
	f := newCloudFixture(t)
	f.appendConfig(t, catalogYAML)
	return f
}

// catalogCheckout makes the working directory a checkout of acme/app whose
// fugaro.yaml is yaml, with an origin the project's config knows, so
// checkoutConfig resolves it (the way `fugaro image rm` asks which
// repositories still point at an entry).
func catalogCheckout(t *testing.T, yaml string) string {
	t.Helper()
	return catalogCheckoutFiles(t, yaml, nil)
}

// catalogCheckoutFiles is catalogCheckout with the other files a fixture's
// definition needs: a workflow's dockerfile: has to be a file that is there,
// or config.Parse refuses the checkout before the command under test reads it.
func catalogCheckoutFiles(t *testing.T, yaml string, extra map[string]string) string {
	t.Helper()
	files := npmFiles()
	files["fugaro.yaml"] = yaml
	for name, body := range extra {
		files[name] = body
	}
	dir := checkoutWith(t, files)
	testutil.Git(t, dir, "remote", "set-url", "origin", "https://github.com/acme/app.git")
	return dir
}

// writeCatalogRecord stores the build record a catalog build writes for
// entry, as internal/backend/gcp's record step writes it.
func writeCatalogRecord(t *testing.T, f *cloudFixture, slug, entry, digest string) {
	t.Helper()
	writeCatalogRecordContext(t, f, slug, entry, digest, "")
}

func writeCatalogRecordContext(t *testing.T, f *cloudFixture, slug, entry, digest, contextCommit string) {
	t.Helper()
	key, err := gcp.CatalogLegacyRecordKey(slug, entry)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := json.Marshal(imagecheck.CatalogRecordState{
		Version: 1, Entry: entry, SourceCommit: strings.Repeat("a", 40),
		ContextCommit: contextCommit, DefinitionGeneration: 1, DefinitionSHA256: strings.Repeat("b", 64),
		BaseRef: "ghcr.io/dimipaun/fugaro-base:0.16.0", BaseDigest: "sha256:" + strings.Repeat("c", 64),
		Image:      "us-east5-docker.pkg.dev/proj-1234/fugaro-shared/catalog-" + entry,
		ContentTag: strings.Repeat("b", 64), ImageDigest: digest, BuildID: "build-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	writeBucketFile(t, f, key, string(rec))
}

// TestImageLsListsCatalogEntriesAndTheDefault: `fugaro image ls` lists the
// catalog's entries by default — name, tags, which one is the default and
// the digest of the image the last build recorded — and `--shared` is the
// other source of the same command (D1143).
func TestImageLsListsCatalogEntriesAndTheDefault(t *testing.T) {
	f := catalogFixture(t)
	writeCatalogRecord(t, f, appSlug, "base", "sha256:"+strings.Repeat("d", 64))

	out, _, err := execute(t, "image", "ls")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"base", "node", "postgres", "default", "the everyday image", "tools"} {
		if !strings.Contains(out, want) {
			t.Errorf("image ls lacks %q:\n%s", want, out)
		}
	}
	// The default marker is on one entry and not the other: a listing that
	// marked both (or neither) would leave the tie-break of D1146 unreadable.
	var marked []string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "base") || strings.Contains(line, "tools") {
			marked = append(marked, line)
		}
	}
	if len(marked) != 2 {
		t.Fatalf("want one row per entry, got %d:\n%s", len(marked), out)
	}
	if !strings.Contains(marked[0], "default") || strings.Contains(marked[1], "default") {
		t.Errorf("the default marker is not on exactly the entry the catalog marks:\n%s", out)
	}
	// The digest comes from the record a build wrote, not from the entry's
	// definition: an entry nothing built shows none.
	if !strings.Contains(marked[0], "sha256:"+strings.Repeat("d", 64)) {
		t.Errorf("the built entry's row lacks the digest its record holds:\n%s", out)
	}
	if strings.Contains(marked[1], "sha256:") {
		t.Errorf("an entry nothing built shows a digest:\n%s", out)
	}

	asJSON, _, err := execute(t, "image", "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Project string `json:"project"`
		Entries []struct {
			Name    string   `json:"name"`
			Tags    []string `json:"tags"`
			Default bool     `json:"default"`
			Digest  string   `json:"digest"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(asJSON), &got); err != nil {
		t.Fatalf("%v: %s", err, asJSON)
	}
	if got.Project != "aurora" || len(got.Entries) != 2 {
		t.Fatalf("--json = %+v, want the project and two entries", got)
	}
	if got.Entries[0].Name != "base" || !got.Entries[0].Default || got.Entries[0].Digest == "" {
		t.Errorf("first entry = %+v", got.Entries[0])
	}
	if got.Entries[1].Default || got.Entries[1].Digest != "" {
		t.Errorf("second entry = %+v", got.Entries[1])
	}
}

type lsCommitRows struct {
	Entries []struct {
		Name          string `json:"name"`
		Digest        string `json:"digest"`
		SourceCommit  string `json:"source_commit"`
		ContextCommit string `json:"context_commit"`
	} `json:"entries"`
}

func TestImageLsShowsTheSourceCommit(t *testing.T) {
	f := catalogFixture(t)
	writeCatalogRecord(t, f, appSlug, "base", "sha256:"+strings.Repeat("d", 64))
	out, _, err := execute(t, "image", "ls")
	if err != nil {
		t.Fatal(err)
	}
	want := "sha256:" + strings.Repeat("d", 64) + "  " + strings.Repeat("a", 7)
	if !strings.Contains(out, want) {
		t.Errorf("image ls lacks the short source sha after the digest:\n%s", out)
	}
	if strings.Contains(out, strings.Repeat("a", 8)) {
		t.Errorf("image ls prints more than the short sha:\n%s", out)
	}
}

func TestImageLsJSONCarriesCommits(t *testing.T) {
	f := catalogFixture(t)
	writeCatalogRecordContext(t, f, appSlug, "base", "sha256:"+strings.Repeat("d", 64), strings.Repeat("e", 40))
	out, _, err := execute(t, "image", "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got lsCommitRows
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got.Entries[0].SourceCommit != strings.Repeat("a", 40) || got.Entries[0].ContextCommit != strings.Repeat("e", 40) {
		t.Errorf("commits = %+v", got.Entries[0])
	}
}

func TestImageLsJSONKeepsDigest(t *testing.T) {
	f := catalogFixture(t)
	writeCatalogRecord(t, f, appSlug, "base", "sha256:"+strings.Repeat("d", 64))
	out, _, err := execute(t, "image", "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got lsCommitRows
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Entries[0].Digest != "sha256:"+strings.Repeat("d", 64) {
		t.Errorf("digest = %q", got.Entries[0].Digest)
	}
}

func TestImageLsNotBuiltHasNoCommit(t *testing.T) {
	catalogFixture(t)
	out, _, err := execute(t, "image", "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "source_commit") || strings.Contains(out, "context_commit") {
		t.Errorf("a never-built entry carries a commit:\n%s", out)
	}
	text, _, err := execute(t, "image", "ls")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "(not built yet)") {
		t.Errorf("text row lost its marker:\n%s", text)
	}
}

// TestImageLsLabelsTheFugaroBase: the entry fugaro update writes on the pinned
// base reads as Fugaro's, in the text and in the document the console draws; an
// operator's own description and any other prebuilt image are left alone.
func TestImageLsLabelsTheFugaroBase(t *testing.T) {
	pin := "us-east5-docker.pkg.dev/proj-1234/fugaro-ghcr/dimipaun/fugaro-base:0.45.1@sha256:" + strings.Repeat("a", 64)
	entry := func(name, image, description string) string {
		return fmt.Sprintf("    - name: %s\n      description: %q\n      source: { kind: image, image: %q }\n", name, description, image)
	}
	for _, c := range []struct{ name, entries, want string }{
		{"the only entry", entry("base", pin, ""), "Fugaro base (no project image yet)"},
		{"beside another", entry("base", pin, "") + entry("web", "ghcr.io/acme/web:1", "ours"), "Fugaro base"},
		{"described", entry("base", pin, "my words"), "my words"},
		{"another image", entry("base", "ghcr.io/acme/base:1", ""), ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newCloudFixture(t)
			f.appendConfig(t, "image_source: ghcr.io/dimipaun\nimage_catalog:\n  entries:\n"+c.entries)
			out, _, err := execute(t, "image", "ls", "--json")
			if err != nil {
				t.Fatal(err)
			}
			var doc catalogLsOut
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatal(err)
			}
			if got := doc.Entries[0].Description; got != c.want {
				t.Errorf("description = %q, want %q", got, c.want)
			}
			text, _, err := execute(t, "image", "ls")
			if err != nil {
				t.Fatal(err)
			}
			if row, _, _ := strings.Cut(text, "\n"); !strings.HasSuffix(row, c.want) || strings.Contains(row, "not built yet") {
				t.Errorf("row = %q, want it to end with %q and claim no missing build", row, c.want)
			}
		})
	}
}

// TestImageLsDownloads: an entry's downloads list with whether a copy is in
// the mirror; an entry with none omits the member, and the text row counts.
func TestImageLsDownloads(t *testing.T) {
	f := newCloudFixture(t)
	downloadsNode(t, f, `{"tools":[{"url":"`+dlKafka+`","sha512":"`+dlHex512+`"},{"url":"`+dlMock+`","sha256":"`+dlHex256+`"}]}`)
	writeBucketFile(t, f, config.MirrorPrefix+"sha256/"+dlHex256, "x")

	out, _, err := execute(t, "image", "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Entries []map[string]json.RawMessage `json:"entries"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Entries) != 2 {
		t.Fatalf("%v: %s", err, out)
	}
	if _, ok := got.Entries[1]["downloads"]; ok {
		t.Errorf("an entry with no downloads carries the member: %s", out)
	}
	var dl []struct {
		URL      string `json:"url"`
		SHA256   string `json:"sha256"`
		SHA512   string `json:"sha512"`
		Mirrored bool   `json:"mirrored"`
	}
	if err := json.Unmarshal(got.Entries[0]["downloads"], &dl); err != nil || len(dl) != 2 {
		t.Fatalf("%v: %s", err, out)
	}
	if dl[0].URL != dlKafka || dl[0].SHA512 != dlHex512 || dl[0].Mirrored {
		t.Errorf("first = %+v", dl[0])
	}
	if dl[1].SHA256 != dlHex256 || !dl[1].Mirrored {
		t.Errorf("second = %+v", dl[1])
	}
	text, _, err := execute(t, "image", "ls")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "2 downloads, 1 mirrored") {
		t.Errorf("text lacks the count:\n%s", text)
	}
}

// TestImageLsSharedListsTheLockEntries: `--shared` lists the shared-image
// lock's entries instead of the catalog (D1143), the C8c design's columns.
func TestImageLsSharedListsTheLockEntries(t *testing.T) {
	f := catalogFixture(t)
	img := lockedImage(keyA, time.Date(2026, 10, 29, 9, 40, 11, 0, time.UTC), map[string]string{"acme/app": "web"})
	writeSharedLock(t, f, map[string]imagecheck.LockedImage{keyA: img})

	out, _, err := execute(t, "image", "ls", "--shared")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"IMAGE", "HASH", "REPOSITORIES", "LAST USE", sharedImageRef(keyA), shortHash(keyA), "acme/app", "2026-10-29"} {
		if !strings.Contains(out, want) {
			t.Errorf("image ls --shared lacks %q:\n%s", want, out)
		}
	}
	// The catalog is not what --shared prints: the two sources are one
	// command with a flag, and a listing that printed both would leave a
	// reader unable to tell which entry came from where.
	if strings.Contains(out, "the everyday image") {
		t.Errorf("--shared printed the catalog:\n%s", out)
	}
}

// TestImageAddWritesAnEntry: `fugaro image add` writes the entry into the
// project config, which is the copy fugaro update publishes (D1140, D1145).
// It backs the file up first, as every other writer of this file does.
func TestImageAddWritesAnEntry(t *testing.T) {
	catalogFixture(t)
	df := filepath.Join(t.TempDir(), "extra.Dockerfile")
	if err := os.WriteFile(df, []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// --no-apply: this test is about the write, and the chain a plain add runs
	// is what image_catalog_apply_test.go is about (D1565).
	out, _, err := execute(t, "image", "add", "extra", "--tags", "redis,postgres", "--inline", df, "--description", "a redis image", "--no-apply")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "saved, not live yet") {
		t.Errorf("image add --no-apply printed %q, want the sentence that says the entry is saved and not live yet", out)
	}
	path := os.Getenv("FUGARO_CONFIG")
	data, err := localcfg.ReadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Parse(data)
	if err != nil {
		t.Fatalf("the config after the add: %v\n%s", err, data)
	}
	if lc.ImageCatalog == nil || len(lc.ImageCatalog.Entries) != 3 {
		t.Fatalf("ImageCatalog = %+v, want the two entries plus the new one", lc.ImageCatalog)
	}
	added := lc.ImageCatalog.Entries[2]
	if added.Name != "extra" || added.Source.Kind != config.SourceInline || added.Source.Inline != "FROM scratch\n" {
		t.Errorf("the written entry = %+v", added)
	}
	if strings.Join(added.Tags, ",") != "redis,postgres" {
		t.Errorf("tags = %v", added.Tags)
	}
	// The two entries the file already had are still there: an add that
	// replaced the catalog would drop an operator's images silently.
	names := []string{lc.ImageCatalog.Entries[0].Name, lc.ImageCatalog.Entries[1].Name}
	if strings.Join(names, ",") != "base,tools" {
		t.Errorf("the existing entries are %v", names)
	}
	// A second add of the same name is refused, and the file is unchanged.
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = execute(t, "image", "add", "extra", "--tags", "redis", "--inline", df, "--no-apply")
	if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "extra") {
		t.Fatalf("adding a taken name: exit %d, err %v", ExitCode(err), err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("a refused add still wrote the config")
	}

	// --dockerfile names a Dockerfile in one of the project's repositories,
	// as owner/name:path, and --branch is the branch the build reads it from:
	// the entry keeps the pointer, so it follows the file rather than a copy
	// of it.
	if _, _, err := execute(t, "image", "add", "app", "--tags", "node", "--dockerfile", "acme/app:.fugaro/app.Dockerfile", "--branch", "release-1.0", "--no-apply"); err != nil {
		t.Fatal(err)
	}
	data, err = localcfg.ReadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lc, err = localcfg.Parse(data)
	if err != nil {
		t.Fatalf("the config after the add: %v\n%s", err, data)
	}
	if lc.ImageCatalog == nil || len(lc.ImageCatalog.Entries) != 4 {
		t.Fatalf("ImageCatalog = %+v, want the three entries plus the new one", lc.ImageCatalog)
	}
	src := lc.ImageCatalog.Entries[3].Source
	if src.Kind != config.SourceDockerfile || src.Repo != "acme/app" || src.Path != ".fugaro/app.Dockerfile" || src.Branch != "release-1.0" {
		t.Errorf("the written source = %+v, want the repository, the path and the branch", src)
	}

	// A --dockerfile that is not owner/name:path is refused before anything
	// is written: a pointer the build could not read is not an entry.
	for _, df := range []string{"acme/app", ":path", "acme/app:"} {
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = execute(t, "image", "add", "bad", "--dockerfile", df)
		if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "owner/name:path") {
			t.Errorf("--dockerfile %q: exit %d, err %v, want it refused as owner/name:path", df, ExitCode(err), err)
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != string(before) {
			t.Errorf("--dockerfile %q wrote the config", df)
		}
	}

	// The two definitions are one entry's alternatives, and --branch belongs
	// to the pointer alone: neither pair may be given together.
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"both definitions", []string{"--dockerfile", "acme/app:.fugaro/app.Dockerfile", "--inline", df}, "--inline"},
		{"a branch for an inline definition", []string{"--inline", df, "--branch", "main"}, "--branch"},
		{"no definition at all", []string{"--tags", "node"}, "needs a definition"},
	} {
		_, _, err := execute(t, append([]string{"image", "add", "bad"}, c.args...)...)
		if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: exit %d, err %v, want it refused naming %q", c.name, ExitCode(err), err, c.want)
		}
	}
}

// TestImageRmRefusesAnEntryAJobStillPointsAt: removing an entry a
// repository's job runs would leave that job on an image no catalog
// describes, so the removal is refused and nothing is written (D1145).
func TestImageRmRefusesAnEntryAJobStillPointsAt(t *testing.T) {
	catalogFixture(t)
	catalogCheckout(t, "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  app: { image_name: tools, commands: { build: sh build.sh, test: sh test.sh } }\n")
	path := os.Getenv("FUGARO_CONFIG")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	_, _, err = execute(t, "image", "rm", "tools")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v, want the removal refused", ExitCode(err), err)
	}
	for _, want := range []string{"tools", "acme/app", "app"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %v lacks %q", err, want)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("a refused rm still wrote the config")
	}

	// An entry no job runs is removed, and the file says so. --no-apply keeps
	// this test on the write: the chain is image_catalog_apply_test.go's.
	out, _, err := execute(t, "image", "rm", "base", "--no-apply")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "saved, not live yet") {
		t.Errorf("image rm --no-apply printed %q, want the sentence that says the removal is saved and not live yet", out)
	}
	data, err := localcfg.ReadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Parse(data)
	if err != nil {
		t.Fatalf("the config after the rm: %v\n%s", err, data)
	}
	if lc.ImageCatalog == nil || len(lc.ImageCatalog.Entries) != 1 || lc.ImageCatalog.Entries[0].Name != "tools" {
		t.Fatalf("ImageCatalog = %+v, want only tools left", lc.ImageCatalog)
	}
}

// publishedMapFixture is catalogFixture with the map in the published policy
// node: acme/app's jobs run tools, and the file here states no map at all —
// the shape a machine that did not write the map has, which is every machine
// the owner did not publish it from (D1906). It returns the database, so a
// test can break the node the map is read from.
func publishedMapFixture(t *testing.T) (*cloudFixture, *gcpfake.RTDB) {
	t.Helper()
	return publishedMapNodesFixture(t, projectpolicy.ImageMap{"acme/app": "tools"})
}

// publishedMapNodesFixture is publishedMapFixture with the map's own contents
// stated by the test: the repositories a published map names are not
// necessarily the ones this machine's config lists, and the guard has to answer
// about the node's own claim either way.
func publishedMapNodesFixture(t *testing.T, imap projectpolicy.ImageMap) (*cloudFixture, *gcpfake.RTDB) {
	t.Helper()
	return publishedBlockFixture(t, &projectpolicy.Policy{ImageMap: imap})
}

// publishedBlockFixture is the catalog fixture with the policy node stated by
// the test, so a test can publish whichever member of the map it is about —
// repo_images, whose keys are provider-qualified, or the legacy image_map. It
// returns the database, so a test can break the node the map is read from.
//
// The node is published for its image map, so its budget block is the one every
// published block has to carry: a block that names no mode is refused by the
// node's own reader (projectpolicy.validBudget). observe is the mode that asks
// the run for nothing, and the installation's own config is where this
// machine's budget lives — off is not a mode this release has (D3009).
func publishedBlockFixture(t *testing.T, block *projectpolicy.Policy) (*cloudFixture, *gcpfake.RTDB) {
	t.Helper()
	f := catalogFixture(t)
	db := gcpfake.NewRTDB(t)
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	block.Version, block.Budget = projectpolicy.Version, projectpolicy.Budget{Mode: "observe"}
	db.Set(projectpolicy.PathShared(), block)
	f.appendConfig(t, "budget: { mode: observe, rtdb_url: "+db.URL+" }\n")
	return f, db
}

// TestCatalogPointedAtByProvider: a repository and its provider are what a
// repo_images key names, so one name at two providers is two repositories and
// the guard a removal runs has to answer about each of them (R2). Read as the
// legacy map's bare name, neither key is a repository this project has: the
// guard saw no mapping, fell back to the catalog's default and removed an entry
// both jobs run — the state TestImageRmRefusesAnEntryThePublishedMapPointsAt
// describes, reached from the new member.
func TestCatalogPointedAtByProvider(t *testing.T) {
	for _, tc := range []struct{ name, key string }{
		{"the provider this machine records", "github/acme/app"},
		{"the other provider of the same name", "bitbucket/acme/app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			publishedBlockFixture(t, &projectpolicy.Policy{RepoImages: projectpolicy.RepoImages{tc.key: "tools"}})
			// No checkout of anything: what makes the mapping a claim is the
			// node's key, and the repository this config lists is acme/app at
			// GitHub — which is the first key and not the second.
			path := os.Getenv("FUGARO_CONFIG")
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}

			_, _, err = execute(t, "image", "rm", "tools")
			if ExitCode(err) != ExitUserError {
				t.Fatalf("exit %d, err %v, want the removal refused: the node's repo_images gives %s the entry", ExitCode(err), err, tc.key)
			}
			for _, want := range []string{"tools", "repo_images", tc.key} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal %v lacks %q", err, want)
				}
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Error("a refused rm still wrote the config")
			}

			// The control: the entry no key of the map names is still
			// removable, so what refuses above is the mapping.
			if _, _, err := execute(t, "image", "rm", "base", "--no-apply"); err != nil {
				t.Fatalf("removing the entry no mapping names: %v", err)
			}
		})
	}
}

// TestBakeNoteByProvider: the note `fugaro image map set` prints about a copy
// that still bakes a checkout is about who the map puts on that image, and a
// repo_images key names a repository at a provider — so the repository the copy
// bakes is the one its own provider spells. A read that compared the key by
// bare name would take the GitHub key for the Bitbucket repository of that
// name, or warn about the baked repository's own key, and the sentence the
// operator acts on would name the wrong jobs either way.
func TestBakeNoteByProvider(t *testing.T) {
	slug := mustSlug(gitprov.KindGitHub, "acme/app")
	baked, err := imagebake.Append([]byte("FROM example.invalid/base\n"), imagebake.Plan{Baked: []imagebake.Repo{{
		Repo: "acme/app", Slug: slug, URL: "https://github.com/acme/app.git", Branch: "main",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, images, exposed string
	}{
		{"the provider the checkout belongs to", "  github/acme/app: tools\n", ""},
		{"the other provider of the same name", "  bitbucket/acme/app: tools\n", "bitbucket/acme/app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCloudFixture(t)
			f.appendConfig(t, catalogYAML)
			f.appendConfig(t, "repo_images:\n"+tc.images)
			writeCatalogCopy(t, f, "tools", baked)

			_, errOut, err := execute(t, "image", "map", "set", "acme/app", "tools")
			if err != nil {
				t.Fatalf("image map set: %v\n%s", err, errOut)
			}
			if tc.exposed == "" {
				if strings.Contains(errOut, "could read it") {
					t.Errorf("stderr = %q, want no note: the map puts that image on the repository whose checkout the copy already bakes", errOut)
				}
				return
			}
			if !strings.Contains(errOut, tc.exposed) {
				t.Errorf("stderr = %q, want it to name %s, whose jobs this mapping puts on the baked image", errOut, tc.exposed)
			}
		})
	}
}

// TestImageRmRefusesAnEntryThePublishedMapPointsAt: the map that gives a
// repository's job an entry is a member of the published node, and the machine
// that runs the removal is normally not the one that published it, so the file
// here states no map. A guard reading the file alone saw no mapping, fell back
// to the catalog's default and removed an entry a job runs — and the node went
// on pointing acme/app at the entry that is gone, which refuses the checkout's
// next `fugaro update` and every `fugaro run` of that repository with
// catalog.UnknownMappedEntryError: a state only another command could repair,
// against the HARD RULE on update.
//
// The second half is a node this machine cannot read. Failing open there
// deletes an entry the guard could not check, which is the same removal by
// accident, so the removal is refused instead.
func TestImageRmRefusesAnEntryThePublishedMapPointsAt(t *testing.T) {
	_, db := publishedMapFixture(t)
	// The workflow names nothing: what gives its job tools is the map.
	catalogCheckout(t, "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n")
	path := os.Getenv("FUGARO_CONFIG")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	_, _, err = execute(t, "image", "rm", "tools")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v, want the removal refused: the published map points this repository at the entry", ExitCode(err), err)
	}
	for _, want := range []string{"tools", "acme/app", "app"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %v lacks %q", err, want)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("a refused rm still wrote the config")
	}

	db.DenyRead(projectpolicy.PathShared())
	if _, _, err := execute(t, "image", "rm", "tools"); err == nil {
		t.Fatal("the removal went ahead without reading the map: an entry a job may run was deleted on an unread node")
	}
	after, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("a refused rm still wrote the config")
	}
}

// TestImageRmRefusesAnEntryTheMapPointsAtWithoutACheckout: the map is the
// project's own claim about a repository's job (D1906), and it is the claim a
// removal can leave dangling whether or not this machine has a checkout of that
// repository. A guard that skipped a repository with no checkout asked nothing
// about it and removed the entry the map gives it — the same state the checkout
// half of TestImageRmRefusesAnEntryThePublishedMapPointsAt covers, reached from
// the machine that has no file to read: the node goes on pointing the
// repository at an entry that is gone, and its next `fugaro update` and every
// `fugaro run` of it refuse with catalog.UnknownMappedEntryError until someone
// republishes the map.
//
// The removal of an entry the map gives nobody is still allowed, so what
// refuses here is the mapping and not the missing checkout.
func TestImageRmRefusesAnEntryTheMapPointsAtWithoutACheckout(t *testing.T) {
	publishedMapFixture(t)
	// No catalogCheckout here: this machine has no checkout of acme/app, which
	// the project's config lists and the published map gives tools.
	path := os.Getenv("FUGARO_CONFIG")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	_, _, err = execute(t, "image", "rm", "tools")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v, want the removal refused: the published map points acme/app at the entry, and a checkout here is not what makes that true", ExitCode(err), err)
	}
	for _, want := range []string{"tools", "acme/app", "repo_images"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %v lacks %q", err, want)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("a refused rm still wrote the config")
	}

	// The control: the default entry the map gives nobody is still removable.
	// --no-apply keeps these removals on the write; the chain is
	// image_catalog_apply_test.go's (D1565).
	if _, _, err := execute(t, "image", "rm", "base", "--no-apply"); err != nil {
		t.Fatalf("removing the entry no mapping names: %v", err)
	}
}

// TestImageRmRefusesAnEntryTheMapGivesARepositoryThisMachineDoesNotList: the
// published map is the project's, and the repositories it names are not
// necessarily the ones this machine's config lists — a teammate's repository,
// or one whose repos: entry a person removed here, keeps its mapping in the
// node because `fugaro update` publishes the node and never cross-checks the
// list. A guard that iterated the config's repositories alone therefore removed
// the entry that mapping names, and the node went on pointing the repository at
// an entry that is gone: that repository's deploy and every launch of it refuse
// with catalog.UnknownMappedEntryError until someone runs another command,
// which is what the HARD RULE on update forbids.
//
// The removal of an entry the map gives no repository at all is still allowed,
// so what refuses here is the mapping and not the repository the config omits.
func TestImageRmRefusesAnEntryTheMapGivesARepositoryThisMachineDoesNotList(t *testing.T) {
	publishedMapNodesFixture(t, projectpolicy.ImageMap{"acme/other": "tools"})
	// No checkout of anything: acme/other is not in this config's repos: at
	// all, which is the state the guard has to answer about from the node.
	path := os.Getenv("FUGARO_CONFIG")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	_, _, err = execute(t, "image", "rm", "tools")
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v, want the removal refused: the published map gives acme/other the entry, and whether this machine lists that repository is not what makes it a claim", ExitCode(err), err)
	}
	for _, want := range []string{"tools", "acme/other", "repo_images"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %v lacks %q", err, want)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("a refused rm still wrote the config")
	}

	// The control: the entry the map gives nobody is still removable.
	if _, _, err := execute(t, "image", "rm", "base", "--no-apply"); err != nil {
		t.Fatalf("removing the entry the map gives nobody: %v", err)
	}
}

// TestImageRmAllowsAnEntryAListedRepositoriesJobDoesNotRun: the sweep over the
// map's values is for the repositories this machine's config does not list, and
// a repository it DOES list was already judged by the resolver asked above it:
// a workflow's own image_name: beats the map (T1 b). A sweep that
// read a listed key as a claim too refused the removal of an entry no job runs
// — the direction D1145 does not forbid, and the entry the person is removing
// because nothing uses it.
//
// The control is this file's TestImageRmRefusesAnEntryThePublishedMapPointsAt:
// the same fixture with the workflow silent, where the map IS the job's answer
// and the removal is refused. What tells the two apart is the workflow, not the
// key.
func TestImageRmAllowsAnEntryAListedRepositoriesJobDoesNotRun(t *testing.T) {
	for _, tc := range []struct {
		name, yaml string
	}{
		// base is the catalog's default and another entry of the catalog, so
		// the workflow's job runs an image no removal here touches.
		{"a workflow that names another entry", "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  app: { image_name: base, commands: { build: sh build.sh, test: sh test.sh } }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			publishedMapFixture(t)
			catalogCheckout(t, tc.yaml)

			if _, _, err := execute(t, "image", "rm", "tools", "--no-apply"); err != nil {
				t.Fatalf("removing the entry this repository's job does not run: %v", err)
			}
			data, err := localcfg.ReadConfigFile(os.Getenv("FUGARO_CONFIG"))
			if err != nil {
				t.Fatal(err)
			}
			lc, err := localcfg.Parse(data)
			if err != nil {
				t.Fatalf("the config after the rm: %v\n%s", err, data)
			}
			if lc.ImageCatalog == nil || len(lc.ImageCatalog.Entries) != 1 || lc.ImageCatalog.Entries[0].Name != "base" {
				t.Fatalf("ImageCatalog = %+v, want tools gone and base left", lc.ImageCatalog)
			}
		})
	}
}

// TestImageRmAllowsAnEntryARepositorySpelledDifferentlyDoesNotRun: the map's
// keys are canonical (D1906) and a repos: key is the operator's own spelling
// (localcfg.Config.RepoFor canonicalizes both sides to match them), so a config
// whose repositories: entry is Acme/App while the node names acme/app is one
// repository read two ways. A sweep that looked the map's key up in the repos
// map directly read that repository as unlisted, judged it again by the map
// after the resolver had already judged it, and refused the removal of an entry
// its job does not run — over a capital letter.
//
// The control is TestImageRmAllowsAnEntryAListedRepositoriesJobDoesNotRun: the
// same workflow and the same repository, spelled the way the node spells it,
// where both the old lookup and this one leave it to the resolver.
func TestImageRmAllowsAnEntryARepositorySpelledDifferentlyDoesNotRun(t *testing.T) {
	publishedMapFixture(t)
	catalogCheckout(t, "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n  app: { image_name: base, commands: { build: sh build.sh, test: sh test.sh } }\n")
	// The checkout's origin is acme/app, as catalogCheckoutFiles sets it, so the
	// repository is this machine's whatever the key's case is.
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	spelled := strings.Replace(string(data), "\n  acme/app:", "\n  Acme/App:", 1)
	if spelled == string(data) {
		t.Fatalf("the fixture's config no longer states a repos: key to respell:\n%s", data)
	}
	if err := os.WriteFile(path, []byte(spelled), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, _, err := execute(t, "image", "rm", "tools", "--no-apply"); err != nil {
		t.Fatalf("removing the entry this repository's job does not run, its key spelled as a person writes it: %v", err)
	}
	after, err := localcfg.ReadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Parse(after)
	if err != nil {
		t.Fatalf("the config after the rm: %v\n%s", err, after)
	}
	if lc.ImageCatalog == nil || len(lc.ImageCatalog.Entries) != 1 || lc.ImageCatalog.Entries[0].Name != "base" {
		t.Fatalf("ImageCatalog = %+v, want tools gone and base left", lc.ImageCatalog)
	}
}

// TestImageCatalogGateIsSpelledApartFromThePriceCatalog: the image family's
// skew gate is the image catalog's own pair (D1156), so it judges an image
// document by the release that reads image_catalog and never by the price
// catalog's catalogSince (F14).

// TestUpdatePrintsTheDeployTimePinWarning: D1146's warning is computed where
// the job's image is chosen — deploy time — and rides the spec
// (WorkflowSpec.Warnings, PIC5). fugaro update reads it and prints it, so the
// run that moves a job onto an entry its needs have outgrown says so, and the
// --json result carries it too. Every account a workflow may choose among
// gets its own spec, and the same warning in each: a person reads it once.
func TestUpdatePrintsTheDeployTimePinWarning(t *testing.T) {
	const pin = "the catalog entry base this job pins does not cover the tags it needs: missing [node]"
	var out strings.Builder
	r := &initRun{w: &out}
	printWorkflowWarnings(r, infra.RepoSpec{Workflows: map[string]infra.WorkflowSpec{
		"app":     {Name: "app", Warnings: []string{pin}},
		"app__b":  {Name: "app", Warnings: []string{pin}},
		"deploy":  {Name: "deploy", Warnings: []string{"the catalog entry tools this job pins does not cover the tags it needs: missing [go]"}},
		"nothing": {Name: "nothing"},
	}})
	if got := strings.Count(out.String(), pin); got != 1 {
		t.Errorf("the warning is printed %d times, want once:\n%s", got, out.String())
	}
	for _, want := range []string{"Warning: " + pin, "missing [go]"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the update printed %q, want %q", out.String(), want)
		}
	}
	if len(r.res.Warnings) != 2 {
		t.Errorf("the run's warnings are %v, want the two the specs carry", r.res.Warnings)
	}

	// And the update path is where it is read: the field had no reader at
	// all before this, so a spec that carries a warning and a stage that
	// never asks for it is the gap this test exists for.
	src, err := os.ReadFile("init_repo_engine.go")
	if err != nil {
		t.Fatal(err)
	}
	call := strings.Index(string(src), "printWorkflowWarnings(r, spec)")
	if call < 0 {
		t.Fatal("init_repo_engine.go does not read the specs' warnings: fugaro update prints none of them")
	}
	if at := strings.LastIndex(string(src)[:call], "infra.Repo(in)"); at < 0 || call-at > 300 {
		t.Error("the warnings are read somewhere other than the stage that builds the specs fugaro update applies")
	}
}

// TestCatalogUnfetchableJudgesOnlyAProviderWithoutAReader: `fugaro image add`
// and `fugaro validate` refuse a dockerfile source the build could not fetch,
// and the only thing they can judge before a build is the kind this machine's
// config names. That is why a Bitbucket repository is no longer refused here
// — its adapter reads a file now, which is what the catalog's dockerfile
// source needed — while a kind with no reader still is, and why a repository
// the config does not list is left alone: the build takes that one's kind
// from its own checkout, and nothing is refused on a guess.
func TestCatalogUnfetchableJudgesOnlyAProviderWithoutAReader(t *testing.T) {
	lc := &localcfg.Config{Repos: map[string]localcfg.Repo{
		"acme/app": {Provider: gitprov.KindBitbucket},
		"acme/web": {Provider: gitprov.KindGitHub},
		"acme/old": {Provider: "gitlab"},
		"acme/new": {},
	}}
	entry := func(name, repo string) config.Entry {
		return config.Entry{Name: name, Source: config.Source{
			Kind: config.SourceDockerfile, Repo: repo, Path: "docker/agent.Dockerfile"}}
	}
	for _, e := range []config.Entry{
		entry("app", "acme/app"),
		entry("web", "acme/web"),
		entry("new", "acme/new"),
		entry("unlisted", "acme/other"),
	} {
		if err := catalogUnfetchable(lc, e); err != nil {
			t.Errorf("%s on %s: %v, want no refusal", e.Name, e.Source.Repo, err)
		}
	}
	if err := catalogUnfetchable(lc, config.Entry{Name: "inline", Source: config.Source{
		Kind: config.SourceInline, Inline: "FROM scratch\n"}}); err != nil {
		t.Errorf("an inline source was refused: %v", err)
	}
	if err := catalogUnfetchable(nil, entry("old", "acme/old")); err != nil {
		t.Errorf("catalogUnfetchable with no config = %v, want no refusal", err)
	}
	e := entry("old", "acme/old")
	err := catalogUnfetchable(lc, e)
	if err == nil {
		t.Fatal("a dockerfile source on a provider with no reader was accepted")
	}
	if want := catalog.UnreadableRefusal(e, "gitlab").Error(); err.Error() != want {
		t.Errorf("the refusal = %q, want the one the build gives (%q)", err, want)
	}
}

// catalogOnDisk reads back the project config the fixture's commands write.
func catalogOnDisk(t *testing.T, path string) *localcfg.Config {
	t.Helper()
	data, err := localcfg.ReadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Parse(data)
	if err != nil {
		t.Fatalf("the config after the write: %v\n%s", err, data)
	}
	return lc
}

// TestImageAddPrebuiltWritesASourceImage: --image writes a prebuilt entry — a
// config.SourceImage — exactly as --dockerfile writes a built one, so the one
// source kind a selection and a run already consume is one a command can
// create (D1174; F10: a prebuilt entry was creatable only by a hand edit of a
// document `fugaro image ls` reads).
func TestImageAddPrebuiltWritesASourceImage(t *testing.T) {
	catalogFixture(t)
	path := os.Getenv("FUGARO_CONFIG")
	// --no-apply: this test is about the write (D1565).
	out, _, err := execute(t, "image", "add", "legacy", "--tags", "node,postgres",
		"--image", "ghcr.io/acme/legacy:1.2", "--description", "what the old pipeline pushed", "--no-apply")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "saved, not live yet") {
		t.Errorf("image add --no-apply printed %q, want the sentence that says the entry is saved and not live yet", out)
	}
	lc := catalogOnDisk(t, path)
	if lc.ImageCatalog == nil || len(lc.ImageCatalog.Entries) != 3 {
		t.Fatalf("ImageCatalog = %+v, want the two entries and the new one", lc.ImageCatalog)
	}
	added := lc.ImageCatalog.Entries[2]
	if added.Name != "legacy" {
		t.Fatalf("the written entry = %+v", added)
	}
	if added.Source.Kind != config.SourceImage || added.Source.Image != "ghcr.io/acme/legacy:1.2" {
		t.Errorf("the written source = %+v, want the prebuilt reference", added.Source)
	}
	// No member of the other two kinds is written beside it: an entry holding
	// two definitions would leave which one a run reads unstated, which is the
	// rule the catalog's own validation carries for this kind.
	if added.Source.Repo != "" || added.Source.Path != "" || added.Source.Branch != "" || added.Source.Inline != "" {
		t.Errorf("a prebuilt source carries more than the reference: %+v", added.Source)
	}
	if strings.Join(added.Tags, ",") != "node,postgres" {
		t.Errorf("tags = %v", added.Tags)
	}
	// The two entries the file already had are still there.
	names := []string{lc.ImageCatalog.Entries[0].Name, lc.ImageCatalog.Entries[1].Name}
	if strings.Join(names, ",") != "base,tools" {
		t.Errorf("the existing entries are %v", names)
	}

	// A reference the catalog's own grammar refuses is refused before anything
	// is written: a value a registry would not serve is not an entry, and the
	// refusal is the validator's, not one this flag invents.
	for _, ref := range []string{"Example.COM/App:1", "ghcr.io/acme/legacy@sha256:" + strings.Repeat("a", 10)} {
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = execute(t, "image", "add", "bad", "--image", ref)
		if ExitCode(err) != ExitUserError || !strings.Contains(err.Error(), "container image reference") {
			t.Errorf("--image %q: exit %d, err %v, want it refused as a container image reference", ref, ExitCode(err), err)
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != string(before) {
			t.Errorf("--image %q wrote the config", ref)
		}
	}
}

// TestImageAddRefusesImageWithDockerfile: the three sources are one entry's
// alternatives, and --image is refused together with --dockerfile, with
// --inline and with --branch rather than resolving one of them (D1174: two
// flags "mutually exclusive by meaning, which the command has to refuse
// together rather than resolve").
func TestImageAddRefusesImageWithDockerfile(t *testing.T) {
	catalogFixture(t)
	path := os.Getenv("FUGARO_CONFIG")
	df := filepath.Join(t.TempDir(), "extra.Dockerfile")
	if err := os.WriteFile(df, []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		args []string
		want []string
	}{
		{"--image with --dockerfile",
			[]string{"--image", "ghcr.io/acme/legacy:1.2", "--dockerfile", "acme/app:.fugaro/app.Dockerfile"},
			[]string{"--image", "--dockerfile"}},
		{"--image with --inline",
			[]string{"--image", "ghcr.io/acme/legacy:1.2", "--inline", df},
			[]string{"--image", "--inline"}},
		{"--image with --branch",
			[]string{"--image", "ghcr.io/acme/legacy:1.2", "--branch", "release-1.0"},
			[]string{"--image", "--branch"}},
	} {
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = execute(t, append([]string{"image", "add", "bad"}, c.args...)...)
		if ExitCode(err) != ExitUserError {
			t.Errorf("%s: exit %d, err %v, want a user error", c.name, ExitCode(err), err)
		}
		for _, want := range c.want {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: err %v, want the refusal to name %s", c.name, err, want)
			}
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != string(before) {
			t.Errorf("%s wrote the config", c.name)
		}
	}
}

// TestImageLsShowsThePrebuiltEntry: the entry the flag writes is an entry
// `fugaro image ls` shows like any other, with its reference as the source
// line — the listing and the writer agree, which is what F10's hand edit could
// not promise.
func TestImageLsShowsThePrebuiltEntry(t *testing.T) {
	catalogFixture(t)
	if _, _, err := execute(t, "image", "add", "legacy", "--tags", "node",
		"--image", "ghcr.io/acme/legacy:1.2", "--description", "what the old pipeline pushed", "--no-apply"); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute(t, "image", "ls")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"legacy", "node", "image ghcr.io/acme/legacy:1.2", "what the old pipeline pushed"} {
		if !strings.Contains(out, want) {
			t.Errorf("image ls lacks %q:\n%s", want, out)
		}
	}
	// The default marker is on the entry the catalog marks and not on this one:
	// a prebuilt entry does not take the default by existing.
	var marked []string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "legacy") {
			marked = append(marked, line)
		}
	}
	if len(marked) != 1 || strings.Contains(marked[0], "default") {
		t.Errorf("the prebuilt entry is not listed once, unmarked:\n%s", out)
	}
	// The JSON document carries the same source line, so the console's own
	// reader sees what the terminal does.
	jsonOut, _, err := execute(t, "image", "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc catalogLsOut
	if err := json.Unmarshal([]byte(jsonOut), &doc); err != nil {
		t.Fatalf("image ls --json: %v\n%s", err, jsonOut)
	}
	var found bool
	for _, e := range doc.Entries {
		if e.Name == "legacy" {
			found = true
			if e.Source != "image ghcr.io/acme/legacy:1.2" {
				t.Errorf("the prebuilt entry's source = %q", e.Source)
			}
		}
	}
	if !found {
		t.Errorf("image ls --json lacks the prebuilt entry:\n%s", jsonOut)
	}
}
