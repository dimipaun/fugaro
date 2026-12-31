package watch

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// fakeGH puts a fake gh first on PATH whose body is script (run after the
// argv log line). It returns the file every invocation appends its argv to, so
// a test can assert both what was run and that nothing was run at all. It
// writes no executable of its own: see testutil.FakeCommand for why.
func fakeGH(t *testing.T, script string) string {
	t.Helper()
	return testutil.FakeCommand(t, "gh", script)
}

// ghCalls is the argv of every fake gh invocation, in order.
func ghCalls(t *testing.T, calls string) []string {
	t.Helper()
	b, err := os.ReadFile(calls)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

// prStateTestTimeout is how long the tests below let one lookup take: a test
// about the ANSWER must never also be a test of how fast a loaded machine can
// fork a shell. The timeout has its own tests, which set a short one.
const prStateTestTimeout = 30 * time.Second

// gh resolves a bare `owner/repo` against its *default* host, and GH_HOST is
// what sets that default. ghEnv forwards it, so an operator whose gh is set up
// for an enterprise host keeps that setup, and the host is therefore written
// into the argv: a MERGED on the wrong GitHub must never answer for a
// github.com pull request.
func TestMergeNowAsksTheHostTheURLNames(t *testing.T) {
	calls := fakeGH(t, "echo OPEN\n")
	t.Setenv("GH_HOST", "github.example.com")
	p := NewPRState(PRStateOptions{Timeout: prStateTestTimeout})
	if merged, known := p.MergeNow(context.Background(), "https://github.com/acme/app/pull/3"); merged || !known {
		t.Fatalf("MergeNow = %v, %v, want open", merged, known)
	}
	want := "pr view 3 --repo github.com/acme/app --json state --jq .state"
	if got := ghCalls(t, calls); len(got) != 1 || got[0] != want {
		t.Fatalf("calls = %v, want %q", got, want)
	}
}

// gh that leaves a child holding the pipe behind it must not hold the lookup:
// killing gh alone is not enough, since cmd.Output then waits for the pipe to
// close, and the child here keeps it open for 30s. The whole group goes, so the
// state it printed is the state answered.
func TestMergeNowGHLeavingAChildBehindAnswers(t *testing.T) {
	fakeGH(t, "sleep 30 &\necho MERGED\n")
	p := NewPRState(PRStateOptions{Timeout: 2 * time.Second})
	start := time.Now()
	if merged, known := p.MergeNow(context.Background(), "https://github.com/acme/app/pull/8"); !merged || !known {
		t.Fatalf("MergeNow = %v, %v, want merged", merged, known)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("the lookup took %s: a child of gh held the pipe open past the timeout", took)
	}
}

// A gh that is not installed is looked for once, and a Bitbucket pull request,
// which gh has no part in, is still answered.
func TestMergeNowWithoutGHStillAsksBitbucket(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	p := NewPRState(PRStateOptions{Bitbucket: func(context.Context, string, string, int) (string, error) { return "merged", nil }})
	looks := 0
	look := p.lookPath
	p.lookPath = func(name string) (string, error) { looks++; return look(name) }
	for range 2 {
		if merged, known := p.MergeNow(context.Background(), "https://github.com/acme/app/pull/1"); merged || known {
			t.Fatalf("MergeNow = %v, %v, want no answer", merged, known)
		}
	}
	if looks != 1 {
		t.Fatalf("gh was looked for %d times, want once", looks)
	}
	if merged, known := p.MergeNow(context.Background(), bbURL); !merged || !known {
		t.Fatalf("Bitbucket = %v, %v, want merged", merged, known)
	}
}

func TestParseGHPRURL(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want bool
	}{
		{"https://github.com/acme/app/pull/1", true},
		{"https://github.com/dimipaun/fugaro/pull/438", true},
		{"https://github.com/a/b.c_d-e/pull/42", true},
		{"https://github.com/a/b/pull/0", false},
		{"https://github.com/a/b/pull/007", false},
		{"https://github.com/a/b/pull/1/", false},
		{"https://github.com/a/b/pull/1\n", false},
		{"https://github.com/a/b/pull/-1", false},
		{"https://github.com/a/b/pull/1.5", false},
		{"https://github.com/-a/b/pull/1", false},
		{"https://github.com/a/b/pull/1", true},
		{"https://github.com/a/.hidden/pull/1", false},
		{"HTTPS://github.com/a/b/pull/1", false},
		{"https://github.com/a/b/pull/1#fragment", false},
	} {
		got, ok := parseGHPRURL(tc.url)
		if ok != tc.want {
			t.Errorf("parseGHPRURL(%q) ok = %v, want %v", tc.url, ok, tc.want)
			continue
		}
		if ok && (got.owner == "" || got.repo == "" || got.number <= 0 || got.url != tc.url) {
			t.Errorf("parseGHPRURL(%q) = %+v", tc.url, got)
		}
	}
}

