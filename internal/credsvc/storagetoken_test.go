package credsvc

// The storage token route (RS3, D3601, F18, F20): the credential a run's
// identity is answered with, cut down to its own repository's slice of the runs
// bucket.
//
// The test drives the route with the real minter (downscope over the security
// token service) and a fake transport behind it, so what it pins is the request
// the service would really make: the one rule, its resource, its permissions
// and its condition expression, byte for byte as RS0's spike measured it. The
// root token is the test's own and not the metadata server's, which is the one
// seam a hermetic test needs (Config.StorageRoot).
//
// Everything here is hermetic: the transport is a RoundTripper and no socket is
// opened to anything but the fixture's own 127.0.0.1 server. No value is, or
// looks like, a credential (Convention 2: fakeCred builds every one at run
// time).

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google/downscope"

	"github.com/dimipaun/fugaro/internal/identitywire"
)

// testStorageBucket is the runs bucket the fixture's installation was handed.
// It is a name and not a credential: it is the bucket the service downscopes
// over, and the same value the installation's Terraform sets on the container.
const testStorageBucket = "fugaro-runs-proj-1234"

// stsFake is the security token service, as this package's tests reach it: a
// RoundTripper the real minter posts through, holding what it was sent so a
// test can read the exchange back.
//
// It answers the STS's own JSON, with an expiry the caller names: what a real
// answer carries is an access token and the seconds it lives for, and the
// downscope package reads both into the token the route answers with.
type stsFake struct {
	mu        sync.Mutex
	requests  []*http.Request
	forms     []url.Values
	token     string
	expiresIn int
	status    int
	body      string
}

func (f *stsFake) RoundTrip(r *http.Request) (*http.Response, error) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	form, err := url.ParseQuery(string(raw))
	if err != nil {
		return nil, err
	}
	f.mu.Lock()
	f.requests = append(f.requests, r)
	f.forms = append(f.forms, form)
	status, body := f.status, f.body
	token, expiresIn := f.token, f.expiresIn
	f.mu.Unlock()
	if status != http.StatusOK {
		return &http.Response{
			StatusCode: status,
			Status:     http.StatusText(status),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    r,
		}, nil
	}
	answer, err := json.Marshal(map[string]any{
		"access_token":      token,
		"expires_in":        expiresIn,
		"token_type":        "Bearer",
		"issued_token_type": "urn:ietf:params:oauth:token-type:access_token",
	})
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(answer))),
		Request:    r,
	}, nil
}

// exchange is the one exchange the fake recorded, refused when the service made
// none or more than one.
func (f *stsFake) exchange(t *testing.T) (string, url.Values) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.forms) != 1 {
		t.Fatalf("the service made %d security-token exchanges, want exactly one", len(f.forms))
	}
	return f.requests[0].URL.String(), f.forms[0]
}

// storageSvc is the fixture's service wired for the storage route: the runs
// bucket named and the root token the test's own, with the fake transport
// installed on the call's context where the minter reads its client from
// (oauth2.HTTPClient).
func storageSvc(t *testing.T, rootToken string, sts *stsFake) *svc {
	t.Helper()
	return newSvcWith(t, func(_ *svc, cfg *Config) {
		cfg.RunsBucket = testStorageBucket
		cfg.StorageRoot = func(context.Context) (oauth2.TokenSource, error) {
			return oauth2.StaticTokenSource(&oauth2.Token{
				AccessToken: rootToken,
				TokenType:   "Bearer",
				Expiry:      time.Now().Add(time.Hour),
			}), nil
		}
	})
}

// storageCall drives the route the way the run's own client would: the
// fixture's two identities, and the fake security token service on the
// context.
func storageCall(t *testing.T, s *svc, sts *stsFake, mutate ...func(*http.Request)) (*httptest.ResponseRecorder, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, StorageTokenPath, strings.NewReader(""))
	req.Header.Set("Authorization", "Bearer "+s.jobToken())
	req.Header.Set(HeaderRunIdentity, s.runToken())
	req.Header.Set(HeaderRunJob, s.job)
	for _, m := range mutate {
		m(req)
	}
	req = req.WithContext(context.WithValue(req.Context(), oauth2.HTTPClient, &http.Client{Transport: sts}))
	rec := httptest.NewRecorder()
	s.server.ServeHTTP(rec, req)
	return rec, rec.Body.Bytes()
}

