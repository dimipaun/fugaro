package cli

//fugaro:labels report,troubleshoot

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dimipaun/fugaro/internal/cmdlog"
	"github.com/dimipaun/fugaro/internal/report"
)

func TestTroubleshootTakesAFailedRead(t *testing.T) {
	isolateState(t)
	t.Chdir(t.TempDir())
	_, _, code := runLogged(t, "", "runs", "show", "no-such-run")
	if code != 1 {
		t.Fatalf("code %d, want a failed read", code)
	}
	path, body := onlyLog(t, "runs-show")
	if lastLine(body) != report.ExitLine(1) {
		t.Fatalf("log does not end with the exit line:\n%s", body)
	}
	id, err := cmdlog.Latest(os.Getenv, true)
	if err != nil || filepath.Base(path) != id.String()+".log" {
		t.Errorf("Latest = %v, %v; want %s", id, err, filepath.Base(path))
	}
}
