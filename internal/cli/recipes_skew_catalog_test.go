package cli

//fugaro:labels recipes

import (
	"encoding/json"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/testutil"
)

const sandboxCatalogYAML = `image_catalog:
  entries:
    - name: sandbox-web
      tags: [node]
      source: { kind: inline, inline: "FROM scratch" }
`

func writeEntryBaseRecord(t *testing.T, f *cloudFixture, slug, entry, baseRef string) {
	t.Helper()
	data, err := json.Marshal(imagecheck.CatalogRecordState{Version: imagecheck.CatalogRecordVersion, Entry: entry, BaseRef: baseRef})
	if err != nil {
		t.Fatal(err)
	}
	key, err := gcp.CatalogLegacyRecordKey(slug, entry)
	if err != nil {
		t.Fatal(err)
	}
	writeBucketFile(t, f, key, string(data))
}

// A repository that runs a catalog entry is judged by the entry's build
// record. Its per-workflow record can never be refreshed while repo-level
// images are disabled, so judging it refused every launch of such a
// repository for good.
//
// Mutation (drop the launchCatalogEntry branch in checkImageSinceDev): the
// first row is refused on the stale per-workflow record.

// A repository whose image is its own is judged by its per-workflow record as
// ever, whatever catalog the project has.

// mappedToSandboxWeb is the project's repo-to-image map naming the entry the
// map tests below deploy the job with (D1906).
const mappedToSandboxWeb = "image_map:\n  acme/app: sandbox-web\n"

// twoEntryCatalogYAML is sandboxCatalogYAML with a second entry, one the
// project's map can name for a repository while the job it deployed still runs
// the first entry's image: the map is a project's answer for the repository
// and it moves on when the project repoints it, while a job's image is fixed
// when the job is deployed (F7).
const twoEntryCatalogYAML = sandboxCatalogYAML + `    - name: sandbox-svc
      tags: [node]
      source: { kind: inline, inline: "FROM scratch" }
`

// launchOutsideAnyCheckout puts the test in a directory that is not a
// checkout of anything: the `fugaro run --repo` a person or the desktop
// console makes from anywhere, which is the launch with no workflow file to
// read.
func launchOutsideAnyCheckout(t *testing.T) {
	t.Helper()
	testutil.IsolateGit(t)
	t.Chdir(t.TempDir())
}

// A repository the project's map gives a catalog entry is judged by that
// entry's record even when the launch holds no checkout of the repository:
// the map is what the deploy-time spec builder read when it gave the job the
// entry's image (D1906), so the entry is the only record there is to judge —
// the per-workflow record is one `fugaro image build --workflow` and `image
// refresh` refuse to write while repo-level images are disabled (D1900), and
// reading it refused every launch of a catalog repository from outside its
// checkout, in the wording of a record that can never exist.
//
// Mutation (drop the map fallback in deployedCatalogEntry): both
// catalog-wording rows are refused on the stale per-workflow record instead,
// in the per-repository wording naming fugaro update.
//
// Mutation (compare the map's entry with itself rather than with the deployed
// image's, `mapped == mapped`): the last row is admitted on the record of an
// entry the map does not name for this repository.

// A repository the project's map does not name, launched with no checkout, is
// judged by its own record as ever: what the map does not claim about the
// repository, a launcher with no file cannot claim either, and the deployed
// image's being an entry's is not the answer — a repository the project gives
// its own image has one, and the record describing that image is the one to
// read.

// mappedEntryName reads the map the way the resolver does: under
// Canonical(provider, repo) when the project's effective map is repo_images,
// which is the form its keys are validated in, and under the repository's
// canonical form when it is the legacy image_map. A `--repo` spelled in another
// case must reach the same entry, two providers of one name must reach two
// entries, and an empty name is no mapping.
func TestMappedEntryNameReadsTheMapCanonically(t *testing.T) {
	byProvider := map[string]string{
		"github/acme/app":    "sandbox-web",
		"bitbucket/acme/app": "sandbox-svc",
		"github/acme/blank":  "",
	}
	byName := map[string]string{"acme/app": "sandbox-web", "acme/blank": ""}
	for _, tc := range []struct {
		name           string
		provider       string
		images         map[string]string
		fromRepoImages bool
		repo           string
		want           string
		ok             bool
	}{
		{"repo_images as written", "github", byProvider, true, "acme/app", "sandbox-web", true},
		{"the other provider's key", "bitbucket", byProvider, true, "acme/app", "sandbox-svc", true},
		{"repo_images in another case", "github", byProvider, true, "Acme/App", "sandbox-web", true},
		{"repo_images with no key for this repository", "bitbucket", byProvider, true, "acme/other", "", false},
		{"the legacy map by bare name", "", byName, false, "acme/app", "sandbox-web", true},
		{"the legacy map in another case", "", byName, false, "Acme/App", "sandbox-web", true},
		{"not in the map", "", byName, false, "acme/other", "", false},
		{"a name that is no repository", "", byName, false, "not a repo", "", false},
		{"a blank name is no mapping", "", byName, false, "acme/blank", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := mappedEntryName(tc.provider, tc.images, tc.fromRepoImages, tc.repo)
			if got != tc.want || ok != tc.ok {
				t.Errorf("mappedEntryName(%q, %v, %v, %q) = %q, %v; want %q, %v", tc.provider, tc.images, tc.fromRepoImages, tc.repo, got, ok, tc.want, tc.ok)
			}
		})
	}
	if _, ok := mappedEntryName("github", nil, true, "acme/app"); ok {
		t.Error("a project that maps nothing named an entry")
	}
	if _, ok := mappedEntryName("", nil, false, "acme/app"); ok {
		t.Error("a project that maps nothing named an entry")
	}
}
