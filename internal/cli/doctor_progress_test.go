package cli

//fugaro:labels doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func asTerminal(t *testing.T, is bool) {
	t.Helper()
	old := writerIsTerminal
	writerIsTerminal = func(io.Writer) bool { return is }
	t.Cleanup(func() { writerIsTerminal = old })
}

func TestDoctorProgressOnlyOnATerminal(t *testing.T) {
	newDoctorRig(t)

	asTerminal(t, true)
	_, errOut, _ := execute(t, "doctor", "--dir", t.TempDir())
	if !strings.Contains(errOut, " 0/") {
		t.Fatalf("no frame before the first check finished: %q", errOut)
	}
	if !strings.Contains(errOut, "Reading ") || !strings.Contains(errOut, "/") {
		t.Fatalf("a terminal run drew no progress: %q", errOut)
	}
	if !strings.HasSuffix(errOut, "\r\x1b[K") {
		t.Fatalf("the progress line was left on screen: %q", errOut)
	}

	out, errOut, _ := execute(t, "doctor", "--json", "--dir", t.TempDir())
	if strings.ContainsAny(errOut, "\r\x1b") || strings.Contains(errOut, "Reading ") {
		t.Fatalf("--json drew on stderr: %q", errOut)
	}
	var o doctorOutput
	if err := json.Unmarshal([]byte(out), &o); err != nil {
		t.Fatalf("--json stdout is not clean: %v", err)
	}

	asTerminal(t, false)
	out, errOut, _ = execute(t, "doctor", "--dir", t.TempDir())
	if strings.ContainsAny(errOut+out, "\r\x1b") || strings.Contains(errOut, "Reading ") {
		t.Fatalf("a pipe got a frame: stderr %q stdout %q", errOut, out)
	}
}

func TestTroubleshootDoctorCaptureHasNoProgress(t *testing.T) {
	newDoctorRig(t)
	out, err := troubleshootDoctor(context.Background(), cloudOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.ContainsAny(out, "\r\x1b") || bytes.Contains(out, []byte("Reading ")) {
		t.Fatalf("the evidence capture holds a progress frame: %q", out)
	}
}

func TestDoctorProgressStaysOffTheInvocationLog(t *testing.T) {
	newDoctorRig(t)
	isolateState(t)
	asTerminal(t, true)
	_, errOut, _ := runLogged(t, "", "doctor", "--dir", t.TempDir())
	if !strings.Contains(errOut, "Reading ") {
		t.Fatalf("the terminal got no progress: %q", errOut)
	}
	_, body := onlyLog(t, "doctor")
	if strings.Contains(body, "Reading ") || strings.ContainsAny(body, "\r\x1b") {
		t.Fatalf("the log holds a frame or a terminal code:\n%q", body)
	}
}

// The log's own redraw rule hides a frame followed by more text, so the tee's
// sink itself must get no byte of progress.
func TestDoctorProgressBypassesTheTee(t *testing.T) {
	asTerminal(t, true)
	var screen, sink strings.Builder
	p := newDoctorProgress(newTermTee(&screen, &sink), false)
	p.begin([]string{"Installation", "Credentials"})
	p.finish(0)
	p.clear()
	if !strings.Contains(screen.String(), "Reading ") {
		t.Fatalf("the screen got no frame: %q", screen.String())
	}
	if sink.Len() != 0 {
		t.Fatalf("the tee's sink got progress: %q", sink.String())
	}
}
