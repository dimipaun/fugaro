package credsvc

// The caller-class matrix (BB4, G4): every class this service admits, on every
// route it serves, admitted or refused exactly as designed.
//
// The classes of these seven routes are five — a per-repository job, a review
// job, a verifier, a person and the coordinator (BB5) — and each is matched
// against its OWN list (verifyJob against the job accounts, VerifyVerifier
// against the verifier list, and the read mint's one admission against the
// people and, when the installation has one, the coordinator account). "Which
// list a caller is looked up in is what makes it a class" is the whole of the
// design, and it is a property no single-route test can hold: a mutant that
// made the read mint's admission also read the job or verifier lists left
// every test in this package green, because each of them only ever presented
// the token of the class it was about.
//
// So this file presents six classes to all seven routes. The sixth is the
// launcher (D1938), whose list no route here reads: it is admitted on the grant
// route and on the intake (DS1.3, DS2.1), which are not routes of this matrix,
// so its whole row is refusals — the half of the cross-class rule (G13) this
// half of the design can hold today, and the reason a class added later cannot
// quietly become a caller of a route the design never gave it. The table below
// is the design written down, cell by cell, and a cell that answers something
// else — including a route that answers 200 to a caller of another class — is a
// failure that names itself.
//
// The daemon class (the orchestrator, E16/D2049 and D2439) is the one class
// this matrix does not present, and it is not an omission: its routes are the
// merge mint and the label route, each of which is answered ahead of the shared
// parse and admits the daemon ALONE, so a row for it here would be six routes
// of refusals plus the route it is admitted by — which the route's own class
// test states (mergemint_test.go, T3's label route test). What this matrix
// holds about the label route is the half that belongs to it: every class of
// these routes is refused there, at the gate, before anything of the call is
// read.
//
// The matrix is read THREE TIMES, because the audience is the second thing the
// classes do not share: once with every class presenting a token for the
// service's own URL (classVerdicts), and once for each of the two audiences a
// person's own machine mints — the token a plain `gcloud auth
// print-identity-token` gives a user account (gcloudVerdicts, GcloudAudience)
// and the id the person's Application Default Credentials mint for
// (ADCAudience, read at the same table) — each of which exactly one class OF
// THESE ROUTES, the person, may carry. The launcher may carry either too and is
// admitted by none
// of the seven, so the person's two read-mint cells stay the only admission
// every pass has. The second and third passes are what a mutant that widened
// either acceptance to another class fails, and no single-route test could hold
// it: each of them presents only the class it is about.
//
// The refusals a class that holds no run identity gets on the three routes the
// shared parse reads (mint, sign, messages) are that parse's own
// (`unverified_run_identity`) and not the class's: a verifier, a person and
// the coordinator cannot build the call those routes are read by at all, which
// is why they are answered ahead of RequestFromHTTP on their own routes. That
// is the designed answer for those cells and not an oversight of the matrix.
//
// The coordinator's account is deliberately NOT also on the verifier list
// here, the way an installation's own coordinator is (C3.9f): one address on
// two lists of two different routes is not the overlap the design refuses —
// that rule is about two classes admitting the same caller to the SAME route —
// and aiming the class at the verify route is what says so.

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
)

// classMatrixBundleDoc is the one document every route of the matrix reads:
// the model credentials, the GitHub App key a mint signs with, the review
// signing entry of the account the review job is of, and the read consumer a
// read token is minted from.
//
// It is assembled here rather than by appending the family fixtures to each
// other, because two of them write the same `claude-oauth-token-alice` entry
// and a document with a key twice is not a document this package's loader is
// asked to read.
func classMatrixBundleDoc(t *testing.T, workspace string) (doc []byte, key, secret string) {
	t.Helper()
	doc = mintBundleDoc(t)
	doc = append(doc, []byte(config.ReviewSigningKeySecret(testReviewAccount)+": "+reviewKey(t, "current")+"\n"+
		config.ReviewSigningKeyPreviousSecret(testReviewAccount)+": "+reviewKey(t, "previous")+"\n")...)
	key, secret = fakeCred(t, "consumer-key"), fakeCred(t, "consumer-secret")
	return append(doc, []byte(BitbucketReadConsumerSecret+":\n"+
		"  key: "+key+"\n"+
		"  secret: "+secret+"\n"+
		"  workspace: "+workspace+"\n")...), key, secret
}