// TestStorageTokenBoundary pins the credential a run is answered with: the
// request the service makes of the security token service, the token it hands
// the run, and the prefixes that token reaches.
func TestStorageTokenBoundary(t *testing.T) {
	slug := testSlug(t, testRepoPath)

	t.Run("the boundary is the four prefixes of the run's own repository", func(t *testing.T) {
		want := "resource.name.startsWith('projects/_/buckets/" + testStorageBucket + "/objects/runs/" + slug + "/') || " +
			"api.getAttribute('storage.googleapis.com/objectListPrefix', '').startsWith('runs/" + slug + "/') || " +
			"resource.name.startsWith('projects/_/buckets/" + testStorageBucket + "/objects/locks/" + slug + "/') || " +
			"api.getAttribute('storage.googleapis.com/objectListPrefix', '').startsWith('locks/" + slug + "/') || " +
			"resource.name.startsWith('projects/_/buckets/" + testStorageBucket + "/objects/tokens/" + slug + "/') || " +
			"api.getAttribute('storage.googleapis.com/objectListPrefix', '').startsWith('tokens/" + slug + "/') || " +
			"resource.name.startsWith('projects/_/buckets/" + testStorageBucket + "/objects/cache2/" + slug + "/') || " +
			"api.getAttribute('storage.googleapis.com/objectListPrefix', '').startsWith('cache2/" + slug + "/')"
		rule := storageBoundaryRule(testStorageBucket, slug)
		if got := rule.AvailableResource; got != "//storage.googleapis.com/projects/_/buckets/"+testStorageBucket {
			t.Errorf("the rule's resource is %q, want the run's own bucket", got)
		}
		if want := []string{"inRole:roles/storage.objectAdmin"}; !slices.Equal(rule.AvailablePermissions, want) {
			t.Errorf("the rule's permissions are %v, want %v", rule.AvailablePermissions, want)
		}
		if rule.Condition == nil {
			t.Fatal("the rule carries no condition: an unconditioned rule reaches every object of the bucket")
		}
		if got := rule.Condition.Expression; got != want {
			t.Errorf("the condition is\n%s\nwant\n%s", got, want)
		}
	})

	t.Run("a sibling repository is refused by the trailing slash", func(t *testing.T) {
		// Two repositories whose slugs share a prefix: repoA-app and
		// repoA-app2. What keeps the first's token off the second's objects is
		// the slash the condition puts after the slug, and nothing else.
		own := storageBoundaryRule(testStorageBucket, "repoa-app").Condition.Expression
		sibling := "repoa-app2"
		if strings.Contains(own, "objects/runs/"+sibling) || strings.Contains(own, "startsWith('runs/"+sibling) {
			t.Fatalf("the condition names the sibling repository too: %s", own)
		}
		// The four roots are the contract's own derivation and not a list this
		// package spells (identitywire.StoragePrefixes): the condition is built
		// from it, the answer names it, and the runner holds what it received to
		// the same list.
		for _, prefix := range identitywire.StoragePrefixes("repoa-app") {
			clause := "objects/" + prefix
			if !strings.Contains(own, clause) {
				t.Errorf("the condition does not name the run's own prefix %q: %s", clause, own)
			}
		}
	})

	t.Run("the exchange is the spike's, and the run is answered its token", func(t *testing.T) {
		root, downscoped := fakeCred(t, "root"), fakeCred(t, "downscoped")
		sts := &stsFake{status: http.StatusOK, token: downscoped, expiresIn: 3600}
		s := storageSvc(t, root, sts)
		rec, body := storageCall(t, s, sts)
		if rec.Code != http.StatusOK {
			t.Fatalf("the route answered %d: %s", rec.Code, body)
		}
		// The answer is no-store: it carries a credential's value, and an
		// intermediary that cached it would hand it to the next caller.
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("the answer's Cache-Control is %q, want no-store", got)
		}
		var ans StorageTokenResponse
		if err := json.Unmarshal(body, &ans); err != nil {
			t.Fatalf("the answer is not this contract's: %v (%s)", err, body)
		}
		if ans.Token != downscoped {
			t.Error("the answer does not carry the token the security token service issued")
		}
		wantPrefixes := []string{
			"runs/" + testSlug(t, testRepoPath) + "/",
			"locks/" + testSlug(t, testRepoPath) + "/",
			"tokens/" + testSlug(t, testRepoPath) + "/",
			"cache2/" + testSlug(t, testRepoPath) + "/",
		}
		if !slices.Equal(ans.Prefixes, wantPrefixes) {
			t.Errorf("the answer's prefixes are %v, want %v", ans.Prefixes, wantPrefixes)
		}
		// RS4 refreshes before this instant, so it is the mint's own expiry and
		// not the service's clock: the fake answered an hour.
		if left := time.Until(ans.ExpiresAt); left < 55*time.Minute || left > 65*time.Minute {
			t.Errorf("the answer expires at %s, which is %s away and not the hour the mint asked for", ans.ExpiresAt, left)
		}

		endpoint, form := sts.exchange(t)
		if endpoint != "https://sts.googleapis.com/v1/token" {
			t.Errorf("the exchange went to %s, want the security token service", endpoint)
		}
		formWant := map[string]string{
			"grant_type":           "urn:ietf:params:oauth:grant-type:token-exchange",
			"subject_token_type":   "urn:ietf:params:oauth:token-type:access_token",
			"requested_token_type": "urn:ietf:params:oauth:token-type:access_token",
			"subject_token":        root,
		}
		for k, v := range formWant {
			if got := form.Get(k); got != v {
				t.Errorf("the exchange's %s is %q, want %q", k, got, v)
			}
		}
		// The options ARE the boundary: what the service asks the security
		// token service to cut the root token down to.
		var opts struct {
			AccessBoundary struct {
				AccessBoundaryRules []downscope.AccessBoundaryRule `json:"accessBoundaryRules"`
			} `json:"accessBoundary"`
		}
		if err := json.Unmarshal([]byte(form.Get("options")), &opts); err != nil {
			t.Fatalf("the exchange's options are not a credential access boundary: %v (%s)", err, form.Get("options"))
		}
		// Two rules: the run's own read-write roots, and the skill store read
		// by name (D4545).
		pinnedRules := []downscope.AccessBoundaryRule{
			storageBoundaryRule(testStorageBucket, testSlug(t, testRepoPath)), storageSkillsRule(testStorageBucket)}
		if len(opts.AccessBoundary.AccessBoundaryRules) != len(pinnedRules) {
			t.Fatalf("the boundary carries %d rules, want %d", len(opts.AccessBoundary.AccessBoundaryRules), len(pinnedRules))
		}
		for i, pinned := range pinnedRules {
			sent := opts.AccessBoundary.AccessBoundaryRules[i]
			if sent.AvailableResource != pinned.AvailableResource || !slices.Equal(sent.AvailablePermissions, pinned.AvailablePermissions) {
				t.Errorf("the requested rule %d is %+v, want %+v", i, sent, pinned)
			}
			if sent.Condition == nil || pinned.Condition == nil || sent.Condition.Expression != pinned.Condition.Expression {
				t.Errorf("the requested condition %d is %+v, want %+v", i, sent.Condition, pinned.Condition)
			}
		}

		lines := auditLines(t, s.audit)
		if len(lines) != 1 {
			t.Fatalf("the issuance wrote %d audit lines, want exactly one: %s", len(lines), s.audit.String())
		}
		line := lines[0]
		if line["purpose"] != PurposeStorageToken || line["status"] != StatusOK {
			t.Errorf("the line is %v/%v, want %s/%s", line["purpose"], line["status"], PurposeStorageToken, StatusOK)
		}
		// The credential a line for this route names is the BUCKET: the one
		// name the service has for what it cut the account's token down to, and
		// a name an operator greps. A tier is none: a bucket is not a model
		// credential of the cascade.
		if line["credential"] != testStorageBucket {
			t.Errorf("the line's credential is %v, want the runs bucket's name", line["credential"])
		}
		if line["tier"] != "" {
			t.Errorf("the line carries tier %v, and a storage token is spent on no model call", line["tier"])
		}
		if line["run"] != s.run || line["repository"] != s.slug {
			t.Errorf("the line names run/repository %v/%v, want the verified run's %s/%s", line["run"], line["repository"], s.run, s.slug)
		}
		if line["job"] != s.job || line["caller"] == "" {
			t.Errorf("the line names job/caller %v/%v, want the reported job and the verified account", line["job"], line["caller"])
		}
		// No line, no log and no answer carries the root token: the whole
		// reason this route exists is that the run never holds it.
		for _, leaked := range []string{s.audit.String(), s.logs.String(), string(body)} {
			if strings.Contains(leaked, root) {
				t.Error("a value of the account's own token reached a line, a log or the answer")
			}
		}
	})

	t.Run("a refusal is one audit line, and names no credential's value", func(t *testing.T) {
		root := fakeCred(t, "root")
		sts := &stsFake{status: http.StatusForbidden, body: `{"error":"nope"}`}
		s := storageSvc(t, root, sts)
		rec, body := storageCall(t, s, sts)
		if rec.Code != http.StatusUnavailableForLegalReasons && rec.Code != http.StatusServiceUnavailable {
			t.Errorf("the route answered %d, want the service being unable to answer: %s", rec.Code, body)
		}
		e := refusal(t, rec.Code, body)
		if e.Error != ErrorStateUnavailable {
			t.Errorf("the refusal is %q, want %q", e.Error, ErrorStateUnavailable)
		}
		lines := auditLines(t, s.audit)
		if len(lines) != 1 {
			t.Fatalf("the refusal wrote %d audit lines, want exactly one: %s", len(lines), s.audit.String())
		}
		if got := lines[0]["status"]; got != ErrorStateUnavailable {
			t.Errorf("the line's status is %v, want %v", got, ErrorStateUnavailable)
		}
		if got := lines[0]["purpose"]; got != PurposeStorageToken {
			t.Errorf("the line's purpose is %v, want %v", got, PurposeStorageToken)
		}
		for _, leaked := range []string{s.audit.String(), s.logs.String(), e.Message, string(body)} {
			if strings.Contains(leaked, root) {
				t.Error("a refusal repeated the account's own token")
			}
		}
	})

	t.Run("an installation with no bucket answers no storage token", func(t *testing.T) {
		sts := &stsFake{status: http.StatusOK, token: fakeCred(t, "downscoped"), expiresIn: 3600}
		s := newSvcWith(t, func(_ *svc, cfg *Config) {
			cfg.RunsBucket = ""
			cfg.StorageRoot = func(context.Context) (oauth2.TokenSource, error) {
				t.Fatal("the service read the account's own token for a route it cannot serve")
				return nil, nil
			}
		})
		rec, body := storageCall(t, s, sts)
		e := refusal(t, rec.Code, body)
		if e.Error != ErrorStateUnavailable {
			t.Errorf("the refusal is %q, want %q", e.Error, ErrorStateUnavailable)
		}
		sts.mu.Lock()
		made := len(sts.forms)
		sts.mu.Unlock()
		if made != 0 {
			t.Errorf("the service minted %d tokens for an installation it cannot serve", made)
		}
		if lines := auditLines(t, s.audit); len(lines) != 1 {
			t.Fatalf("the refusal wrote %d audit lines, want exactly one: %s", len(lines), s.audit.String())
		}
	})
}

