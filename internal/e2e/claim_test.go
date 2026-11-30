package e2e

// The installation's credentials service, as the hermetic runs here meet it:
// a stand-in answering the one route a run of this release needs of it before
// it has an identity — the claim (identitywire.ClaimPath) — with the identity
// the launcher asked the service for. The real service mints that identity, so
// a rig here mints it itself (the fake IAM signer) and hands it over the way
// the service does: the ticket the launcher asked for comes back, the custom
// token is the answer.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/identitywire"
)

// psTicketFixture is the ticket a rig's launcher was issued for its run: a
// stand-in's value, which is all a ticket is to the code under test.
const psTicketFixture = "fixture-ticket-5a1b2c3d-not-a-credential"

// claimStandIn answers a run's claim with one identity, and keeps what it was
// asked. custom may be set after the stand-in is up (a rig that mints last),
// and until it is, the route answers as a service holding no issuer does.
type claimStandIn struct {
	*httptest.Server
	mu     sync.Mutex
	custom string
	asks   []identitywire.ClaimRequest
}

func newClaimStandIn(t *testing.T) *claimStandIn {
	t.Helper()
	s := &claimStandIn{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != identitywire.ClaimPath {
			http.Error(w, "this stand-in answers one route", http.StatusNotFound)
			return
		}
		var ask identitywire.ClaimRequest
		if err := json.NewDecoder(req.Body).Decode(&ask); err != nil {
			http.Error(w, "the claim could not be read", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.asks = append(s.asks, ask)
		custom := s.custom
		s.mu.Unlock()
		if custom == "" {
			http.Error(w, "no issuer", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(identitywire.ClaimResponse{Token: custom, ExpiresAt: time.Now().Add(time.Hour)})
	}))
	t.Cleanup(s.Close)
	return s
}

// identity is the custom token this stand-in answers a claim with, which a rig
// mints once its signer is up.
func (s *claimStandIn) identity(custom string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.custom = custom
}

// claims is every claim the stand-in answered, in order.
func (s *claimStandIn) claims() []identitywire.ClaimRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]identitywire.ClaimRequest(nil), s.asks...)
}

// newMetadataStandIn answers the one read a claim makes of the machine it is
// made from: this job's own Google ID token. It is the stand-in a job's
// GCE_METADATA_HOST points at, and the value it answers with is the token the
// claim then carries.
func newMetadataStandIn(t *testing.T) string {
	t.Helper()
	meta := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("job-id-token-from-the-metadata-stand-in"))
	}))
	t.Cleanup(meta.Close)
	return strings.TrimPrefix(meta.URL, "http://")
}
