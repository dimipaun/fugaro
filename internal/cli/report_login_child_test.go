package cli

//fugaro:labels report,accounts

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

func TestClaudeLoginChildGetsTheFileNotTheTee(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\nif [ -t 1 ]; then echo ISTTY; fi\necho childtoken\necho childerr >&2\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	master, slave, err := pty.Open()
	if err != nil {
		t.Skip("no pty:", err)
	}
	defer master.Close()
	defer slave.Close()

	var sink bytes.Buffer
	tee := newTermTee(slave, &sink)
	if err := runClaudeLoginBinary(bin, strings.NewReader(""), tee, tee); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sink.String(), "childtoken") || strings.Contains(sink.String(), "childerr") {
		t.Fatalf("login output reached the log: %q", sink.String())
	}
	got := make(chan string, 1)
	go func() {
		b := make([]byte, 4096)
		var all []byte
		for !strings.Contains(string(all), "childtoken") {
			n, err := master.Read(b)
			all = append(all, b[:n]...)
			if err != nil && err != io.EOF {
				break
			}
		}
		got <- string(all)
	}()
	select {
	case s := <-got:
		if !strings.Contains(s, "ISTTY") {
			t.Fatalf("child did not see a terminal: %q", s)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no child output on the terminal")
	}
}
