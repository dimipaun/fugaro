package cli

//fugaro:labels update

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

// detailSink is a run's log as these tests hand it to one: a buffer with no
// file behind it, which is all report.Sink asks for.
type detailSink struct{ *bytes.Buffer }

func (detailSink) Path() string { return "" }
func (detailSink) Close() error { return nil }

// TestUpdateConfigWriteIsOneLineAndNoBackupLine: a run that writes the local
// config says so in one line — one per repository — and prints no "backed up"
// line and no YAML: those are the log's and --json's. A write that changes
// nothing prints no write line at all.
//
// The same write is what `fugaro update` makes once per repository it onboards,
// so three of them are three lines and never the two-per-write pair the owner's
// run showed.
func TestUpdateConfigWriteIsOneLineAndNoBackupLine(t *testing.T) {
	lc := parseLocalConfig(t, `version: 1
name: aurora
gcp_project: proj-1234
region: us-east5
runs_bucket: fugaro-runs-proj-1234
`)
	isolateProjects(t, t.TempDir())
	t.Chdir(t.TempDir())
	var out bytes.Buffer
	cmd := newSetupCmd()
	cmd.SetOut(&out)
	r := newInitRun(cmd, &initOptions{yes: true, cloud: cloudOptions{stderr: discard}})
	log := detailSink{&bytes.Buffer{}}
	r.repoDoor, r.repLog = true, log
	path := filepath.Join(t.TempDir(), "config.yaml")

	if err := r.writeLocalConfig(lc, path, nil, true); err != nil {
		t.Fatal(err)
	}
	first := out.String()
	if n := strings.Count(first, "wrote "+path); n != 1 {
		t.Errorf("the write printed %d write lines, want one:\n%s", n, first)
	}
	for _, unwanted := range []string{"backed up", "changes:"} {
		if strings.Contains(first, unwanted) {
			t.Errorf("the terminal carries %q, which is the log's:\n%s", unwanted, first)
		}
	}

	// A second write of a file that changed: one line, still no backup line on
	// the terminal and the account of it in the log.
	out.Reset()
	log.Reset()
	next := *lc
	next.Name = "aurora-two"
	if err := r.writeLocalConfig(&next, path, readFile(t, path), true); err != nil {
		t.Fatal(err)
	}
	second := out.String()
	if n := strings.Count(second, "wrote "+path); n != 1 {
		t.Errorf("the changed write printed %d write lines, want one:\n%s", n, second)
	}
	for _, unwanted := range []string{"backed up", "changes:"} {
		if strings.Contains(second, unwanted) {
			t.Errorf("the terminal carries %q, which is the log's:\n%s", unwanted, second)
		}
	}
	for _, want := range []string{"changes:", "backed up the old local config to"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("the log lacks %q:\n%s", want, log.String())
		}
	}

	// Nothing changed: no write line at all.
	out.Reset()
	if err := r.writeLocalConfig(&next, path, readFile(t, path), true); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); strings.Contains(got, "wrote "+path) {
		t.Errorf("an unchanged config printed a write line:\n%s", got)
	}
}
