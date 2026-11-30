package e2e

// The installation's credentials service, as the hermetic runs here meet it:
// a stand-in answering the one route a run of this release needs of it for its
// identity — the claim (identitywire.ClaimPath) — with the identity the launcher
// asked the service for. The real service mints that identity, so a rig here
// mints it itself (the fake IAM signer) and hands it over the way the service
// does: the ticket the launcher asked for comes back, the custom token is the
// answer.

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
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
		body, _ := io.ReadAll(req.Body)
		rep, ok := s.reply(req.URL.Path, body)
		if !ok {
			http.Error(w, "this stand-in answers one route", http.StatusNotFound)
			return
		}
		for k, vs := range rep.Header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		status := rep.Status
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, rep.Body)
	}))
	t.Cleanup(s.Close)
	return s
}

// reply answers the one route of the installation's service a run reaches for
// its identity: the claim, with the identity the launcher asked for. It reports
// whether this was that route at all. It is the whole of the answer, on the wire
// above and in the one host a switched repository's run reaches for both its
// identity and its model calls (gateway's service upstream), which is the shape
// internal/runner's own fixtures answer in.
//
// The storage route is answered as absent (404), which is the skew OpenRunBucket
// reads (C-RS): a rig's bucket is a directory, and the run's own storage token
// reaches only a gs:// one, so a rig whose service served this route would stop
// the run at the token instead of running it -- the run opens its bucket on the
// job's own credentials, which is what a hermetic rig can play.
func (s *claimStandIn) reply(path string, body []byte) (anthropicfake.Reply, bool) {
	switch path {
	case identitywire.ClaimPath:
		return s.claim(body), true
	case credsvc.StorageTokenPath:
		return anthropicfake.Reply{Status: http.StatusNotFound, Body: "this stand-in serves no storage route"}, true
	}
	return anthropicfake.Reply{}, false
}

// claim is the claim route's answer: the identity this stand-in was handed.
func (s *claimStandIn) claim(body []byte) anthropicfake.Reply {
	var ask identitywire.ClaimRequest
	if err := json.Unmarshal(body, &ask); err != nil {
		return anthropicfake.Reply{Status: http.StatusBadRequest, Body: "the claim could not be read"}
	}
	s.mu.Lock()
	s.asks = append(s.asks, ask)
	custom := s.custom
	s.mu.Unlock()
	if custom == "" {
		return anthropicfake.Reply{Status: http.StatusServiceUnavailable, Body: "no issuer"}
	}
	b, err := json.Marshal(identitywire.ClaimResponse{Token: custom, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		return anthropicfake.Reply{Status: http.StatusInternalServerError, Body: "the answer could not be written"}
	}
	return anthropicfake.Reply{Header: http.Header{"Content-Type": {"application/json"}}, Body: string(b)}
}

func jsonHeader() http.Header { return http.Header{"Content-Type": {"application/json"}} }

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
