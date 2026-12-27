package docker

// --rm takes a container's logs with it, so each run's are also written to a
// file of this machine's while it runs (#7176).

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/localrelay"
)

const keptLogFor = 30 * 24 * time.Hour

// followLog writes container's log to path from a process of its own, which
// outlives this one and ends with the container.
func followLog(container, path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	cmd := exec.Command("docker", "logs", "--follow", "--timestamps", container)
	cmd.Stdout, cmd.Stderr = f, f
	localrelay.Detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func (b *Backend) logPath(container string) string {
	return filepath.Join(b.o.LogDir, container+".log")
}

// keepLog starts container's kept log and drops the expired ones.
func (b *Backend) keepLog(container string) error {
	if b.o.LogDir == "" || b.o.Follow == nil {
		return nil
	}
	if err := os.MkdirAll(b.o.LogDir, 0o700); err != nil {
		return err
	}
	old, _ := filepath.Glob(filepath.Join(b.o.LogDir, "*.log"))
	for _, path := range old {
		if info, err := os.Stat(path); err == nil && time.Since(info.ModTime()) > keptLogFor {
			_ = os.Remove(path)
		}
	}
	return b.o.Follow(container, b.logPath(container))
}

// keptLog is an ended run's kept log, oldest first.
func (b *Backend) keptLog(container string) ([]backend.LogEntry, error) {
	if b.o.LogDir == "" {
		return nil, os.ErrNotExist
	}
	data, err := os.ReadFile(b.logPath(container))
	if err != nil {
		return nil, err
	}
	var out []backend.LogEntry
	for _, l := range bytes.Split(data, []byte("\n")) {
		if e, ok := logEntry(string(l)); ok {
			out = append(out, e)
		}
	}
	slices.SortStableFunc(out, func(a, z backend.LogEntry) int { return a.Time.Compare(z.Time) })
	return out, nil
}

// HasKeptLog reports whether execution's log was kept on this machine.
func (b *Backend) HasKeptLog(execution string) bool {
	_, container, ok := strings.Cut(execution, "/containers/")
	if !ok || b.o.LogDir == "" || container != filepath.Base(container) {
		return false
	}
	// A container that died at once leaves only docker's complaint, not a log.
	kept, err := b.keptLog(container)
	return err == nil && len(kept) > 0
}
