package gcloudexec

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/testutil"
)

func TestMain(m *testing.M) {
	cleanup, err := testutil.PrepareFakeCommands()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	cleanup()
	os.Exit(code)
}

func TestGcloudCommandIsDetached(t *testing.T) {
	t.Setenv("CLOUDSDK_CORE_DISABLE_PROMPTS", "0")
	cmd, ctx, cancel := command(context.Background(), "auth", "print-identity-token")
	defer cancel()
	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Error("the child is not in a session of its own: it can reach the terminal")
	}
	if cmd.Stdin != nil {
		t.Error("the child is given a stdin")
	}
	if cmd.WaitDelay <= 0 {
		t.Error("no WaitDelay")
	}
	for _, want := range []string{"CLOUDSDK_CORE_DISABLE_PROMPTS=1", "CLOUDSDK_CORE_SHOULD_PROMPT_TO_ENABLE_API=false"} {
		// The last setting of a name wins.
		name, _, _ := strings.Cut(want, "=")
		last := ""
		for _, e := range cmd.Env {
			if strings.HasPrefix(e, name+"=") {
				last = e
			}
		}
		if last != want {
			t.Errorf("the child has %q, want %q", last, want)
		}
	}
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > timeout {
		t.Errorf("deadline %v (set %v), want one within %v", deadline, ok, timeout)
	}

	own, stop := context.WithTimeout(context.Background(), time.Hour)
	defer stop()
	_, ctx, cancel2 := command(own)
	defer cancel2()
	if ctx != own {
		t.Error("a caller's own deadline was replaced")
	}
}

func TestGcloudReauthIsErrReauth(t *testing.T) {
	for name, words := range map[string]string{
		"reauth": "ERROR: (gcloud.auth.print-identity-token) There was a problem refreshing your current auth tokens: Reauthentication failed. cannot prompt during non-interactive execution.",
		"grant":  "ERROR: (gcloud.auth.print-identity-token) There was a problem refreshing your current auth tokens: ('invalid_grant: Token has been expired or revoked.')",
	} {
		t.Run(name, func(t *testing.T) {
			testutil.FakeCommand(t, Bin, "cat >&2 <<'END'\n"+words+"\nPlease run:\n  $ gcloud auth login\nEND\nexit 1\n")
			out, line, err := Run(context.Background(), "auth", "print-identity-token")
			if !errors.Is(err, ErrReauth) {
				t.Fatalf("err = %v, want ErrReauth", err)
			}
			if len(out) != 0 || line != "" || err != ErrReauth {
				t.Errorf("gcloud's words reached the caller: %q %q %v", out, line, err)
			}
		})
	}
}

func TestGcloudRunAnswersAndOtherFailures(t *testing.T) {
	testutil.FakeCommand(t, Bin, "if [ \"$1\" = ok ]; then echo answer; else echo 'ERROR: denied' >&2; echo more >&2; exit 2; fi\n")
	if out, line, err := Run(context.Background(), "ok"); err != nil || line != "" || string(out) != "answer\n" {
		t.Errorf("Run(ok) = %q %q %v", out, line, err)
	}
	if _, line, err := Run(context.Background(), "no"); err == nil || errors.Is(err, ErrReauth) || line != "ERROR: denied" {
		t.Errorf("Run(no) = %q %v", line, err)
	}
}

// The file gcloud's answer passes through neither stores nor logs it.
func TestGcloudExecStoresNoOutput(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "gcloudexec.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	for _, im := range file.Imports {
		if path, _ := strconv.Unquote(im.Path.Value); path == "os" || path == "io/ioutil" || path == "log" || path == "log/slog" {
			t.Errorf("gcloudexec.go imports %q", path)
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if name := sel.Sel.Name; strings.HasPrefix(name, "Print") || strings.HasPrefix(name, "Fprint") || name == "WriteFile" {
				t.Errorf("%s: gcloudexec.go uses %s", fset.Position(sel.Pos()), name)
			}
		}
		return true
	})
}
