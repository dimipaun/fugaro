package e2e

// The installation's credentials service, as the hermetic runs here meet it:
// a stand-in answering the two routes a run of this release needs of it for its
// identity — the ticket a launcher asks for (identitywire.TicketPath) and the
// claim the run makes with it (identitywire.ClaimPath) — and standing where the
// service stands for a switched repository's model calls, which reach the same
// host (gateway's service upstream). The real service mints the identity it
// answers a claim with, so a rig here mints it itself (the fake IAM signer) and
// hands it over the way the service does.

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// psTicketFixture is the ticket a rig's launcher was issued for its run: a
// stand-in's value, which is all a ticket is to the code under test.
const psTicketFixture = "fixture-ticket-5a1b2c3d-not-a-credential"

// claimStandIn answers a run's claim with one identity, and keeps what it was
// asked. custom may be set after the stand-in is up (a rig that mints last),
// and until it is, the route answers as a service holding no issuer does.
type claimStandIn struct {
	*httptest.Server
	mu      sync.Mutex
	custom  string
	asks    []identitywire.ClaimRequest
	tickets []identitywire.TicketRequest
	issued  map[string]identitywire.TicketRequest // ticket -> the ask it answered
	seq     int
	// mint, when set, is how the stand-in mints the identity it answers a claim
	// with, for the run the ticket names: a real service holds the signer and
	// mints per claim, and a rig whose installation launches more than one run
	// cannot answer them all with one token.
	mint func(slug, run string) (string, error)
	// next, when set, is where a route this stand-in does not serve goes: the
	// model API behind the service, reached over HTTP so the fake that answers
	// it keeps its own record of what it saw.
	next string
	// launch, when set, starts the run a launch route POST names, as the
	// service does; until it is, the route is absent, as a service a release
	// behind answers it.
	launch func(identitywire.LaunchRequest, string) anthropicfake.Reply
}