// classMatrixTransport is the one client every route of the matrix reaches its
// fake through, dispatched by the HOST the route itself built: a mint and the
// GitHub read mint build api.github.com, the Bitbucket read mint builds
// bitbucket.org (G10, T2.5), and the model path builds api.anthropic.com. Which
// fake answers is therefore decided
// by the route's own destination and by nothing a test passes in, and the two
// hosts the fixtures stand for are held to their own names here rather than
// assumed.
type classMatrixTransport struct {
	github    *ghFake
	bitbucket *bitbucketFake
	upstream  http.RoundTripper
}

func (h classMatrixTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	switch r.URL.Host {
	case "api.github.com":
		return ghTransport{srv: h.github.srv}.RoundTrip(r)
	case "bitbucket.org":
		base, err := url.Parse(h.bitbucket.srv.URL)
		if err != nil {
			return nil, fmt.Errorf("the read fake's URL is not a URL: %w", err)
		}
		return bitbucketTransport{base: base}.RoundTrip(r)
	}
	return h.upstream.RoundTrip(r)
}

// classMatrixSvc is one installation configured with ALL six classes at once
// and behind all seven routes: the job fixture's own repository, a review job
// whose account the published node admits, a verifier, a person, the
// coordinator's own account, a launcher, the fake GitHub a mint reaches, the
// fake bitbucket.org the read mint reaches, and the bundle holding every entry
// the five routes that read one do.
func classMatrixSvc(t *testing.T) (*svc, *bitbucketFake) {
	t.Helper()
	bb := newBitbucketFake(t)
	gh := newGHFake(t)
	s := newSvcWith(t, func(s *svc, cfg *Config) {
		auth, err := NewAuthenticator(AuthConfig{
			Project:            testProject,
			FirebaseProject:    testFirebase,
			Audience:           testAudience,
			JobAccounts:        []string{testJobSA},
			Keys:               s.keys,
			JobKeys:            s.jobKeys,
			Outcomes:           RTDBOutcomes{DB: s.db},
			SharedJobAccounts:  []SharedJobAccount{sharedRow()},
			ReviewJobAccounts:  []ReviewJobAccount{{Email: testReviewSA, Account: testReviewAccount}},
			VerifierAccounts:   []string{testVerifierSA},
			PersonAccounts:     []string{testPersonAccount},
			CoordinatorAccount: testCoordinatorAccount,
			// The launcher is configured and holds no route here: its row below
			// is what says so, and a list that is absent from the configuration
			// could not tell "refused by the class" from "refused because
			// nobody was configured" (DS1.2, D1938).
			LauncherAccounts: []string{testLauncherAccount},
			Now:              func() time.Time { return s.now },
		})
		if err != nil {
			t.Fatalf("the matrix's classes cannot be configured together: %v", err)
		}
		cfg.Auth, s.auth = auth, auth
		cfg.ReviewAccounts = []ReviewJobAccount{{Email: testReviewSA, Account: testReviewAccount}}
		cfg.Repos = map[string]string{
			s.slug:                              testRepo,
			bitbucketSlug(t, testBitbucketRepo): testCanonical(t, testBitbucketRepo),
		}
		// The body routes check the repository with the published allow_repos
		// (D3741), so the matrix publishes one admitting the two repositories it
		// aims a call at.
		s.policy.shared = decodeTestPolicy(t, bodyPolicyDoc(testRepo, testCanonical(t, testBitbucketRepo)))
		cfg.Signs = s.probes
		cfg.Client = &http.Client{Transport: classMatrixTransport{
			github:    gh,
			bitbucket: bb,
			upstream:  cfg.Client.Transport,
		}}
		doc, key, secret := classMatrixBundleDoc(t, testWorkspace)
		bb.key, bb.secret = key, secret
		s.src.docs = [][]byte{doc}
		// The matrix makes the model path's two admitted calls — the job's and
		// the review job's — and the fixture's upstream is scripted with one
		// reply, so the second is added here. Every other cell is a refusal
		// answered before the upstream is reached, which the matrix's own
		// count asserts.
		s.up.Script = append(s.up.Script, anthropicfake.MessageOK(testModel, testUsage))
	})
	return s, bb
}

