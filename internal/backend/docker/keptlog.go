package docker

// Each run's log is also written to a file of this machine's while it runs
// (#7176), and its container is removed only once that is done (#7178).

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/localrelay"
)

const (
	keptLogFor = 30 * 24 * time.Hour
	// keptLogsMax bounds the directory, and keptLogRead what one read holds.
	keptLogsMax = 1 << 30
	keptLogRead = 64 << 20
	// followerGrace is how long an exited container is left to its follower.
	followerGrace = time.Minute
)

// followScript copies the container's log and then removes it, so one that
// exits at once is still read. A failed copy leaves it for the next launch.
const followScript = `docker logs --follow --timestamps "$1" && docker rm -v "$1" >/dev/null 2>&1`

// followLog writes container's log to path from a process of its own, which
// outlives this one and ends with the container.
func followLog(container, path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	cmd := exec.Command("sh", "-c", followScript, "sh", container)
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

// keeps reports whether launches keep their logs.
func (b *Backend) keeps() bool { return b.o.LogDir != "" && b.o.Follow != nil }

// keepLog starts container's kept log.
func (b *Backend) keepLog(container string) error {
	if !b.keeps() {
		return nil
	}
	if err := os.MkdirAll(b.o.LogDir, 0o700); err != nil {
		return err
	}
	return b.o.Follow(container, b.logPath(container))
}

// sweep saves and removes the containers whose follower is gone (a reboot, a
// failed start), and expires old logs. What it cannot do it leaves for later.
func (b *Backend) sweep(ctx context.Context) {
	if !b.keeps() || os.MkdirAll(b.o.LogDir, 0o700) != nil {
		return
	}
	cs, err := b.containers(ctx, true)
	if err != nil {
		return
	}
	for _, c := range cs {
		done, err := time.Parse(time.RFC3339Nano, c.State.FinishedAt)
		if c.State.Status != "exited" && c.State.Status != "dead" || err != nil || time.Since(done) < followerGrace {
			continue
		}
		name := strings.TrimPrefix(c.Name, "/")
		if b.saveLog(ctx, name) == nil {
			_, _ = b.docker(ctx, nil, "rm", "-v", name)
		}
	}
	b.expire()
}

// saveLog replaces the kept log with everything docker still holds.
func (b *Backend) saveLog(ctx context.Context, container string) error {
	// Written aside, so a failed read keeps the copy there is.
	f, err := os.CreateTemp(b.o.LogDir, "*.tmp")
	if err != nil {
		return err
	}
	err = b.o.Run(ctx, nil, f, f, "logs", "--timestamps", container)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), b.logPath(container))
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// expire drops the logs past their age, then the oldest past the size bound.
func (b *Backend) expire() {
	paths, _ := filepath.Glob(filepath.Join(b.o.LogDir, "*.log"))
	var logs []os.FileInfo
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil {
			logs = append(logs, info)
		}
	}
	slices.SortFunc(logs, func(a, z os.FileInfo) int { return z.ModTime().Compare(a.ModTime()) })
	var total int64
	for i, info := range logs {
		total += info.Size()
		// The newest is never dropped for its size.
		if time.Since(info.ModTime()) > keptLogFor || i > 0 && total > keptLogsMax {
			_ = os.Remove(filepath.Join(b.o.LogDir, info.Name()))
		}
	}
}

// keptLog is the end of an ended run's kept log, oldest first.
func (b *Backend) keptLog(container string) ([]backend.LogEntry, error) {
	if b.o.LogDir == "" {
		return nil, os.ErrNotExist
	}
	b.expire()
	f, err := os.Open(b.logPath(container))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	// A cut first line has no timestamp, so it is dropped below.
	if info, err := f.Stat(); err == nil && info.Size() > keptLogRead {
		if _, err := f.Seek(-keptLogRead, io.SeekEnd); err != nil {
			return nil, err
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, keptLogRead))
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
	// A file with no entry holds only docker's own complaint.
	kept, err := b.keptLog(container)
	return err == nil && len(kept) > 0
}
