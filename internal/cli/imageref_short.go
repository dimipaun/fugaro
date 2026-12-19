package cli

import (
	"io"
	"strings"
)

// shortImageRef is an image reference as the screen shows it: name, tag and
// the first 7 hex of the digest. The full reference goes to the log.
func shortImageRef(ref string) string {
	path, digest, _ := strings.Cut(ref, "@")
	name := path[strings.LastIndex(path, "/")+1:]
	name, tag, hasTag := strings.Cut(name, ":")
	parts := []string{name}
	if hasTag && tag != "" {
		parts = append(parts, tag)
	}
	if d := hex7(digest); d != "" {
		parts = append(parts, "@"+d)
	}
	return strings.Join(parts, " ")
}

func hex7(d string) string {
	if i := strings.LastIndex(d, ":"); i >= 0 {
		d = d[i+1:]
	}
	return d[:min(len(d), 7)]
}

// sayShort puts the short line on the screen only and the full line in the log
// only, each once: r.w would tee the short one into the log as well. A run with
// no log to read the full line in keeps it on the screen.
func (r *initRun) sayShort(short, full string) {
	w, ok := r.w.(runWriter)
	if !ok || r.rep == nil || r.repLog == nil {
		_, _ = io.WriteString(r.w, full)
		return
	}
	if r.logOnly([]byte(short)) {
		r.divert([]byte(short))
		_, _ = io.WriteString(r.progress(), full)
		return
	}
	r.rep.Pause()
	_, _ = io.WriteString(w.out, short)
	if r.questions == 0 {
		r.rep.Resume()
	}
	_, _ = io.WriteString(r.progress(), full)
}
