package identitywire_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/identitywire"
)

func TestTicketRequestPlacementRoundTrip(t *testing.T) {
	raw, err := json.Marshal(identitywire.TicketRequest{Placement: identitywire.PlacementLocal})
	if err != nil {
		t.Fatal(err)
	}
	var got identitywire.TicketRequest
	if err := identitywire.DecodeStrict(raw, &got); err != nil || got.Placement != identitywire.PlacementLocal {
		t.Fatalf("placement = %q, %v, from %s", got.Placement, err, raw)
	}
	// A cloud ask keeps the bytes an older service reads.
	raw, err = json.Marshal(identitywire.TicketRequest{})
	if err != nil || strings.Contains(string(raw), "placement") {
		t.Fatalf("a cloud ask names a placement: %s, %v", raw, err)
	}
}

func TestRecordPlacementBadValueRefused(t *testing.T) {
	for _, body := range []string{`{"placement":"cloud"}`, `{"placement":"LOCAL"}`, `{"placement":1}`} {
		var rec identitywire.Record
		if err := identitywire.DecodeStrict([]byte(body), &rec); err == nil {
			t.Errorf("%s was accepted", body)
		}
	}
}