// storageExchanges is how many security-token exchanges the fake recorded,
// without the one-exchange assertion exchange makes: a test that is pinning
// "no token was minted" reads the count and not the exchange.
func storageExchanges(sts *stsFake) int {
	sts.mu.Lock()
	defer sts.mu.Unlock()
	return len(sts.forms)
}

// TestStorageTokenRechecksThePublishedAdmission pins R3 on this route (D3740,
// D3741). The route read no policy at all before this: the installation's table
// was the whole gate, so a repository an operator removed from the project's
// allow_repos kept being answered a bucket token until its run ended. The three
// answers are the acceptance's own: a repository the published list no longer
// admits is refused and no exchange is made; a policy that cannot be read is the
// service's failure and is answered as unavailable, never as a verdict; and a
// project that publishes no policy keeps the table's answer (R5, phase 1).
func TestStorageTokenRechecksThePublishedAdmission(t *testing.T) {
	claim := func(c map[string]any) { c["frp"] = testRepo }

	t.Run("a repository the published list no longer admits is refused", func(t *testing.T) {
		root := fakeCred(t, "root")
		sts := &stsFake{status: http.StatusOK, token: fakeCred(t, "downscoped"), expiresIn: 3600}
		s := storageSvc(t, root, sts)
		s.policy.shared = decodeTestPolicy(t, testPolicyDocAllowRepos(
			`["`+testOtherRepo+`"]`,
			`"default": {"allow_repos": ["`+testRepo+`"]}, "`+testAccount+`": {"allow_repos": ["`+testRepo+`"]}`))
		rec, body := storageCall(t, s, sts, func(r *http.Request) {
			r.Header.Set(HeaderRunIdentity, s.runToken(claim))
		})
		if rec.Code != StatusUnverified {
			t.Fatalf("the route answered %d, want %d: %s", rec.Code, StatusUnverified, body)
		}
		if e := refusal(t, rec.Code, body); e.Error != ErrorUnverifiedRunIdentity {
			t.Errorf("the refusal is %q, want %q", e.Error, ErrorUnverifiedRunIdentity)
		}
		if made := storageExchanges(sts); made != 0 {
			t.Errorf("the service minted %d tokens for a repository the project does not admit", made)
		}
		lines := auditLines(t, s.audit)
		if len(lines) != 1 {
			t.Fatalf("the refusal wrote %d audit lines, want exactly one: %s", len(lines), s.audit.String())
		}
		if got := lines[0]["purpose"]; got != PurposeStorageToken {
			t.Errorf("the line's purpose is %v, want %v", got, PurposeStorageToken)
		}
	})

	t.Run("an unreadable policy is answered as unavailable, and no token is minted", func(t *testing.T) {
		root := fakeCred(t, "root")
		sts := &stsFake{status: http.StatusOK, token: fakeCred(t, "downscoped"), expiresIn: 3600}
		s := storageSvc(t, root, sts)
		s.policy.sharedErr = errors.New("the policy database could not be read")
		rec, body := storageCall(t, s, sts, func(r *http.Request) {
			r.Header.Set(HeaderRunIdentity, s.runToken(claim))
		})
		if rec.Code != StatusUnavailable {
			t.Fatalf("the route answered %d, want %d: %s", rec.Code, StatusUnavailable, body)
		}
		e := refusal(t, rec.Code, body)
		if e.Error != ErrorStateUnavailable {
			t.Errorf("the refusal is %q, want %q", e.Error, ErrorStateUnavailable)
		}
		if made := storageExchanges(sts); made != 0 {
			t.Errorf("the service minted %d tokens under a policy it could not read", made)
		}
		lines := auditLines(t, s.audit)
		if len(lines) != 1 {
			t.Fatalf("the refusal wrote %d audit lines, want exactly one: %s", len(lines), s.audit.String())
		}
		if got := lines[0]["status"]; got != ErrorStateUnavailable {
			t.Errorf("the line's status is %v, want %v", got, ErrorStateUnavailable)
		}
	})

	t.Run("a project that publishes no policy admits no repository", func(t *testing.T) {
		root, downscoped := fakeCred(t, "root"), fakeCred(t, "downscoped")
		sts := &stsFake{status: http.StatusOK, token: downscoped, expiresIn: 3600}
		s := storageSvc(t, root, sts)
		s.policy.sharedFound = false
		rec, body := storageCall(t, s, sts, func(r *http.Request) {
			r.Header.Set(HeaderRunIdentity, s.runToken(claim))
		})
		// The table that answered the admission in phase 1 is gone (T8, R5),
		// so with no allow_repos published there is nothing to mint under.
		if rec.Code != StatusUnverified {
			t.Fatalf("the route answered %d, want %d: %s", rec.Code, StatusUnverified, body)
		}
		if e := refusal(t, rec.Code, body); e.Error != ErrorUnverifiedRunIdentity {
			t.Errorf("the refusal is %q, want %q", e.Error, ErrorUnverifiedRunIdentity)
		}
		if made := storageExchanges(sts); made != 0 {
			t.Errorf("the service made %d exchanges under a policy that admits nothing, want none", made)
		}
	})

	t.Run("a run of the release behind whose repository the project dropped", func(t *testing.T) {
		// The same check on the release-behind path (R1, R3): no claim set and
		// no signed name, so the table's name is the one there is — and it is
		// held to the project's published admission too, so a repository taken
		// out of allow_repos stops being served a boundary token to a run
		// already in flight.
		root := fakeCred(t, "root")
		sts := &stsFake{status: http.StatusOK, token: fakeCred(t, "downscoped"), expiresIn: 3600}
		s := storageSvc(t, root, sts)
		s.policy.shared.AllowRepos = []string{testOtherRepo}
		rec, body := storageCall(t, s, sts)
		if rec.Code != StatusUnverified {
			t.Fatalf("the route answered %d, want %d: %s", rec.Code, StatusUnverified, body)
		}
		if e := refusal(t, rec.Code, body); e.Error != ErrorUnverifiedRunIdentity {
			t.Errorf("the refusal is %q, want %q", e.Error, ErrorUnverifiedRunIdentity)
		}
		if made := storageExchanges(sts); made != 0 {
			t.Errorf("the service minted %d tokens for a repository the project does not admit", made)
		}
		lines := auditLines(t, s.audit)
		if len(lines) != 1 {
			t.Fatalf("the refusal wrote %d audit lines, want exactly one: %s", len(lines), s.audit.String())
		}
		if got := lines[0]["purpose"]; got != PurposeStorageToken {
			t.Errorf("the line's purpose is %v, want %v", got, PurposeStorageToken)
		}
	})
}

