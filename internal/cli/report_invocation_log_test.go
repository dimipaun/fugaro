package cli

//fugaro:labels report

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/report"
)

// runLogged is main.go's sequence: the log opened before the command, Finish
// after it, the exit code from Finish.
func runLogged(t *testing.T, stdin string, args ...string) (out, errOut string, code int) {
	t.Helper()
	t.Cleanup(func() { activeInvocationSink.Store(nil) })
	root := NewRootCmd()
	var o, e bytes.Buffer
	root.SetOut(&o)
	root.SetErr(&e)
	if stdin != "" {
		root.SetIn(strings.NewReader(stdin))
	}
	a := NormalizeArgs(args)
	root.SetArgs(a)
	il := OpenInvocationLog(root, a)
	cmd, err := root.ExecuteContextC(context.Background())
	code = il.Finish(cmd, err)
	return o.String(), e.String(), code
}

// logFiles is every log in the state directory, by file name.
func logFiles(t *testing.T) map[string]string {
	t.Helper()
	entries, _ := os.ReadDir(logDir(t))
	got := map[string]string{}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(logDir(t), e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		got[e.Name()] = string(b)
	}
	return got
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	return lines[len(lines)-1]
}

func TestPolicyPublishWritesALog(t *testing.T) {
	isolateState(t)
	_, _, code := runLogged(t, "", "project", "policy", "publish")
	_, body := onlyLog(t, "project-policy-publish")
	if code == 0 || lastLine(body) != report.ExitLine(code) {
		t.Errorf("code %d, log:\n%s", code, body)
	}
}

func TestAReadWritesALogWithHeaderAndExit(t *testing.T) {
	isolateState(t)
	dir := t.TempDir()
	t.Chdir(dir)
	out, _, code := runLogged(t, "", "version")
	if code != 0 || out != "dev\n" {
		t.Fatalf("code %d, out %q", code, out)
	}
	_, body := onlyLog(t, "version")
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	if len(lines) != 6 || lines[0] != "# fugaro dev" || lines[1] != "# argv: version" || !strings.HasPrefix(lines[2], "# cwd: ") ||
		lines[3] != "# project: -" || lines[4] != "dev" || lines[5] != "# exit 0" {
		t.Errorf("the log is:\n%s", body)
	}
}

func TestAnArgsRefusalWritesALogWithExitOne(t *testing.T) {
	isolateState(t)
	_, _, code := runLogged(t, "", "version", "extra")
	_, body := onlyLog(t, "version")
	if code != 1 || lastLine(body) != "# exit 1" || !strings.Contains(body, "fugaro: ") {
		t.Errorf("code %d, log:\n%s", code, body)
	}
}

func TestNoLogSetCommandWritesNoLog(t *testing.T) {
	isolateState(t)
	for path := range noLogCommands {
		root := NewRootCmd()
		if il := OpenInvocationLog(root, strings.Fields(path)); il != nil {
			t.Errorf("`fugaro %s` opened a log", path)
		}
	}
	if n := len(logFiles(t)); n != 0 {
		t.Errorf("%d log(s) on disk", n)
	}
	// Not in the set: `runs watch` is a one-shot print.
	root := NewRootCmd()
	il := OpenInvocationLog(root, []string{"runs", "watch"})
	if il == nil {
		t.Error("`runs watch` opened no log")
	}
	il.Finish(root, nil)
}

func TestTheRootAndAnUnknownCommandWriteNoLogAndSayNothing(t *testing.T) {
	isolateState(t)
	printed := captureStderr(t, func() {
		for _, args := range [][]string{nil, {"bogus"}, {"--help"}} {
			if il := OpenInvocationLog(NewRootCmd(), args); il != nil {
				t.Errorf("%v opened a log", args)
			}
		}
	})
	if printed != "" || len(logFiles(t)) != 0 {
		t.Errorf("stderr %q, logs %v", printed, logFiles(t))
	}
}

func TestNoLogFlagDiscardsTheLog(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"logs", "-f", "abc"}, 0},
		{[]string{"logs", "--follow", "abc"}, 0},
		{[]string{"runs", "ls", "--watch"}, 0},
		{[]string{"logs", "--follow=false", "abc"}, 1},
		{[]string{"runs", "ls"}, 1},
	} {
		isolateState(t)
		runLogged(t, "", tc.args...)
		if n := len(logFiles(t)); n != tc.want {
			t.Errorf("%v left %d log(s), want %d", tc.args, n, tc.want)
		}
	}
}

