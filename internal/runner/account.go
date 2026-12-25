package runner

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/runstore"
)

// accountStoreTimeout bounds the account's write at the end of a run. It is
// apart from the final record's, which a stalled write here must not spend
// (writebackGrace leaves room for both).
const accountStoreTimeout = 10 * time.Second

// agentPRFile is the pr.md the agent wrote, redacted, and whether there is one.
// It is read as a regular file only, never through a symlink the agent could
// point at the runner's credentials: what it returns is published and stored.
func (r *run) agentPRFile() (text string, ok bool) {
	f, err := openNoFollow(filepath.Join(r.d.StateDir, prFile))
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			r.d.Log.Warn("reading pr.md failed", "err", r.redact(err.Error()))
		}
		return "", false
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		r.d.Log.Warn("pr.md is not a regular file; not reading it")
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAnswerRead))
	if err != nil {
		r.d.Log.Warn("reading pr.md failed", "err", r.redact(err.Error()))
		return "", false
	}
	return r.redact(string(data)), true
}

// storeAccount keeps the agent's account in the run's prefix: a first run's
// pr.md, or the followup.md of a follow-up no report stored. A resume that
// wrote none stores the one it read, so the account outlives any number of
// pauses (D5073). It never fails the run.
func (r *run) storeAccount(ctx context.Context) {
	// Until then the files there may be an earlier run's.
	if !r.stateCleared || r.answerStored {
		return
	}
	name, text := prFile, ""
	if r.follow == nil {
		text, _ = r.agentPRFile()
	} else {
		name, text = followupFile, r.answer()
		if strings.TrimSpace(text) == "" && r.spec.Resumes != "" {
			name, text = r.follow.prevAccountFile, r.follow.prevAccount
		}
	}
	if strings.TrimSpace(text) == "" {
		return
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), accountStoreTimeout)
	defer cancel()
	if err := r.d.Store.PutFile(wctx, name, []byte(clipBody(r.redact(text), maxBodyBytes)), "text/markdown"); err != nil {
		r.d.Log.Warn("storing "+name+" failed", "err", r.redact(err.Error()))
	}
}

// readPrevAccount reads the account the previous run stored: its followup.md,
// which is the newer of the two, else its pr.md.
func (r *run) readPrevAccount(ctx context.Context, prev *runstore.Store) {
	for _, name := range []string{followupFile, prFile} {
		data, err := prev.ReadFile(ctx, name)
		if err != nil {
			if !errors.Is(err, runstore.ErrNotFound) {
				r.d.Log.Warn("reading the previous run's "+name+" failed", "err", r.redact(err.Error()))
			}
			continue
		}
		if strings.TrimSpace(string(data)) != "" {
			r.follow.prevAccount, r.follow.prevAccountFile = string(data), name
			return
		}
	}
}
