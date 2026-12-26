package cli

//fugaro:labels init

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// Moving the default entry onto a new base pin rewrites the catalog: the
// project's leak-scan allowances ride in the same block and must survive it, or
// the next rebuild fails on the finding they excused.
// Mutation (run, restore): return &config.Catalog{Entries: entries}, moved.
func TestRepinningTheDefaultEntryKeepsTheScanAllowances(t *testing.T) {
	const host = "us-east5-docker.pkg.dev/proj-1234"
	pin := func(v string) string {
		return host + "/fugaro-ghcr/dimipaun/fugaro-base:" + v + "@sha256:" + strings.Repeat("a", 64)
	}
	allow := []config.ScanAllowance{{Rule: "stripe-publishable-token", Path: `^/work/repo/a\.js$`, Entry: "web"}}
	cat := &config.Catalog{
		Entries:   []config.Entry{{Name: "base", Default: true, Source: config.Source{Kind: config.SourceImage, Image: pin("0.48.0")}}},
		ScanAllow: allow,
	}
	next, moved := repinnedDefaultCatalog(cat, host, "dimipaun", config.BaseKind, pin("0.49.0"), "0.49.0")
	if len(moved) != 1 || next.Entries[0].Source.Image != pin("0.49.0") {
		t.Fatalf("the default entry did not move: %v, %+v", moved, next.Entries)
	}
	if len(next.ScanAllow) != 1 || next.ScanAllow[0] != allow[0] {
		t.Fatalf("scan_allow = %+v, want %+v", next.ScanAllow, allow)
	}
	if cat.Entries[0].Source.Image != pin("0.48.0") {
		t.Fatalf("the input catalog was changed")
	}
}
