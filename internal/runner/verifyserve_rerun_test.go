package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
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

// TestServedRerunOfAnUnfinishedTest: the pass is quick feedback that says it
// does not count, and the next test of the commit runs whole.
func TestServedRerunOfAnUnfinishedTest(t *testing.T) {
	fail := filepath.Join(t.TempDir(), "a")
	shard := reportingShard("a", fail, false)
	shard.RerunFailed = &config.RerunFailed{Command: shard.Run[0] + "; :", Each: "{id}"}
	shard.Run = append(shard.Run, "true")
	f := newServed(t, "true", shard)
	if err := os.WriteFile(filepath.Join(f.repo, ".git", "info", "exclude"), []byte("build/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(testutil.Git(t, f.repo, "rev-parse", "HEAD"))
	f.r.verifySettings.BaseSHA = head
	if err := os.WriteFile(fail, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if resp, err := f.ask(verify.Request{Kind: verify.KindTest, Final: true}); err != nil || resp.Passed {
		t.Fatalf("first verify = %+v, err = %v, want a failure", resp, err)
	}
	if err := os.Remove(fail); err != nil {
		t.Fatal(err)
	}
	resp, err := f.ask(verify.Request{Kind: verify.KindTest, Rerun: true})
	if err != nil || !resp.Passed || !strings.Contains(resp.Summary, "does not count for the commit") {
		t.Fatalf("rerun = %+v, err = %v, want a pass that says it does not count", resp, err)
	}
	if verifiedChainOn(f.r.runnerVerifyRecords(), head, head) != nil {
		t.Fatal("the rerun verifies the commit")
	}
	if resp, err = f.ask(verify.Request{Kind: verify.KindTest, Final: true}); err != nil || !resp.Passed {
		t.Fatalf("second verify = %+v, err = %v", resp, err)
	}
	if n := len(f.r.runnerVerifyRecords()); n != 3 || verifiedChainOn(f.r.runnerVerifyRecords(), head, head) == nil {
		t.Fatalf("%d records, want a third, whole test that verifies the commit", n)
	}
}

// TestAnUnfinishedLastVerifyWithNoTimeLeft: no rerun by name stands in for the
// whole selection once the time is spent.
func TestAnUnfinishedLastVerifyWithNoTimeLeft(t *testing.T) {
	for _, spent := range []bool{false, true} {
		ran := filepath.Join(t.TempDir(), "ran")
		f := newServed(t, "[ -f '"+ran+"' ] || { : > '"+ran+"'; exit 1; }")
		f.r.verifySettings.TestLines = 2
		f.r.wf.Commands.RerunFailed = &config.RerunFailed{Command: "true", Each: "{id}"}
		f.r.verifySettings.RerunFailed = f.r.wf.Commands.RerunFailed
		f.r.budget.Now = func() time.Time {
			if _, err := os.Stat(ran); err == nil && spent {
				return time.Now().Add(2 * time.Hour)
			}
			return time.Now()
		}
		head := strings.TrimSpace(testutil.Git(t, f.repo, "rev-parse", "HEAD"))
		f.r.verifySettings.BaseSHA = head
		f.r.finalVerify(t.Context())
		want := 2
		if spent {
			want = 1
		}
		records := f.r.runnerVerifyRecords()
		if len(records) != want || (verifiedChainOn(records, head, head) != nil) == spent {
			t.Errorf("time spent %v: records = %+v, want %d", spent, records, want)
		}
	}
}