// classVerdict is one cell's designed answer: the status, and the wire's own
// error name when the cell is a refusal. An admitted cell carries no error.
type classVerdict struct {
	status int
	code   string
}

// admitted is the one cell that is not a refusal: HTTP 200 and no error at
// all.
var admitted = classVerdict{status: http.StatusOK}

// classVerdicts is the matrix itself: the designed answer for each caller on
// each route, keyed by "<class>/<route>". Every cell of the table below has an
// entry here and the test fails on a key it does not hold, so a route or a
// class added later cannot quietly go unaimed at.
//
// The label route's six cells are the gate's own: the daemon class is the only
// caller it admits (D2439), and each of these six is refused by
// VerifyOrchestrator — the same `unverified_job_identity` the merge mint's
// class answers a run's or a person's token with (E16), and with no audit line,
// because a caller this service never verified has no name for one.
var classVerdicts = map[string]classVerdict{
	"job/read-token":  {StatusUnverified, ErrorUnverifiedJobIdentity},
	"job/github-read": {StatusUnverified, ErrorUnverifiedJobIdentity},
	"job/verify":      {StatusUnverified, ErrorUnverifiedJobIdentity},
	"job/mint":        admitted,
	"job/sign":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"job/messages":    admitted,
	"job/labels":      {StatusUnverified, ErrorUnverifiedJobIdentity},

	"review/read-token":  {StatusUnverified, ErrorUnverifiedJobIdentity},
	"review/github-read": {StatusUnverified, ErrorUnverifiedJobIdentity},
	"review/verify":      {StatusUnverified, ErrorUnverifiedJobIdentity},
	"review/mint":        admitted,
	"review/sign":        admitted,
	"review/messages":    admitted,
	"review/labels":      {StatusUnverified, ErrorUnverifiedJobIdentity},

	"verifier/read-token":  {StatusUnverified, ErrorUnverifiedJobIdentity},
	"verifier/github-read": {StatusUnverified, ErrorUnverifiedJobIdentity},
	"verifier/verify":      admitted,
	"verifier/mint":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"verifier/sign":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"verifier/messages":    {StatusUnverified, ErrorUnverifiedRunIdentity},
	"verifier/labels":      {StatusUnverified, ErrorUnverifiedJobIdentity},

	"person/read-token":  admitted,
	"person/github-read": admitted,
	"person/verify":      {StatusUnverified, ErrorUnverifiedJobIdentity},
	"person/mint":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"person/sign":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"person/messages":    {StatusUnverified, ErrorUnverifiedRunIdentity},
	"person/labels":      {StatusUnverified, ErrorUnverifiedJobIdentity},

	// The coordinator's verdicts are the person's on the Bitbucket read mint —
	// the same admission answers both — and they are NOT on the GitHub read
	// mint, which is the one cell where the two classes part company. The
	// coordinator job holds the App credential itself and mints its own
	// read-only token with it (coordinatorAppCredential), so the GitHub read
	// route is the person's alone and the coordinator is refused there like any
	// other caller of another class. The rest of its row is the person's: the
	// same four refusals.
	"coordinator/read-token":  admitted,
	"coordinator/github-read": {StatusUnverified, ErrorUnverifiedJobIdentity},
	"coordinator/verify":      {StatusUnverified, ErrorUnverifiedJobIdentity},
	"coordinator/mint":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"coordinator/sign":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"coordinator/messages":    {StatusUnverified, ErrorUnverifiedRunIdentity},
	"coordinator/labels":      {StatusUnverified, ErrorUnverifiedJobIdentity},

	// The launcher (D1938, DS1.2) is refused by every cell, and the shape of
	// the refusals is what says why: the three routes a class's list answers
	// refuse it as an unverified caller (its address is on none of those
	// lists), and the three the shared parse reads refuse it for the run
	// identity it does not hold — the same seven answers the verifier gets,
	// which is what a class of another route's looks like from here. Its own
	// two routes, the grant and the intake (DS1.3, DS2.1), are not served by
	// this matrix yet; when they are, its row there is the one that admits it.
	"launcher/read-token":  {StatusUnverified, ErrorUnverifiedJobIdentity},
	"launcher/github-read": {StatusUnverified, ErrorUnverifiedJobIdentity},
	"launcher/verify":      {StatusUnverified, ErrorUnverifiedJobIdentity},
	"launcher/mint":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"launcher/sign":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"launcher/messages":    {StatusUnverified, ErrorUnverifiedRunIdentity},
	"launcher/labels":      {StatusUnverified, ErrorUnverifiedJobIdentity},
}