func TestAReporterRunEndsWithItsOwnLogAlone(t *testing.T) {
	newCloudFixture(t)
	_, _, code := runLogged(t, "", "run", "--repo", "acme/app", "--run-id", "20260927-100000-abcd", "Add a feature")
	if code != 0 {
		t.Fatalf("code %d", code)
	}
	_, body := onlyLog(t, "run")
	if strings.Contains(body, "# argv:") || len(logFiles(t)) != 1 {
		t.Errorf("the reporter's log is not alone:\n%s", body)
	}
}

func TestAChainDoorThatAppliesEndsWithItsOwnLogAlone(t *testing.T) {
	modelsChainFixture(t)
	if out, errOut, err := execute(t, "project", "policy", "publish"); err != nil {
		t.Fatalf("project policy publish: %v\n%s", err, chainPrinted(out, errOut))
	}
	if _, _, code := runLogged(t, "", "models", "add", modelsChainID, "--price-in", "1", "--price-out", "2"); code != 0 {
		t.Fatalf("code %d", code)
	}
	_, body := onlyLog(t, "models-add")
	if strings.Contains(body, "# argv:") || len(logFiles(t)) != 1 {
		t.Errorf("the door's log is not alone:\n%s", body)
	}
}

func TestARefusedReporterCommandIsInTheRootLog(t *testing.T) {
	isolateState(t)
	_, _, code := runLogged(t, "", "budget", "set")
	_, body := onlyLog(t, "budget-set")
	if code != 1 || !strings.HasPrefix(body, "# fugaro ") || lastLine(body) != "# exit 1" {
		t.Errorf("code %d, log:\n%s", code, body)
	}
}

func TestNoLogOnAJobPlatform(t *testing.T) {
	isolateState(t)
	t.Setenv("CLOUD_RUN_JOB", "j")
	t.Setenv("CLOUD_RUN_EXECUTION", "e")
	runLogged(t, "", "version")
	if n := len(logFiles(t)); n != 0 {
		t.Errorf("%d log(s) on a job platform", n)
	}
}

func TestHeaderProjectReadRemembersNoCheckout(t *testing.T) {
	dir := checkoutsFixture(t)
	co := checkoutsAt(t, filepath.Join(dir, "src", "app"), checkoutsYAML, "https://github.com/acme/app.git")
	t.Chdir(co)
	root := NewRootCmd()
	il := OpenInvocationLog(root, []string{"version"})
	il.Finish(root, nil)
	_, body := onlyLog(t, "version")
	if !strings.Contains(body, "\n# project: aurora\n") && !strings.Contains(body, "\n# project: -\n") {
		t.Errorf("no project line:\n%s", body)
	}
	for _, p := range []string{"checkouts.json", "checkouts.yaml"} {
		if _, err := os.Stat(filepath.Join(filepath.Dir(logDir(t)), p)); err == nil {
			t.Errorf("the header's read remembered the checkout (%s)", p)
		}
	}
}

func TestTokenInArgvIsRedacted(t *testing.T) {
	isolateState(t)
	tok := "ghp_" + strings.Repeat("a1B2", 9)
	key := "KEYVALUE" + strings.Repeat("z", 8)
	env := "ENVVALUE" + strings.Repeat("q", 8)
	runLogged(t, "", "workspace", "add", "w", "--assertion-key", key, "--token", tok, "--env", "A="+env, "--secret="+key)
	for name, body := range logFiles(t) {
		for _, leak := range []string{tok, key, env} {
			if strings.Contains(body, leak) {
				t.Errorf("%s holds %q:\n%s", name, leak, body)
			}
		}
		if !strings.Contains(body, "--assertion-key <redacted>") {
			t.Errorf("the argv line does not show the placeholder:\n%s", body)
		}
	}
	if len(logFiles(t)) != 1 {
		t.Fatal("no log to check")
	}
}

func TestRedactArgvHidesTheWordsOfASecretSet(t *testing.T) {
	for _, argv := range [][]string{
		{"secrets", "set", "registry-username", "fkpass"},
		{"secrets", "set", "--json", "fkpass", "--project-wide", "fkpass"},
		{"--project", "aurora", "secrets", "shared", "set", "npm-token", "fkpass"},
		{"creds", "set", "npm-token", "--repo", "acme/app", "fkpass"},
	} {
		if got := strings.Join(redactArgv(argv), " "); strings.Contains(got, "fkpass") || !strings.Contains(got, " set ") {
			t.Errorf("redactArgv(%q) = %q", argv, got)
		}
	}
	if got := redactArgv([]string{"settings", "set", "max_parallel", "3"}); !slices.Contains(got, "max_parallel") {
		t.Errorf("a setting's own words are hidden: %q", got)
	}
}

