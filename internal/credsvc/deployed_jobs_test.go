package credsvc_test

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// TestProfileJobsForAreDeployedJobs holds the service's admission to the jobs
// the deployer really deploys: the set is infra.ProfileJobs', read from the
// local config and the published node, not projectpolicy.ProfileJobEntries()
// re-multiplied here. It is an external test because infra imports credsvc.
func TestProfileJobsForAreDeployedJobs(t *testing.T) {
	const local = `version: 1
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
registry: us-east5-docker.pkg.dev/proj-1234/fugaro
registry_host: us-east5-docker.pkg.dev/proj-1234
base_images: {base: us-east5-docker.pkg.dev/proj-1234/fugaro-base/fugaro-base:dev-0123abc}
build: { service_account: fugaro-build@proj-1234.iam.gserviceaccount.com }
user: test@example.com
repos:
  acme/webapp: { provider: github, base_branch: main, workflows: [web], github_app_id: "123456789" }
job_shapes:
  standard: { provider: github, cpu: 2, memory: 8Gi, timeout_class: 6h }
  strict: { provider: github, cpu: 2, memory: 8Gi, timeout_class: 6h }
image_catalog:
  entries:
    - name: go
      default: true
      source: { kind: image, image: ghcr.io/acme/go:1 }
    - name: node
      source: { kind: image, image: ghcr.io/acme/node:1 }
repo_images:
  github/acme/webapp: node
`
	const profile = `{"provider": "github", "cpu": 2, "memory": "8Gi", "timeout_class": "6h", "allow_repos": ["github/acme/webapp", "github/acme/other"]}`
	node := `{"version": 16, "allow_repos": ["github/acme/webapp", "github/acme/other"], "job_shapes": {"standard": ` + profile + `, "strict": ` + profile + `},
		"image_catalog": {"entries": [
			{"name": "go", "default": true, "source": {"kind": "image", "image": "ghcr.io/acme/go:1"}},
			{"name": "node", "source": {"kind": "image", "image": "ghcr.io/acme/node:1"}}]},
		"repo_images": {"github/acme/webapp": "node"}}`

	lc, err := localcfg.Parse([]byte(local))
	if err != nil {
		t.Fatal(err)
	}
	p, found, err := projectpolicy.Decode([]byte(node))
	if err != nil || !found {
		t.Fatalf("Decode = (%v, %v)", found, err)
	}
	deployed, err := infra.ProfileJobs(lc, p, "fugaro-runs-proj-1234", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{"github/acme/webapp", "github/acme/other"} {
		got := credsvc.ProfileJobsFor(p, repo)
		if len(got) != 2 {
			t.Fatalf("%s: the service admits %v, want one job per profile", repo, got)
		}
		for _, job := range got {
			if _, ok := deployed[job]; !ok {
				t.Errorf("%s: the service admits job %s, which infra.ProfileJobs does not deploy", repo, job)
			}
		}
	}
}