// gcloudVerdicts is the same matrix read with the OTHER audience a person's ID
// token can carry: gcloud's own client id, which is what a plain `gcloud auth
// print-identity-token` mints for a user account (GcloudAudience, the owner's
// ruling of 2026-11-04).
//
// Two cells admit it — the two read mints, whose caller class is the person's —
// and every other cell refuses it. That is the class restriction the ruling
// draws, and it is a property of the matrix rather than of one route: the same
// token that opens the read mints is refused on the model path, on the sign
// route, on the verify route and on the run mints, whichever class presents it.
// A mutant that accepted this audience for every class turns the job's and the
// review job's model cells, the verifier's verify cell and the coordinator's
// read cell green-where-they-must-be-red, which is what this table exists to
// catch.
//
// The ADC audience (ADCAudience, the id a person's Application Default
// Credentials mint for) is read at the same table: the two people classes admit
// it exactly as they admit gcloud's client id, on the same routes and no
// others, so every cell of this pass has gcloudVerdicts' answer and the third
// pass is that table again. It is read rather than assumed because the two
// audiences are two constants and a mutant that admitted one of them for
// another class would move a cell of one pass alone.
//
// The launcher class (D1938) is the case that says the audience is not what
// admits: it MAY carry either of these (VerifyLauncher admits both and this
// service's URL alike), and its row here is refusals — seven of them, the same
// seven the verifier gets — because its routes are the grant route and the
// intake, which this matrix does not serve. A mutant that let such a token
// through
// one of these seven routes for the class that can really mint one moves a cell
// of that row, and this is the only table that would see it.
//
// The cells that are the same as classVerdicts' are the same for the same
// reason: the shared parse reads the run identity before any class does, so the
// three identity routes refuse the four classes that hold no run identity
// whatever their token's audience is.
var gcloudVerdicts = map[string]classVerdict{
	"job/read-token":  {StatusUnverified, ErrorUnverifiedJobIdentity},
	"job/github-read": {StatusUnverified, ErrorUnverifiedJobIdentity},
	"job/verify":      {StatusUnverified, ErrorUnverifiedJobIdentity},
	"job/mint":        {StatusUnverified, ErrorUnverifiedJobIdentity},
	"job/sign":        {StatusUnverified, ErrorUnverifiedJobIdentity},
	"job/messages":    {StatusUnverified, ErrorUnverifiedJobIdentity},
	"job/labels":      {StatusUnverified, ErrorUnverifiedJobIdentity},

	"review/read-token":  {StatusUnverified, ErrorUnverifiedJobIdentity},
	"review/github-read": {StatusUnverified, ErrorUnverifiedJobIdentity},
	"review/verify":      {StatusUnverified, ErrorUnverifiedJobIdentity},
	"review/mint":        {StatusUnverified, ErrorUnverifiedJobIdentity},
	"review/sign":        {StatusUnverified, ErrorUnverifiedJobIdentity},
	"review/messages":    {StatusUnverified, ErrorUnverifiedJobIdentity},
	"review/labels":      {StatusUnverified, ErrorUnverifiedJobIdentity},

	"verifier/read-token":  {StatusUnverified, ErrorUnverifiedJobIdentity},
	"verifier/github-read": {StatusUnverified, ErrorUnverifiedJobIdentity},
	"verifier/verify":      {StatusUnverified, ErrorUnverifiedJobIdentity},
	"verifier/mint":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"verifier/sign":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"verifier/messages":    {StatusUnverified, ErrorUnverifiedRunIdentity},
	"verifier/labels":      {StatusUnverified, ErrorUnverifiedJobIdentity},

	"person/read-token":  admitted,
	"person/github-read": admitted,
	"person/verify":      {StatusUnverified, ErrorUnverifiedJobIdentity},
	"person/mint":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"person/sign":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"person/messages":    {StatusUnverified, ErrorUnverifiedRunIdentity},
	"person/labels":      {StatusUnverified, ErrorUnverifiedJobIdentity},

	"coordinator/read-token":  {StatusUnverified, ErrorUnverifiedJobIdentity},
	"coordinator/github-read": {StatusUnverified, ErrorUnverifiedJobIdentity},
	"coordinator/verify":      {StatusUnverified, ErrorUnverifiedJobIdentity},
	"coordinator/mint":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"coordinator/sign":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"coordinator/messages":    {StatusUnverified, ErrorUnverifiedRunIdentity},
	"coordinator/labels":      {StatusUnverified, ErrorUnverifiedJobIdentity},

	// The launcher's row is classVerdicts' row word for word: this audience is
	// one it MAY carry (VerifyLauncher admits both, GcloudAudience), and not
	// one cell of this matrix admits the class anyway — so a class that carries
	// it is not thereby a caller of any of these seven routes. That is the cell
	// a mutant which let the launcher through somewhere would have to move, and
	// moving it here is what makes the person's two read mints the only
	// admission this pass has.
	"launcher/read-token":  {StatusUnverified, ErrorUnverifiedJobIdentity},
	"launcher/github-read": {StatusUnverified, ErrorUnverifiedJobIdentity},
	"launcher/verify":      {StatusUnverified, ErrorUnverifiedJobIdentity},
	"launcher/mint":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"launcher/sign":        {StatusUnverified, ErrorUnverifiedRunIdentity},
	"launcher/messages":    {StatusUnverified, ErrorUnverifiedRunIdentity},
	"launcher/labels":      {StatusUnverified, ErrorUnverifiedJobIdentity},
}