// The environment gh inherits is exactly the list in ghEnvKeep: what it needs
// to find its configuration, its credentials and its network, and nothing of
// the run's, the agent's or the operator's beyond that.
func TestGhEnvIsMinimal(t *testing.T) {
	env := map[string]string{
		"PATH": "/bin", "HOME": "/home/x", "GH_TOKEN": "t", "GITHUB_TOKEN": "g",
		"GH_CONFIG_DIR": "/home/x/.config/gh", "XDG_CONFIG_HOME": "/home/x/.config",
		"GH_HOST": "github.example.com", "GH_ENTERPRISE_TOKEN": "e",
		"SSL_CERT_FILE": "/etc/ssl/certs/ca.pem", "TERM": "xterm-256color",
		"HTTPS_PROXY": "http://p", "no_proxy": "localhost",
		"ANTHROPIC_API_KEY": "secret", "FUGARO_GIT_TOKEN": "secret", "CLAUDECODE": "1",
		"PS1": "x", "LD_PRELOAD": "/tmp/evil.so", "GIT_CONFIG_COUNT": "2",
	}
	got := ghEnv(func(k string) string { return env[k] })
	want := []string{
		"PATH=/bin", "HOME=/home/x", "GH_TOKEN=t", "GITHUB_TOKEN=g",
		"GH_CONFIG_DIR=/home/x/.config/gh", "XDG_CONFIG_HOME=/home/x/.config",
		"GH_HOST=github.example.com", "GH_ENTERPRISE_TOKEN=e",
		"SSL_CERT_FILE=/etc/ssl/certs/ca.pem", "TERM=xterm-256color",
		"HTTPS_PROXY=http://p", "no_proxy=localhost",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("env = %v, want %v", got, want)
	}
	for _, e := range got {
		if strings.Contains(e, "secret") || strings.HasPrefix(e, "LD_PRELOAD=") {
			t.Fatalf("gh inherited %q", e)
		}
	}
	// A gh of ours never inherits the whole environment, however little is set:
	// a nil Env means just that to both exec and procgroup.
	if got := ghEnv(func(string) string { return "" }); got == nil || len(got) != 0 {
		t.Fatalf("env = %#v, want an empty, non-nil one", got)
	}
}

const bbURL = "https://bitbucket.org/acme/app/pull-requests/7"

func TestMergeNowReadsBitbucket(t *testing.T) {
	for _, c := range []struct {
		state         string
		err           error
		merged, known bool
	}{
		{"merged", nil, true, true},
		{"closed", nil, false, true},
		{"open", nil, false, true},
		{"odd", nil, false, false},
		{"", errors.New("boom"), false, false},
	} {
		p := NewPRState(PRStateOptions{Bitbucket: func(_ context.Context, ws, repo string, n int) (string, error) {
			if ws != "acme" || repo != "app" || n != 7 {
				t.Errorf("asked %s/%s#%d", ws, repo, n)
			}
			return c.state, c.err
		}})
		if merged, known := p.MergeNow(context.Background(), bbURL); merged != c.merged || known != c.known {
			t.Errorf("%q, %v: MergeNow = %v, %v, want %v, %v", c.state, c.err, merged, known, c.merged, c.known)
		}
	}
}

func TestMergeNowRefusesALookalikeBitbucketURL(t *testing.T) {
	p := NewPRState(PRStateOptions{Bitbucket: func(context.Context, string, string, int) (string, error) {
		t.Error("a lookalike URL reached the lookup")
		return "merged", nil
	}})
	for _, u := range []string{bbURL + "/diffs", bbURL + "\n", bbURL + ";x", "http://bitbucket.org/acme/app/pull-requests/7",
		"https://bitbucket.org.evil.com/acme/app/pull-requests/7", "https://bitbucket.org/../app/pull-requests/7"} {
		if merged, known := p.MergeNow(context.Background(), u); merged || known {
			t.Errorf("MergeNow(%q) = %v, %v", u, merged, known)
		}
	}
	if merged, known := NewPRState(PRStateOptions{}).MergeNow(context.Background(), bbURL); merged || known {
		t.Error("a Bitbucket pull request was answered with no lookup")
	}
}

func TestPRNumberOfReadsBitbucket(t *testing.T) {
	for url, want := range map[string]int{bbURL: 7, "https://github.com/acme/app/pull/3": 3, bbURL + "x": 0} {
		if got := prNumberOf(url); got != want {
			t.Errorf("prNumberOf(%q) = %d, want %d", url, got, want)
		}
	}
}
