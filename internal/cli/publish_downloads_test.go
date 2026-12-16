package cli

//fugaro:labels project,update

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

var downloadsSum = strings.Repeat("a", 64)

var catalogDownloadsYAML = "image_catalog:\n  entries:\n" +
	"    - name: app\n      tags: [node]\n" +
	"      source: { kind: dockerfile, repo: acme/app, path: .fugaro/app.Dockerfile }\n" +
	"      downloads:\n        - url: https://example.com/k.tgz\n          sha256: \"" + strings.Repeat("a", 64) + "\"\n"

func TestPublishOmitsEmptyImageDownloads(t *testing.T) {
	f := newProjectFixture(t, "")
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if raw := nodeJSON(t, f, projectpolicy.PathShared()); strings.Contains(raw, "image_downloads") {
		t.Errorf("a project with no downloads published the key:\n%s", raw)
	}
}

func TestPublishKeepsNodeImageDownloads(t *testing.T) {
	f := newProjectFixture(t, catalogDownloadsYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	p := publishedPolicy(t, f)
	if got := p.DownloadsFor("app"); len(got) != 1 || got[0].SHA256 != downloadsSum {
		t.Fatalf("DownloadsFor(app) = %v, want the entry's download", got)
	}
	raw := nodeJSON(t, f, projectpolicy.PathShared())
	if strings.Contains(raw, `"downloads"`) && !strings.Contains(raw, `"image_downloads"`) {
		t.Errorf("downloads published outside image_downloads:\n%s", raw)
	}

	// A config that writes no catalog keeps the node's block.
	setConfig(t, f, func(s string) string {
		return strings.Replace(s, catalogDownloadsYAML, "", 1)
	})
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	if got := publishedPolicy(t, f).DownloadsFor("app"); len(got) != 1 {
		t.Errorf("a config with no catalog dropped the node's downloads: %v", got)
	}
}

func TestUpdateDiffSeesImageDownloads(t *testing.T) {
	f := newProjectFixture(t, catalogDownloadsYAML)
	if _, _, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatal(err)
	}
	lc, err := localcfg.Load(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if ds := policyConfigDrift(lc, publishedPolicy(t, f), nil); len(ds) != 0 {
		t.Fatalf("drift right after a publish: %v", ds)
	}
	p := publishedPolicy(t, f)
	p.ImageDownloads = nil
	var members []string
	for _, d := range policyConfigDrift(lc, p, nil) {
		members = append(members, d.Member)
	}
	if len(members) != 1 || members[0] != "image_downloads" {
		t.Errorf("drift = %v, want [image_downloads]", members)
	}
}