// audienceClaim is the mutation that puts aud on a class's token: the empty
// string is the class's own, which is the service's URL and what the fixtures
// mint.
func audienceClaim(aud string) func(map[string]any) {
	if aud == "" {
		return func(map[string]any) {}
	}
	return func(c map[string]any) { c["aud"] = aud }
}

// TestRouteCallerClassMatrix is the cross-class matrix: six classes against
// seven routes, each cell held to the verdict classVerdicts writes down — and
// then the same matrix again with the audience a plain `gcloud auth
// print-identity-token` gives a person, held to gcloudVerdicts.
func TestRouteCallerClassMatrix(t *testing.T) {
	s, _ := classMatrixSvc(t)
	digest, signature := testDigest(t, "matrix"), strings.Repeat("0", 64)

	callers := []struct {
		name string
		// token is the class's own credential: the Google ID token Cloud Run
		// IAM admitted, naming the account the class's list holds and carrying
		// aud as its audience.
		token func(*svc, string) string
		// run is the run identity, and "" for the two classes that hold none.
		run func(*svc) string
	}{
		{
			name:  "job",
			token: func(s *svc, aud string) string { return s.jobToken(audienceClaim(aud)) },
			run:   func(s *svc) string { return s.runToken() },
		},
		{
			name:  "review",
			token: func(s *svc, aud string) string { return s.reviewJobToken(audienceClaim(aud)) },
			run:   func(s *svc) string { return s.reviewRunToken() },
		},
		{
			name:  "verifier",
			token: func(s *svc, aud string) string { return verifierToken(t, s, testVerifierSA, audienceClaim(aud)) },
			run:   func(*svc) string { return "" },
		},
		{
			name:  "person",
			token: func(s *svc, aud string) string { return s.personToken(testPersonAccount, audienceClaim(aud)) },
			run:   func(*svc) string { return "" },
		},
		{
			name:  "coordinator",
			token: func(s *svc, aud string) string { return s.personToken(testCoordinatorAccount, audienceClaim(aud)) },
			run:   func(*svc) string { return "" },
		},
		{
			// The launcher's token is the shape a member's own mint gives it:
			// their address, and either audience (a user account can carry
			// gcloud's own and this service's URL). The account id a launcher
			// is answered with (LauncherCaller.Sub) is not part of a call to
			// any route below, so the fixture's own sub is what is presented.
			name:  "launcher",
			token: func(s *svc, aud string) string { return s.personToken(testLauncherAccount, audienceClaim(aud)) },
			run:   func(*svc) string { return "" },
		},
	}

	routes := []struct {
		name string
		path string
		body func(*svc) string
		// identity is whether the route is read by the shared parse, which is
		// what asks a call for a run identity: the three routes below
		// ServeHTTP's early branches are.
		identity bool
	}{
		{
			name: "read-token",
			path: readTokenPath,
			body: func(*svc) string { return `{"repository":"` + testBitbucketRepo + `"}` },
		},
		{
			name: "github-read",
			path: githubReadPath,
			body: func(*svc) string { return githubReadBody(testRepoPath, testAppID) },
		},
		{
			name: "verify",
			path: VerifyPath,
			body: func(s *svc) string { return verifyBody(testReviewAccount, s.run, s.slug, digest, signature) },
		},
		{
			name:     "mint",
			path:     MintPath,
			body:     func(*svc) string { return mintBody(testAppID) },
			identity: true,
		},
		{
			name:     "sign",
			path:     SignPath,
			body:     func(*svc) string { return signBody(digest) },
			identity: true,
		},
		{
			name:     "messages",
			path:     MessagesPath,
			body:     func(*svc) string { return callBody("the-class-matrix") },
			identity: true,
		},
		{
			// The label route (D2439): answered ahead of the shared parse, so
			// no class here carries a run identity into it, and its own class —
			// the daemon's — is not one of this matrix's six. What every cell
			// of this row says is that the gate is the route's whole admission:
			// the body is never reached, which is why this row sends none (the
			// call's own shape is T3's and is not written here).
			name: "labels",
			path: LabelPath,
			body: func(*svc) string { return "" },
		},
	}

	for _, audience := range []struct {
		name     string
		aud      string
		verdicts map[string]classVerdict
	}{
		{name: "the service's own audience", verdicts: classVerdicts},
		{name: "gcloud's default audience", aud: GcloudAudience, verdicts: gcloudVerdicts},
		{name: "the ADC audience", aud: ADCAudience, verdicts: gcloudVerdicts},
	} {
		t.Run(audience.name, func(t *testing.T) {
			for _, caller := range callers {
				for _, route := range routes {
					key := caller.name + "/" + route.name
					want, ok := audience.verdicts[key]
					if !ok {
						t.Errorf("the matrix holds no verdict for %s, so nothing aims at that cell", key)
						continue
					}
					t.Run(key, func(t *testing.T) {
						run := ""
						if route.identity {
							run = caller.run(s)
						}
						resp, body := s.callClass(t, route.path, route.body(s), caller.token(s, audience.aud), run, s.job)
						if resp.StatusCode != want.status {
							t.Fatalf("a %s caller was answered %d on %s, want %d: %s", caller.name, resp.StatusCode, route.name, want.status, body)
						}
						if want.code == "" {
							return
						}
						if got := refusal(t, resp.StatusCode, body); got.Error != want.code {
							t.Errorf("the %s caller's refusal on %s is %q, want %q: %s", caller.name, route.name, got.Error, want.code, got.Message)
						}
					})
				}
			}
		})
	}
	// The upstream's own count is the other half of the matrix: the model path
	// has exactly two admitted callers (the job's and the review job's), and
	// the second pass admits none at all — the gcloud audience opens the two
	// read mints and nothing else. A cell that admitted a third is a caller
	// that reached the one route whose reach costs money, which no status this
	// test read would have shown if the extra call had been answered beside a
	// refusal.
	if n := s.up.Count(); n != 2 {
		t.Errorf("the upstream saw %d model calls, want the two admitted callers' and no more", n)
	}
}

