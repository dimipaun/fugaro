package cli

//fugaro:labels report,workspace

import (
	"strings"
	"testing"
)

var urlLeakWords = []string{"fkuser", "fakepass", "fktoken"}

// urlLeakCheck fails the test when a fake user, password or token is in the
// terminal's output or in any log the invocation left.
func urlLeakCheck(t *testing.T, what, out, errOut string) {
	t.Helper()
	for _, leak := range urlLeakWords {
		if strings.Contains(out+errOut, leak) {
			t.Errorf("%s: the terminal shows %q:\n%s%s", what, leak, out, errOut)
		}
		for name, body := range logFiles(t) {
			if strings.Contains(body, leak) {
				t.Errorf("%s: %s holds %q:\n%s", what, name, leak, body)
			}
		}
	}
}

// TestURLUserinfoNeverReachesTheTerminalOrTheLog runs each command as main
// does, at a terminal and in a coding agent's session, and reads the screen
// and the log back: a user, password or token typed into a URL is never there.
func TestURLUserinfoNeverReachesTheTerminalOrTheLog(t *testing.T) {
	cases := map[string][]string{
		"issuer":                    workspaceAddArgsNoYes("--issuer", "https://fkuser:fakepass@securetoken.google.com/project-ws"),
		"service address token":     workspaceAddArgs("--service-address", "https://fktoken@workspace.example.com"),
		"service address= form":     workspaceAddArgs("--service-address=https://fkuser:fakepass@workspace.example.com"),
		"service address no scheme": workspaceAddArgs("--service-address", "fktoken@workspace.example.com"),
		"one-dash flag typo":        {"models", "provider", "set", "openrouter", "-base-url=https://fkuser:fakepass@example.com/v1"},
		"positional url":            {"models", "provider", "set", "openrouter", "https://fkuser:fakepass@example.com/v1"},
		"unknown flag url value":    {"models", "provider", "set", "openrouter", "--repo=https://fktoken@example.com/o/r"},
		"base-url query":            {"models", "provider", "set", "openrouter", "--base-url", "https://example.com/v1?key=fktoken"},
		"base-url= fragment":        {"models", "provider", "set", "openrouter", "--base-url=https://example.com/v1#fktoken"},
		"spaced base-url":           {"models", "provider", "set", "openrouter", "--base-url", "https://fkuser:fakepass ss@example.com/v1"},
		"scheme-less positional":    {"models", "provider", "set", "openrouter", "fkuser:fakepass@example.com/v1"},
		"one-dash query typo":       {"models", "provider", "set", "openrouter", "-base-url=https://example.com/v1?key=fktoken"},
	}
	for _, marker := range []string{"", "1"} {
		for name, args := range cases {
			isolateState(t)
			workspaceWriteHome(t)
			t.Setenv("CLAUDECODE", marker)
			out, errOut, code := runLogged(t, "", args...)
			if code == 0 {
				t.Errorf("%s (CLAUDECODE=%q): want a refusal\n%s%s", name, marker, out, errOut)
			}
			if len(logFiles(t)) == 0 {
				t.Fatalf("%s: no log to check", name)
			}
			urlLeakCheck(t, name+" CLAUDECODE="+marker, out, errOut)
		}
	}
}

// TestWorkspaceSentencesNeverPrintTheUserinfo holds the What lines and the
// hand-off commands to the same rule for a value that reached them unchecked.
func TestWorkspaceSentencesNeverPrintTheUserinfo(t *testing.T) {
	add := &workspaceAddOptions{firebaseProject: "project-ws", issuer: "https://fkuser:fakepass@securetoken.google.com/project-ws",
		serviceAccount: "sa@project-ws.iam.gserviceaccount.com", serviceAddress: "https://fktoken@workspace.example.com"}
	member := &workspaceMemberAddOptions{firebaseProject: "aurora-fb", fp: "aurora", exchangeURL: "https://fkuser:fakepass@exchange.example.com/v1"}
	for name, s := range map[string]string{
		"add what":            workspaceAddWhat("aurora", "workspace-alpha", add),
		"add command":         workspaceAddCommand("workspace-alpha", add),
		"member what":         workspaceMemberAddWhat("workspace-alpha", "aurora", member, false),
		"project add command": workspaceProjectAddCommand("workspace-alpha", "aurora", member),
	} {
		if !strings.Contains(s, "example.com") {
			t.Errorf("%s does not name the host: %s", name, s)
		}
		for _, leak := range urlLeakWords {
			if strings.Contains(s, leak) {
				t.Errorf("%s prints %q: %s", name, leak, s)
			}
		}
	}
}