func TestRedactArgv(t *testing.T) {
	got := redactArgv([]string{"workspace", "add", "--assertion-key=K1", "--token", "T1", "--env", "A=B", "--env=C=D", "a b", "x\n# exit 0", "", "a\x1bb"})
	want := []string{"workspace", "add", "--assertion-key=<redacted>", "--token", "<redacted>", "--env", "A=<redacted>", "--env=C=<redacted>", `"a b"`, `"x\n# exit 0"`, `""`, `"a\x1bb"`}
	if !slices.Equal(got, want) {
		t.Errorf("redactArgv = %q, want %q", got, want)
	}
}

// reviewedNotSecret are the string flags whose names look like a secret's and
// whose values are not one; a new such flag has to be decided here or in
// secretFlags.
var reviewedNotSecret = map[string]bool{
	"max-tokens": true, "used-tokens": true, "concurrency-per-token": true, "project-key": true,
	"auth": true, "key": true, "profile": true, "job-shape": true, "secrets": true,
	"answers-file": true, "task-file": true, "brief-file": true, "file": true, "env": true,
	"dockerfile": true, "credential": true,
}

func TestSecretValuedFlagsAreRedactedInArgv(t *testing.T) {
	looks := regexp.MustCompile(`(?i)token|secret|key|pass|cred|assert|auth|pem`)
	for path, c := range cliRefEveryCommand(cliRefRoot()) {
		c.Flags().VisitAll(func(f *pflag.Flag) {
			if f.Value.Type() == "bool" || !looks.MatchString(f.Name) || secretFlags[f.Name] || reviewedNotSecret[f.Name] {
				return
			}
			t.Errorf("`%s --%s` takes a value and looks like a secret: add it to secretFlags, or to reviewedNotSecret if it is not one", path, f.Name)
		})
	}
	for name := range secretFlags {
		found := false
		for _, c := range cliRefEveryCommand(cliRefRoot()) {
			if f := c.Flags().Lookup(name); f != nil {
				found = true
				if f.Shorthand != "" {
					t.Errorf("--%s has a shorthand, which redactArgv does not read", name)
				}
			}
		}
		if !found {
			t.Errorf("secretFlags names --%s, which no command has", name)
		}
	}
}

func TestAValueReadFromStdinNeverReachesTheLog(t *testing.T) {
	isolateState(t)
	intakeFixture(t)
	seen := fakeIntakeCalls(t, intakeAnswerFor(intake.ScopeUser))
	_, errOut, code := runLogged(t, intakeTestValue+"\n", "accounts", "pool", "contribute", "--to", "team", "--member", "alice")
	// The command got past the read: the intake received the value.
	if code != 0 || len(*seen) != 1 || (*seen)[0].Call.Body.(intake.CreateRequest).Value != base64.StdEncoding.EncodeToString([]byte(intakeTestValue)) {
		t.Fatalf("the command did not read its value (code %d, %d calls):\n%s", code, len(*seen), errOut)
	}
	logs := logFiles(t)
	if len(logs) != 1 {
		t.Fatalf("want the one root log, got %v", logs)
	}
	for name, text := range logs {
		if strings.Contains(text, intakeTestValue) {
			t.Errorf("%s holds the stdin value:\n%s", name, text)
		}
	}
}

func TestEveryHiddenCommandRunnableOrNotIsInTheNoLogSet(t *testing.T) {
	n := 0
	for p, c := range cliRefEveryCommand(cliRefRoot()) {
		if !c.Hidden {
			continue
		}
		n++
		if _, no := noLogCommands[strings.TrimPrefix(p, "fugaro ")]; !no {
			t.Errorf("hidden `%s` is not in noLogCommands: a bare call logs its help", p)
		}
	}
	if n < 12 {
		t.Errorf("the walk found %d hidden commands", n)
	}
}

