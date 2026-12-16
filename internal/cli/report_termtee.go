package cli

import (
	"io"
	"os"
)

// termTee writes to w and to sink; it keeps w so a terminal check can still
// see the terminal under it.
type termTee struct {
	w    io.Writer
	sink io.Writer
}

func newTermTee(w, sink io.Writer) *termTee { return &termTee{w: w, sink: sink} }

// Write returns w's result: a failing sink never fails the command.
func (t *termTee) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	_, _ = t.sink.Write(p[:n])
	return n, err
}

// outputFile returns the *os.File behind w, through any termTee.
func outputFile(w io.Writer) (*os.File, bool) {
	for {
		switch v := w.(type) {
		case *os.File:
			return v, true
		case *termTee:
			w = v.w
		default:
			return nil, false
		}
	}
}