// newClaimStandIn starts the stand-in over TLS, because
// credentials_service.url is held to the https URL Cloud Run serves a service
// on (internal/localcfg): a rig names this stand-in there, and the launcher
// reads that block. A rig whose CLI and runs are not given the stand-in's
// certificate file (TLS) cannot reach it; budget_test reaches it in process
// instead.
func newClaimStandIn(t *testing.T) *claimStandIn {
	t.Helper()
	s := &claimStandIn{issued: map[string]identitywire.TicketRequest{}}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		rep, ok := s.reply(req, body)
		if !ok && s.next != "" {
			rep, ok = proxyTo(s.next, req, body)
		}
		if !ok {
			http.Error(w, "this stand-in answers two routes", http.StatusNotFound)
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

// reply answers the routes of the installation's service a launch and its run
// reach for the run's identity: the ticket ask, with a ticket, and the claim,
// with the identity that ticket is for. It reports whether this was one of
// them at all. It is the whole of the answer, on the wire above and in the one
// host a switched repository's run reaches for both its identity and its model
// calls (gateway's service upstream), which is the shape internal/runner's own
// fixtures answer in.
//
// The storage route is answered as absent (404), which is the skew OpenRunBucket
// reads (C-RS): a rig's bucket is a directory, and the run's own storage token
// reaches only a gs:// one, so a rig whose service served this route would stop
// the run at the token instead of running it -- the run opens its bucket on the
// job's own credentials, which is what a hermetic rig can play.
func (s *claimStandIn) reply(req *http.Request, body []byte) (anthropicfake.Reply, bool) {
	switch req.URL.Path {
	case identitywire.TicketPath:
		return s.ticket(body), true
	case identitywire.ClaimPath:
		return s.claim(body), true
	case credsvc.StorageTokenPath:
		return anthropicfake.Reply{Status: http.StatusNotFound, Body: "this stand-in serves no storage route"}, true
	case identitywire.LaunchPath:
		return s.launchRoute(body), true
	}
	return anthropicfake.Reply{}, false
}

// launchRoute answers the launch route: a probe is admitted, and a launch is
// handed to the rig with the ticket this stand-in issues for the run.
func (s *claimStandIn) launchRoute(body []byte) anthropicfake.Reply {
	s.mu.Lock()
	start := s.launch
	s.mu.Unlock()
	if start == nil {
		return anthropicfake.Reply{Status: http.StatusNotFound, Body: "this stand-in serves no launch route"}
	}
	var req identitywire.LaunchRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return anthropicfake.Reply{Status: http.StatusBadRequest, Body: "the launch could not be read"}
	}
	if req.Probe {
		b, _ := json.Marshal(identitywire.LaunchResponse{Admitted: true})
		return anthropicfake.Reply{Header: jsonHeader(), Body: string(b)}
	}
	s.mu.Lock()
	s.seq++
	value := "fixture-ticket-" + strconv.Itoa(s.seq) + "-not-a-credential"
	s.issued[value] = identitywire.TicketRequest{Slug: req.Slug, Run: req.Run}
	s.mu.Unlock()
	return start(req, value)
}

// ticket is the ticket route's answer: one value of the stand-in's own, which
// it remembers against the run the ask named, so that the claim made with it
// can be answered for that run.
func (s *claimStandIn) ticket(body []byte) anthropicfake.Reply {
	var ask identitywire.TicketRequest
	if err := json.Unmarshal(body, &ask); err != nil {
		return anthropicfake.Reply{Status: http.StatusBadRequest, Body: "the ticket ask could not be read"}
	}
	s.mu.Lock()
	s.tickets = append(s.tickets, ask)
	s.seq++
	value := "fixture-ticket-" + strconv.Itoa(s.seq) + "-not-a-credential"
	s.issued[value] = ask
	s.mu.Unlock()
	b, err := json.Marshal(identitywire.TicketResponse{Ticket: value, ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		return anthropicfake.Reply{Status: http.StatusInternalServerError, Body: "the answer could not be written"}
	}
	return anthropicfake.Reply{Header: jsonHeader(), Body: string(b)}
}

// claim is the claim route's answer: the identity this stand-in was handed,
// minted for the run the ticket was issued to where the stand-in mints.
func (s *claimStandIn) claim(body []byte) anthropicfake.Reply {
	var ask identitywire.ClaimRequest
	if err := json.Unmarshal(body, &ask); err != nil {
		return anthropicfake.Reply{Status: http.StatusBadRequest, Body: "the claim could not be read"}
	}
	s.mu.Lock()
	s.asks = append(s.asks, ask)
	custom, mint := s.custom, s.mint
	run, known := s.issued[ask.Ticket]
	s.mu.Unlock()
	if mint != nil && known {
		tok, err := mint(run.Slug, run.Run)
		if err != nil {
			return anthropicfake.Reply{Status: http.StatusInternalServerError, Body: "the identity could not be minted"}
		}
		custom = tok
	}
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

// fakeGcloud puts a gcloud first on PATH that answers the two commands a launch
// mints its own identity with (internal/cli's personIdentity: the account
// listing, then `gcloud auth print-identity-token`): a launch of a rig presents a Google ID token to the
// stand-in, and no test may run the real gcloud or hold a credential.
func fakeGcloud(t *testing.T) {
	t.Helper()
	testutil.FakeCommand(t, "gcloud", `case "$1 $2" in
  "auth print-identity-token") echo "id-token-from-the-fake-gcloud-launcher" ;;
  "config list") echo '{"core":{"account":"operator@example.invalid"}}' ;;
  *) echo "the fake gcloud answers the account listing and the token" >&2; exit 1 ;;
esac
`)
}

// certFile writes the stand-in's own certificate where a subprocess that must
// call it can read it: SSL_CERT_FILE, which Go's system pool honours, is the
// whole of what a child of a rig needs to trust it.
func (s *claimStandIn) certFile(t *testing.T, dir string) string {
	t.Helper()
	pem := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	path := filepath.Join(dir, "credentials-service-cert.pem")
	if err := os.WriteFile(path, pem, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// ticketAsks is every ticket the stand-in was asked for, in order.
func (s *claimStandIn) ticketAsks() []identitywire.TicketRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]identitywire.TicketRequest(nil), s.tickets...)
}

// proxyTo sends one request to the host behind the service, and returns its
// answer, status and headers as the fake that wrote them sent them. An answer
// that never arrived is a 502: it is the stand-in failing the call, not a
// model's own refusal.
func proxyTo(base string, req *http.Request, body []byte) (anthropicfake.Reply, bool) {
	out, err := http.NewRequestWithContext(req.Context(), req.Method, strings.TrimRight(base, "/")+req.URL.RequestURI(), bytes.NewReader(body))
	if err != nil {
		return anthropicfake.Reply{}, false
	}
	out.Header = req.Header.Clone()
	resp, err := http.DefaultClient.Do(out)
	if err != nil {
		return anthropicfake.Reply{Status: http.StatusBadGateway, Body: "the model API behind this stand-in could not be reached"}, true
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return anthropicfake.Reply{Status: resp.StatusCode, Header: resp.Header.Clone(), Body: string(b)}, true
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