// TestProjectAddExchangeURLUserinfoNeverPrinted is the add itself over its
// fakes: what it prints and the error it returns name the exchange's host only.
func TestProjectAddExchangeURLUserinfoNeverPrinted(t *testing.T) {
	workspaceOwnerHome(t)
	_, out, err := workspaceProjectAddRun(t, "--exchange-url", "https://fkuser:fakepass@exchange.example.com/v1")
	if err == nil {
		t.Fatalf("an exchange URL with userinfo was accepted:\n%s", out)
	}
	for _, leak := range urlLeakWords {
		if strings.Contains(out+err.Error(), leak) {
			t.Errorf("project add prints %q:\n%s\n%v", leak, out, err)
		}
	}
}

func TestRedactArgvURLs(t *testing.T) {
	got := redactArgv([]string{"exec", "--remote", "fkuser:fakepass@git.example.com/o/r", "--repo", "https://fktoken@example.com/o/r",
		"--remote=fktoken@example.com", "--service-account", "sa@x.iam.gserviceaccount.com", "git@github.com:o/r",
		"--base-url", "https://h/v1?key=fktoken", "--base-url=https://h/v1#fktoken", "-base-url=https://h?key=fktoken", "https://h/x?t=fktoken", "--base-url=u:p@h.example?key=fktoken",
		"fkuser:fakepass@h.example/x", "-base-url=fkuser:fakepass@h.example?key=fktoken", "fkuser:fakepass@h/x?next=https://y", "me@example.com", "u:p@h me@x", "u:p@h https://v@w"})
	want := []string{"exec", "--remote", "git.example.com/o/r", "--repo", "https://example.com/o/r",
		"--remote=example.com", "--service-account", "sa@x.iam.gserviceaccount.com", "git@github.com:o/r",
		"--base-url", "https://h/v1", "--base-url=https://h/v1", "-base-url=https://h", "https://h/x", "--base-url=h.example",
		"h.example/x", "-base-url=h.example", "h/x", "me@example.com", "x", `"h https://w"`}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("redactArgv = %q, want %q", got, want)
	}
}

func TestRedactArgvElementWithASpace(t *testing.T) {
	for _, in := range []string{"fkuser:pa ss@host", "fkuser:pa ss:x@host", "fkuser:pa ss@db.example.com", "user:pa ss@db.example.com", "--remote=fkuser:pa ss@host", "fkuser:pa ss:x@host/o/r", "fkuser:p@ss pa@host"} {
		got := strings.Join(redactArgv([]string{"exec", in}), " ")
		for _, leak := range []string{"fkuser", "pa", "ss:x"} {
			if strings.Contains(got, leak) {
				t.Errorf("redactArgv(%q) = %q, holds %q", in, got, leak)
			}
		}
	}
	const prose = "fix: mail bob@example.com"
	if got := redactArgv([]string{prose}); got[0] != `"`+prose+`"` {
		t.Errorf("redactArgv(%q) = %q", prose, got[0])
	}
}

func TestWorkspaceAddIssuerWithUserinfoSaysSo(t *testing.T) {
	workspaceWriteHome(t)
	_, _, err := execute(t, workspaceAddArgsNoYes("--issuer", "https://fkuser:fakepass@securetoken.google.com/project-ws")...)
	if err == nil || !strings.Contains(err.Error(), "--issuer carries userinfo") || strings.Contains(err.Error(), "fakepass") {
		t.Errorf("err = %v", err)
	}
}