// callClass sends one call as one class: the caller's own token in
// Authorization, and the run identity's headers only when the class holds one
// and the route is read by the shared parse. The headers are set only then, so
// a verifier's or a person's call is the shape such a caller really sends
// rather than a run identity it cannot have.
func (s *svc) callClass(t *testing.T, path, body, tok, run, job string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.http.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("building the call: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Anthropic-Version", "2023-06-01")
	req.Header.Set("Content-Type", "application/json")
	if run != "" {
		req.Header.Set(HeaderRunIdentity, run)
		req.Header.Set(HeaderRunJob, job)
	}
	resp, err := s.http.Client().Do(req)
	if err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the answer: %v", err)
	}
	return resp, b
}

// TestNewAuthenticatorRefusesAPersonThatIsAnotherClass: the person list is the
// one list that may not overlap another class's (G4). Each of the four shapes
// below is a deployment that disagrees with itself — one caller, two classes —
// and the classes would then be spelled by the order the routes read their
// lists in. A service that starts on such a configuration is one whose routes
// admit a caller the deployment did not name as one of that route's class.
//
// The refusals name the field and the class it collided with and never the
// address: an entry of every one of these lists is an account, and the
// package's no-echo rule holds for a configuration error as it does for a
// caller's claim.
func TestNewAuthenticatorRefusesAPersonThatIsAnotherClass(t *testing.T) {
	for _, tc := range []struct {
		name    string
		person  string
		authFor func(*AuthConfig)
		want    string
	}{
		{
			name:   "a per-repository job's account",
			person: testJobSA,
			want:   "job service account",
		},
		{
			name:   "a shared project job's account",
			person: testSharedSA,
			want:   "shared job service account",
		},
		{
			name:   "a review job's account",
			person: testReviewSA,
			authFor: func(cfg *AuthConfig) {
				cfg.ReviewJobAccounts = []ReviewJobAccount{{Email: testReviewSA, Account: testReviewAccount}}
			},
			want: "review job service account",
		},
		{
			name:   "a verifier's address",
			person: testVerifierSA,
			authFor: func(cfg *AuthConfig) {
				cfg.VerifierAccounts = []string{testVerifierSA}
			},
			want: "verifier",
		},
		{
			name:   "a service account address of another shape",
			person: "some-machine@example-project.iam.gserviceaccount.com",
			want:   "service account address",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			_, err := NewAuthenticator(personAuthConfig(f, tc.person, tc.authFor))
			if err == nil {
				t.Fatalf("NewAuthenticator admitted %s as a person", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the configuration error is %q, want it to be about the %s the address also is", err, tc.want)
			}
			if strings.Contains(err.Error(), tc.person) {
				t.Errorf("the configuration error is %q, and it carries the address it refused", err)
			}
		})
	}
}

