package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/verify"
)

// reportingShard writes a report naming <name>.t and fails while failFile
// exists; an unnamed one fails with no report at all.
func reportingShard(name, failFile string, unnamed bool) verify.Shard {
	report := func(body string) string {
		return `mkdir -p build/` + name + `; echo '<testsuite><testcase classname="` + name + `" name="t">` + body + `</testcase></testsuite>' > build/` + name + `/TEST.xml`
	}
	failing := report("<failure/>") + "; exit 1"
	if unnamed {
		failing = "exit 1"
	}
	return verify.Shard{Name: name, Reports: []string{"build/" + name + "/*.xml"},
		Run: []string{"if [ -f '" + failFile + "' ]; then " + failing + "; fi; " + report("")}}
}

// TestServedRerunKeepsTheFirstVerifysCoverage: a passing rerun verifies the
// commit only when every shard the change selects has passed.
func TestServedRerunKeepsTheFirstVerifysCoverage(t *testing.T) {
	for _, c := range []struct {
		name    string
		first   verify.Request
		unnamed bool // shard b fails too, naming no test
		fixB    bool
		passes  bool
		counts  bool
	}{
		{name: "whole", first: verify.Request{Kind: verify.KindTest}, passes: true, counts: true},
		{name: "final", first: verify.Request{Kind: verify.KindTest, Final: true}, passes: true, counts: true},
		{name: "picked", first: verify.Request{Kind: verify.KindTest, Shard: []string{"a"}}, passes: true},
		{name: "unnamed", first: verify.Request{Kind: verify.KindTest}, unnamed: true},
		{name: "unnamed, fixed", first: verify.Request{Kind: verify.KindTest}, unnamed: true, fixB: true, passes: true, counts: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			failA, failB := filepath.Join(dir, "a"), filepath.Join(dir, "b")
			f := newServed(t, "true", reportingShard("a", failA, false), reportingShard("b", failB, true))
			if err := os.WriteFile(filepath.Join(f.repo, ".git", "info", "exclude"), []byte("build/\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			base := strings.TrimSpace(testutil.Git(t, f.repo, "rev-parse", "HEAD"))
			f.r.verifySettings.BaseSHA = base
			testutil.Git(t, f.repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--quiet", "--allow-empty", "-m", "work")
			head := strings.TrimSpace(testutil.Git(t, f.repo, "rev-parse", "HEAD"))
			mark := func(path string) {
				if err := os.WriteFile(path, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			mark(failA)
			if c.unnamed {
				mark(failB)
			}
			if resp, err := f.ask(c.first); err != nil || resp.Passed {
				t.Fatalf("first verify = %+v, err = %v, want a failure", resp, err)
			}
			if err := os.Remove(failA); err != nil {
				t.Fatal(err)
			}
			if c.fixB {
				if err := os.Remove(failB); err != nil {
					t.Fatal(err)
				}
			}
			resp, err := f.ask(verify.Request{Kind: verify.KindTest, Rerun: true})
			if err != nil || resp.Passed != c.passes {
				t.Fatalf("rerun = %+v, err = %v, want passed %v", resp, err, c.passes)
			}
			if got := verifiedChainOn(f.r.runnerVerifyRecords(), head, base) != nil; got != c.counts {
				t.Fatalf("the rerun verifies the commit: %v, want %v", got, c.counts)
			}
		})
	}
}
