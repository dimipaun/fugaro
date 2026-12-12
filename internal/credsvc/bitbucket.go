package credsvc

import (
	"net/http"

	"github.com/dimipaun/fugaro/internal/task"
)

// readRefusalMessage is a read refusal's message with the call's own repository
// attached, and the text is attached only while it is one this contract may
// repeat.
//
// The repository is the caller's own text, and task.CanonicalRepo is the shape
// rule for a repository name that gitprov.SplitRepo is deliberately more
// permissive than (it accepts control characters, escape sequences and "..").
// Echoing it unconditionally would put whatever a caller sent into an answer,
// the operator's log and the audit line beside it: a newline forges a line in a
// text log, an escape sequence rewrites the terminal an operator reads the
// refusal in, and a relative path names something this service never looked at.
// The echo is held to it: a text that is not that shape is refused all the same, and the
// refusal names the field rather than the value, which is the package's no-echo
// rule for a caller's own claim.
func readRefusalMessage(err error, repository string) string {
	if _, cerr := task.CanonicalRepo(repository); cerr != nil {
		return err.Error() + ": the call's repository is not a name this service reads"
	}
	return err.Error() + ": " + repository
}

// readAnswerRefusal is what a read whose answer cannot be built is
// refused with: the one sentence, and never a word of json's error,
// which names the byte it choked on and can quote the value it was handed.
const readAnswerRefusal = "the service could not build the read answer"

// writeReadAnswer writes the read answer, from the body the route
// already built and audited. It is no-store: the body carries a credential's
// value, and an intermediary that cached it would be handing the next caller a
// token this service did not mint for it.
func writeReadAnswer(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", contentTypeJSON)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}