// TestNewAuthenticatorRefusesABuildThatIsAnotherClass: the build list is the
// one list read last and held against every list above it (B1, D2301). Each
// shape below is a deployment that disagrees with itself — one caller, two
// classes — and the collision is worse here than anywhere else: a job's, a
// person's or the daemon's address on the build list holds a build's reach
// over the union of every catalog entry of the project, and the class would
// then be decided by which route read the token.
//
// The launcher and the person are the two cases the build address cannot be a
// service account of: those two lists refuse a `*.gserviceaccount.com` entry
// before the build loop ever reads it, so the only way one caller is both is
// the non-service-account address those lists are made of.
//
// The refusals name the field and the class it collided with and never the
// address, as on the person list.
func TestNewAuthenticatorRefusesABuildThatIsAnotherClass(t *testing.T) {
	for _, tc := range []struct {
		name    string
		build   string
		authFor func(*AuthConfig)
		want    string
	}{
		{
			name:  "a per-repository job's account",
			build: testBuildSA,
			authFor: func(cfg *AuthConfig) {
				cfg.JobAccounts = []string{testBuildSA}
			},
			want: "job service account",
		},
		{
			name:  "a shared project job's account",
			build: testBuildSA,
			authFor: func(cfg *AuthConfig) {
				cfg.SharedJobAccounts = []SharedJobAccount{{Email: testBuildSA, Profile: testSharedProfile, Repos: []string{testSharedRepo}}}
			},
			want: "shared project job's service account",
		},
		{
			name:  "a review job's account",
			build: testBuildSA,
			authFor: func(cfg *AuthConfig) {
				cfg.ReviewJobAccounts = []ReviewJobAccount{{Email: testBuildSA, Account: testReviewAccount}}
			},
			want: "review job account",
		},
		{
			name:  "a verifier's address",
			build: testBuildSA,
			authFor: func(cfg *AuthConfig) {
				cfg.VerifierAccounts = []string{testBuildSA}
			},
			want: "verifier",
		},
		{
			name:  "one of the installation's people",
			build: testPersonAccount,
			authFor: func(cfg *AuthConfig) {
				cfg.PersonAccounts = []string{testPersonAccount}
			},
			want: "installation's people",
		},
		{
			name:  "one of the installation's launchers",
			build: testLauncherAccount,
			authFor: func(cfg *AuthConfig) {
				cfg.LauncherAccounts = []string{testLauncherAccount}
			},
			want: "installation's launchers",
		},
		{
			name:  "the orchestrator daemon's account",
			build: testBuildSA,
			authFor: func(cfg *AuthConfig) {
				cfg.OrchestratorAccounts = []string{testBuildSA}
			},
			want: "orchestrator",
		},
		{
			name:  "the coordinator's account",
			build: testBuildSA,
			authFor: func(cfg *AuthConfig) {
				cfg.CoordinatorAccount = testBuildSA
			},
			want: "coordinator",
		},
		{
			// U+212A KELVIN SIGN, as on the verifier list: the build class is
			// the one a deployment derives from the catalog's entries, and an
			// address that is not printable ASCII is not one this service can
			// match a caller's claim against.
			name:  "an address that is not printable ASCII",
			build: "fugaro-builK@aurora-dev.iam.gserviceaccount.com",
			want:  "printable ASCII",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			_, err := NewAuthenticator(buildAuthConfig(f, tc.build, tc.authFor))
			if err == nil {
				t.Fatalf("NewAuthenticator admitted %s as a build identity", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the configuration error is %q, want it to be about the %s the address also is", err, tc.want)
			}
			if strings.Contains(err.Error(), tc.build) {
				t.Errorf("the configuration error is %q, and it carries the address it refused", err)
			}
		})
	}
}

