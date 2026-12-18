package credsvc

import (
	"os"
	"regexp"
	"testing"

	"github.com/dimipaun/fugaro/internal/identitywire"
)

// TestRecordTakenRefusalCode pins that a run whose record cannot take the ask
// is answered with its own code, which a caller reads instead of the message.
func TestRecordTakenRefusalCode(t *testing.T) {
	f := newTickets(t)
	rec, body := f.ask(t, f.person(testLauncherAccount), f.goodAsk())
	f.issued(t, rec, body)

	rec, body = f.ask(t, f.person(testOtherLauncher), f.goodAsk())
	f.refused(t, rec, body, testOtherLauncher, StatusRequestRefused, identitywire.RefusalRecordTaken, ErrorRequestRefused)
	if identitywire.RefusalRecordTaken == identitywire.RefusalIdentityRefused {
		t.Fatal("record_taken is the same code as identity_refused")
	}
}

// TestTicketRefusalSentencesCarryNoRTags keeps the design's tags out of what
// the service answers: the ticket route's own sentences read without them.
func TestTicketRefusalSentencesCarryNoRTags(t *testing.T) {
	src, err := os.ReadFile("identity_ticket.go")
	if err != nil {
		t.Fatal(err)
	}
	tag := regexp.MustCompile(`"[^"\n]*\(R\d+[^)"\n]*\)[^"\n]*"`)
	if m := tag.FindString(string(src)); m != "" {
		t.Errorf("a sentence carries an (R#) tag: %s", m)
	}
}