// TestStorageTokenSkillsReadOnly: the skill store rule reads objects under
// fugaro/skills/ by name and nothing more. objectViewer cannot write, the
// condition carries no list clause, and the read-write rule still names only
// the run's own roots (D4545, F4).
func TestStorageTokenSkillsReadOnly(t *testing.T) {
	rule := storageSkillsRule(testStorageBucket)
	if want := []string{"inRole:roles/storage.objectViewer"}; !slices.Equal(rule.AvailablePermissions, want) {
		t.Errorf("the skills rule's permissions are %v, want %v", rule.AvailablePermissions, want)
	}
	if rule.AvailableResource != "//storage.googleapis.com/projects/_/buckets/"+testStorageBucket {
		t.Errorf("the skills rule's resource is %q", rule.AvailableResource)
	}
	want := "resource.name.startsWith('projects/_/buckets/" + testStorageBucket + "/objects/fugaro/skills/')"
	if rule.Condition == nil || rule.Condition.Expression != want {
		t.Fatalf("the skills condition is %+v, want %s", rule.Condition, want)
	}
	if strings.Contains(rule.Condition.Expression, "objectListPrefix") {
		t.Error("the skills rule can list the store")
	}
	own := storageBoundaryRule(testStorageBucket, "repoa-app").Condition.Expression
	if strings.Contains(own, "fugaro/") {
		t.Errorf("the read-write rule reaches fugaro/: %s", own)
	}
}
