package credsvc

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// orchestratorVerifySvc is an installation with a verifier and the orchestrator
// on their own lists, so an admission names the class it came from.
func orchestratorVerifySvc(t *testing.T) *svc {
	t.Helper()
	return verifySvc(t, []string{testVerifierSA}, orchestratorAdmitted(t))
}

func TestVerifyAdmitsTheOrchestrator(t *testing.T) {
	s := orchestratorVerifySvc(t)
	digest := testDigest(t, "orchestrator")
	signature := signFor(t, s.slug, s.run, digest)

	resp, body := s.verifyTokens(t, verifyBody(testReviewAccount, s.run, s.slug, digest, signature), s.orchestratorToken())
	verifyValid(t, resp, body, true)
	lines := parseAuditLines(t, s.audit.String())
	if len(lines) != 1 {
		t.Fatalf("the verify wrote %d audit lines, want exactly one", len(lines))
	}
	checkAuditShape(t, lines[0])
	for field, want := range map[string]string{
		"caller":     testOrchestratorSA,
		"credential": config.ReviewSigningKeySecret(testReviewAccount),
		"purpose":    PurposeReviewVerify,
		"status":     StatusOK,
	} {
		if got := lines[0][field]; got != want {
			t.Errorf("%s = %v, want %q", field, got, want)
		}
	}

	resp, body = s.verifyTokens(t, verifyBody(testReviewAccount, s.run+"x", s.slug, digest, signature), s.orchestratorToken())
	verifyValid(t, resp, body, false)

	resp, body = s.verifyCall(t, verifyBody(testReviewAccount, s.run, s.slug, digest, signature))
	verifyValid(t, resp, body, true)
}

// The verifier list does not hold the orchestrator: only its own list admits it,
// and only on a token minted for this service.
func TestVerifyAdmitsTheOrchestratorByItsOwnListOnly(t *testing.T) {
	for name, tc := range map[string]struct {
		svc *svc
		tok func(*svc) string
	}{
		"no orchestrator configured": {verifySvc(t, []string{testVerifierSA}), func(s *svc) string { return s.orchestratorToken() }},
		"gcloud's own audience": {orchestratorVerifySvc(t), func(s *svc) string {
			return s.orchestratorToken(func(c map[string]any) { c["aud"] = GcloudAudience })
		}},
		"a person":     {orchestratorVerifySvc(t), func(s *svc) string { return s.personToken(testPersonAccount) }},
		"a coding job": {orchestratorVerifySvc(t), func(s *svc) string { return s.jobToken() }},
	} {
		t.Run(name, func(t *testing.T) {
			s := tc.svc
			digest := testDigest(t, "refused")
			resp, body := s.verifyTokens(t, verifyBody(testReviewAccount, s.run, s.slug, digest, signFor(t, s.slug, s.run, digest)), tc.tok(s))
			if resp.StatusCode != StatusUnverified {
				t.Fatalf("the answer is %d, want %d: %s", resp.StatusCode, StatusUnverified, body)
			}
			if got := refusal(t, resp.StatusCode, body); got.Error != ErrorUnverifiedJobIdentity {
				t.Errorf("the refusal is %q, want %q", got.Error, ErrorUnverifiedJobIdentity)
			}
			if s.audit.Len() != 0 || s.src.readCount() != 0 {
				t.Errorf("a refused caller left a line (%q) or read the bundle (%d)", s.audit.String(), s.src.readCount())
			}
		})
	}
}

// A daemon that can ask about a signature must never be able to make one.
func TestVerifyAdmitsTheOrchestratorAndNoOtherRunRouteDoes(t *testing.T) {
	s := orchestratorVerifySvc(t)
	for path, body := range map[string]string{
		SignPath:            signBody(testDigest(t, "sign")),
		MintPath:            `{"app_id":"` + testAppID + `"}`,
		MessagesPath:        `{}`,
		WorkflowSecretsPath: `{}`,
		StorageTokenPath:    `{}`,
		BuildTokenPath:      `{}`,
		PersonActPath:       `{}`,
		PersonCheckPath:     `{}`,
		CredentialReadyPath: `{}`,
	} {
		for name, headers := range map[string]map[string]string{
			"bare":                  nil,
			"with a run's identity": {HeaderRunIdentity: s.runToken(), HeaderRunJob: s.job},
		} {
			req, err := http.NewRequest(http.MethodPost, s.http.URL+path, strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+s.orchestratorToken())
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			resp, err := s.http.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != StatusUnverified {
				t.Errorf("%s, %s: HTTP %d, want %d: %s", path, name, resp.StatusCode, StatusUnverified, raw)
			}
		}
	}
	if marks := s.signMarks(t); len(marks) != 0 {
		t.Errorf("the orchestrator's sign attempt took a mark: %v", marks)
	}
}