// TestBuildListAloneIsAdmitted is the other direction of the rule above, so
// that no refusal there can be the fixture's own doing: the same configuration
// with nothing else holding the address is one this service must start on.
func TestBuildListAloneIsAdmitted(t *testing.T) {
	f := newFixture(t)
	if _, err := NewAuthenticator(buildAuthConfig(f, testBuildSA, nil)); err != nil {
		t.Fatalf("NewAuthenticator refused a build list that collides with no other class: %v", err)
	}
}

// TestPersonListStaysDisjointInTheOtherDirection: the four checks above are
// about the people list, and the three lists a person may not be in must
// themselves still admit those addresses where their own rules do. An
// installation whose verifier is also a job's account is exactly the
// configuration C3.9f's class is built on (TestVerifierIsNotGatedByTheSharedJobRule),
// so the new rule may not have become a rule about those lists.
func TestPersonListStaysDisjointInTheOtherDirection(t *testing.T) {
	f := newFixture(t)
	cfg := personAuthConfig(f, testPersonAccount, func(cfg *AuthConfig) {
		cfg.VerifierAccounts = []string{testVerifierSA, testJobSA}
		cfg.ReviewJobAccounts = []ReviewJobAccount{{Email: testReviewSA, Account: testReviewAccount}}
	})
	if _, err := NewAuthenticator(cfg); err != nil {
		t.Fatalf("NewAuthenticator refused a verifier that is also a job's account, which is C3.9f's own configuration: %v", err)
	}
}

// buildAuthConfig is the fixture's own configuration with the build list under
// the test's control and, when it gives one, the extra list a case needs — the
// same shape as personAuthConfig, because the two tests differ in the list read
// last and in nothing else.
func buildAuthConfig(f *fixture, build string, extra func(*AuthConfig)) AuthConfig {
	cfg := AuthConfig{
		Project:         testProject,
		FirebaseProject: testFirebase,
		Audience:        testAudience,
		JobAccounts:     []string{testJobSA},
		Keys:            f.keys,
		JobKeys:         f.jobKeys,
		Outcomes:        RTDBOutcomes{DB: f.db},
		BuildAccounts:   []string{build},
		Now:             func() time.Time { return f.now },
	}
	if extra != nil {
		extra(&cfg)
	}
	return cfg
}

// personAuthConfig is the fixture's own configuration with the person list
// under the test's control and, when it gives one, the extra lists a case
// needs — so a case holds one thing and not a whole configuration.
func personAuthConfig(f *fixture, person string, extra func(*AuthConfig)) AuthConfig {
	cfg := AuthConfig{
		Project:           testProject,
		FirebaseProject:   testFirebase,
		Audience:          testAudience,
		JobAccounts:       []string{testJobSA},
		Keys:              f.keys,
		JobKeys:           f.jobKeys,
		Outcomes:          RTDBOutcomes{DB: f.db},
		SharedJobAccounts: []SharedJobAccount{sharedRow()},
		PersonAccounts:    []string{person},
		Now:               func() time.Time { return f.now },
	}
	if extra != nil {
		extra(&cfg)
	}
	return cfg
}