func TestAProjectReadThatHangsCostsTheProjectLineOnly(t *testing.T) {
	isolateState(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := headerProjectTimeout
	headerProjectTimeout = 200 * time.Millisecond
	t.Cleanup(func() { headerProjectTimeout = old })
	start := time.Now()
	_, _, code := runLogged(t, "", "version")
	if d := time.Since(start); code != 0 || d > 10*time.Second {
		t.Errorf("code %d after %s", code, d)
	}
	if _, body := onlyLog(t, "version"); !strings.Contains(body, "\n# project: -\n") {
		t.Errorf("the header is:\n%s", body)
	}
}

// demoRoot is a root whose one command writes a partial line to each stream
// and fails, so Finish's order is what is read.
func demoRoot() *cobra.Command {
	root := &cobra.Command{Use: "fugaro", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(&cobra.Command{Use: "demo", RunE: func(c *cobra.Command, _ []string) error {
		c.Print("out-partial")
		c.PrintErr("err-line\n")
		return userErr("boom")
	}})
	return root
}

func TestFinishWritesExitLastAfterTheNag(t *testing.T) {
	isolateState(t)
	t.Cleanup(func() { activeInvocationSink.Store(nil) })
	root := demoRoot()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"demo"})
	il := OpenInvocationLog(root, []string{"demo"})
	cmd, err := root.ExecuteContextC(context.Background())
	if code := il.Finish(cmd, err); code != 1 {
		t.Fatalf("code %d", code)
	}
	_, body := onlyLog(t, "demo")
	i, j := strings.Index(body, "out-partial\n"), strings.Index(body, "err-line\n")
	k, e := strings.Index(body, "fugaro: boom\n"), strings.Index(body, "# exit 1\n")
	if i < 0 || j < 0 || k < 0 || e < 0 || e < max(i, j, k) || !strings.HasSuffix(body, "# exit 1\n") {
		t.Errorf("the exit line is not last, on a line of its own:\n%s", body)
	}
}

func TestDiscardAfterFinishKeepsTheFile(t *testing.T) {
	isolateState(t)
	root := demoRoot()
	il := OpenInvocationLog(root, []string{"demo"})
	il.Finish(root, nil)
	discardInvocationLog()
	onlyLog(t, "demo")
}

func TestLogFailureNeverChangesTheExitCode(t *testing.T) {
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", filepath.Join(blocked, "state"))
	var out string
	var code int
	printed := captureStderr(t, func() { out, _, code = runLogged(t, "", "version") })
	if code != 0 || out != "dev\n" {
		t.Errorf("code %d, out %q", code, out)
	}
	if strings.Count(printed, "\n") != 1 || !strings.Contains(printed, "no command log kept") {
		t.Errorf("stderr is %q, want one short line", printed)
	}
	if _, _, code := runLogged(t, "", "version", "extra"); code != 1 {
		t.Errorf("a failing command exits %d with no log, want 1", code)
	}
}

func TestLogNamesAreTheCommandPathWithDashes(t *testing.T) {
	isolateState(t)
	for _, tc := range []struct {
		args []string
		name string
	}{
		{[]string{"plan", "status"}, "plan-status"},
		{[]string{"runs", "ls"}, "runs-ls"},
	} {
		root := NewRootCmd()
		il := OpenInvocationLog(root, tc.args)
		if il == nil {
			t.Fatalf("%v opened no log", tc.args)
		}
		il.Finish(root, nil)
		onlyLog(t, tc.name)
		if !consoleReadLog("plan-status") {
			t.Error("T5's reader no longer names plan-status the way the writer files it")
		}
	}
}

func TestBaseURLUserinfoNeverReachesTheLogArgv(t *testing.T) {
	for _, args := range [][]string{
		{"--base-url", "see fkuser:fakepass@h and https://fkuser2:fakepass2@example.com/x"},
		{"--base-url=u0x:pa://fakepass@h/x"},
		{"--base-url", "fkuser://fakepass@example.com"},
	} {
		isolateState(t)
		modelsWriteHome(t)
		runLogged(t, "", append([]string{"models", "provider", "set", "openrouter"}, args...)...)
		if len(logFiles(t)) != 1 {
			t.Fatalf("%v: no log to check", args)
		}
		for name, body := range logFiles(t) {
			for _, leak := range []string{"fakepass", "fkuser", "u0x"} {
				if strings.Contains(body, leak) {
					t.Errorf("%v: %s holds %q:\n%s", args, name, leak, body)
				}
			}
		}
	}
}

func TestEveryURLFlagIsAFlagSomeCommandHas(t *testing.T) {
	for name := range urlFlags {
		found := false
		for _, c := range cliRefEveryCommand(cliRefRoot()) {
			found = found || c.Flags().Lookup(name) != nil
		}
		if !found {
			t.Errorf("urlFlags names --%s, which no command has", name)
		}
	}
}
