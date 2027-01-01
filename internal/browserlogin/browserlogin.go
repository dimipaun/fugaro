// Package browserlogin is the part of a browser sign-in every command shares: a
// loopback listener that takes one answer, the state that ties it to this
// process, and the platform's opener.
package browserlogin

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"sync"
	"time"
)

// ErrNoAnswer is a wait nobody answered.
var ErrNoAnswer = errors.New("no answer reached the loopback listener")

// RandomState is 32 random bytes in unpadded base64url.
func RandomState() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("no randomness for the sign-in's own value: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// Listen binds 127.0.0.1 literally and never `localhost`, which is whatever the
// machine's resolver says.
func Listen() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }

// Callback is the one answer a loopback listener waits for.
type Callback struct {
	done chan struct{}
	// once makes the first answer the only one: the handlers and the context
	// watcher reach finish at the same instant.
	once  sync.Once
	value string
	err   error
	// shown is the closing page reaching a browser that answered, and closed the
	// listener's end.
	shown, closed chan struct{}
	showOnce      sync.Once
}

const (
	// closingPath is where the browser ends up, so that what the answer carried
	// is not the address its history keeps.
	closingPath = "/signed-in"
	pageWait    = 3 * time.Second
)

// Serve answers path on ln until an answer arrives or ctx ends. read takes the
// value out of the query of a request that carries state. Any other request ends
// nothing: every local process can reach a loopback port, and none may cancel a
// sign-in. Every browser is sent on to page at a clean address.
func Serve(ctx context.Context, ln net.Listener, path, state, page string, read func(url.Values) (string, error)) *Callback {
	cb := newCallback()
	mux := http.NewServeMux()
	private := func(w http.ResponseWriter) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
	}
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); state != "" && q.Get("state") == state {
			cb.finish(read(q))
		}
		private(w)
		w.Header().Set("Location", closingPath)
		w.WriteHeader(http.StatusSeeOther)
	})
	mux.HandleFunc(closingPath, func(w http.ResponseWriter, _ *http.Request) {
		private(w)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, page)
		select {
		case <-cb.done:
			cb.showOnce.Do(func() { close(cb.shown) })
		default:
		}
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	go func() {
		defer close(cb.closed)
		select {
		case <-ctx.Done():
			cb.finish("", ctx.Err())
		case <-cb.done:
			if errors.Is(cb.err, ErrNoAnswer) {
				break // no browser is coming for the page
			}
			select {
			case <-cb.shown:
			case <-ctx.Done():
			case <-time.After(pageWait):
			}
		}
		// Shutdown and not Close alone, so the browser gets the page it is reading.
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pageWait)
		defer cancel()
		_ = srv.Shutdown(sctx)
		_ = srv.Close()
	}()
	return cb
}

func newCallback() *Callback {
	return &Callback{done: make(chan struct{}), shown: make(chan struct{}), closed: make(chan struct{})}
}

// Close waits until the browser has the closing page, a few seconds at most, and
// the listener is closed. An unanswered callback is given up.
func (cb *Callback) Close() {
	cb.finish("", ErrNoAnswer)
	<-cb.closed
}

func (cb *Callback) finish(value string, err error) {
	cb.once.Do(func() {
		cb.value, cb.err = value, err
		close(cb.done)
	})
}

// Wait is the answer, or ErrNoAnswer once within has passed.
func (cb *Callback) Wait(within time.Duration) (string, error) {
	t := time.NewTimer(within)
	defer t.Stop()
	select {
	case <-cb.done:
		return cb.value, cb.err
	case <-t.C:
		return "", ErrNoAnswer
	}
}

// Open hands a URL to this platform's opener and returns at once. A failure is
// not the sign-in's: the caller has printed the URL.
func Open(raw string) error {
	var name string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		name = "open"
	case "windows":
		name, args = "rundll32", []string{"url.dll,FileProtocolHandler"}
	default:
		name = "xdg-open"
	}
	cmd := exec.Command(name, append(args, raw)...)
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
