package gcloudexec

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/testutil"
)

func TestMain(m *testing.M) {
	cleanup, err := testutil.PrepareFakeCommands()
	if err != nil {
		panic(err)
	}
	code := m.Run()
	cleanup()
	os.Exit(code)
}

// The child never prompts and has no controlling terminal to prompt on.
func TestGcloudCommandIsDetached(t *testing.T) {
	t.Setenv("CLOUDSDK_CORE_DISABLE_PROMPTS", "0")
	cmd, ctx, cancel := command(context.Background(), "auth", "print-identity-token")
	defer cancel()

	if cmd.SysProcAttr == nil || !cmd.SysProcAttr.Setsid {
		t.Error("the child has no session of its own")
	}
	if cmd.Stdin != nil {
		t.Error("the child has a stdin")
	}
	if cmd.WaitDelay == 0 {
		t.Error("no WaitDelay")
	}
	// The last value of a repeated name wins, so ours must follow the operator's.
	env := cmd.Env
	for _, want := range []string{"CLOUDSDK_CORE_DISABLE_PROMPTS=1", "CLOUDSDK_CORE_SHOULD_PROMPT_TO_ENABLE_API=false"} {
		name, _, _ := strings.Cut(want, "=")
		last := ""
		for _, kv := range env {
			if strings.HasPrefix(kv, name+"=") {
				last = kv
			}
		}
		if last != want {
			t.Errorf("env: %q, want %q", last, want)
		}
	}
	if d, ok := ctx.Deadline(); !ok || time.Until(d) > deadline || time.Until(d) < deadline-time.Minute/2 {
		t.Errorf("deadline: %v %v, want about %v from now", d, ok, deadline)
	}

	want := time.Now().Add(time.Hour)
	parent, stop := context.WithDeadline(context.Background(), want)
	defer stop()
	_, ctx, cancel2 := command(parent)
	defer cancel2()
	if d, _ := ctx.Deadline(); !d.Equal(want) {
		t.Errorf("the caller's deadline was replaced: %v, want %v", d, want)
	}
}

// Vacuous where the test itself has no terminal, as in CI.
func TestGcloudChildHasNoTerminal(t *testing.T) {
	testutil.FakeCommand(t, "gcloud", "if (: </dev/tty) 2>/dev/null; then echo terminal; else echo none; fi\n")
	out, _, err := Run(context.Background(), "version")
	if err != nil || string(out) != "none\n" {
		t.Errorf("out %q, err %v: want none", out, err)
	}
}

func TestGcloudReauthIsErrReauth(t *testing.T) {
	const said = "ERROR: (gcloud.auth.print-identity-token) There was a problem refreshing your current auth tokens: Reauthentication failed. cannot prompt during non-interactive execution."
	testutil.FakeCommand(t, "gcloud", "echo '"+said+"' >&2\necho 'Please run: gcloud auth login' >&2\nexit 1\n")
	out, line, err := Run(context.Background(), "auth", "print-identity-token")
	if !errors.Is(err, ErrReauth) {
		t.Fatalf("err %v, want ErrReauth", err)
	}
	if len(out) != 0 || line != "" || err.Error() != ErrReauth.Error() {
		t.Errorf("gcloud's words came out: out %q, line %q, err %q", out, line, err)
	}
}

func TestGcloudOtherFailureKeepsItsFirstLine(t *testing.T) {
	testutil.FakeCommand(t, "gcloud", "echo >&2\necho ' ERROR: no such project ' >&2\necho more >&2\nexit 1\n")
	_, line, err := Run(context.Background(), "projects", "list")
	if err == nil || errors.Is(err, ErrReauth) || line != "ERROR: no such project" {
		t.Errorf("line %q, err %v", line, err)
	}
}

// The child's output passes through this package: it is neither logged, printed
// nor written anywhere.
func TestGcloudExecStoresNoOutput(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	files = slices.DeleteFunc(files, func(f string) bool { return strings.HasSuffix(f, "_test.go") })
	if len(files) == 0 {
		t.Fatal("no source files")
	}
	for _, name := range files {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, im := range file.Imports {
			switch path, _ := strconv.Unquote(im.Path.Value); path {
			case "os", "io/ioutil", "log", "log/slog":
				t.Errorf("%s imports %q", name, path)
			}
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && (strings.HasPrefix(sel.Sel.Name, "Print") || strings.HasPrefix(sel.Sel.Name, "Fprint")) {
					t.Errorf("%s calls %s", name, sel.Sel.Name)
				}
			}
			return true
		})
	}
}

// A revoked login never says "reauth".
func TestGcloudRevokedLoginIsErrReauth(t *testing.T) {
	testutil.FakeCommand(t, "gcloud", "echo \"ERROR: (gcloud.auth.print-identity-token) ('invalid_grant: Token has been expired or revoked.', {})\" >&2\necho 'Please run:' >&2\necho '  $ gcloud auth login' >&2\nexit 1\n")
	_, line, err := Run(context.Background(), "auth", "print-identity-token")
	if !errors.Is(err, ErrReauth) || line != "" {
		t.Errorf("line %q, err %v: want ErrReauth alone", line, err)
	}
}
