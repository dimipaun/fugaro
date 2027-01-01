// Package token gives a run its Firebase identity (design m9 §6.4, R5).
//
// The credentials service mints a per-run custom token with IAM Credentials
// signJwt, signing as a service account that holds no roles (MintAt), and hands
// it to the one execution that asked for it over the ticket route; the launcher
// holds no way to mint (LM18). The runner trades the ticket's token for an ID
// token and a refresh token (Exchange), and the Session keeps the ID token
// fresh through Secure Token, which keeps the uid and the claims, and hands the
// live ID token to internal/rtdb.
//
// Security posture. A token acts as one run: its uid is r~<slug>~<run> and
// the database rules read fs, fr, fx, fp and rb from it. So:
//   - nothing here ever puts a token or the API key in an error, a log line
//     or a String(); errors carry a fixed text, a status and, at most, the
//     server's upper-case error code;
//   - every secret is handed to Config.Register (the runner's redactor)
//     before the first network call that carries it, and again for each ID
//     token a refresh issues;
//   - a token is only used for the run its claims name, and the ID
//     token the server returns must carry the same uid and claims as the
//     custom token, otherwise it is refused;
//   - the credentials of the signer (the signJwt caller) are an oauth2
//     token source supplied by the caller; this package never looks for
//     credentials of its own.
package token

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	// ErrUnavailable is a network failure, a 5xx or a 429 from Google: the
	// caller's grace clock (R6) runs, nothing was decided.
	ErrUnavailable = errors.New("budget token: backend unavailable")
	// ErrTokenExpired means the custom token is past its exp (it was minted
	// more than an hour ago): the run halts budget_token_expired.
	ErrTokenExpired = errors.New("budget token: expired")
	// ErrTokenInvalid means Google refused the custom token or the API key
	// (not a transient failure) or the token is not a well formed JWT.
	ErrTokenInvalid = errors.New("budget token: invalid")
	// ErrTokenMismatch means a token or an answer names another run or
	// carries other claims than the ones expected. It is never retried.
	ErrTokenMismatch = errors.New("budget token: names another run or carries other claims")
	// ErrRevoked means a refresh was refused permanently (the user was
	// deleted or disabled, the refresh token is no longer valid).
	ErrRevoked = errors.New("budget token: identity revoked")
	// ErrNoToken means the run's ticket does not exist or could not be read:
	// never written, removed (a failed launch's cleanup, the lifecycle rule), or
	// refused, which GCS answers like a missing object.
	ErrNoToken = errors.New("budget token: no token object")
	// ErrNotMinter means the caller may not sign as the signer (403): it
	// lacks the fugaroTokenMinter role on it.
	ErrNotMinter = errors.New("budget token: not allowed to sign as the token signer")
)

const (
	// Audience is the aud a custom token must carry.
	Audience = "https://identitytoolkit.googleapis.com/google.identity.identitytoolkit.v1.IdentityToolkit"
	// Lifetime is how long a custom token is valid (Firebase's maximum).
	Lifetime = time.Hour

	maxUIDBytes  = 128
	maxFieldLen  = 200
	maxBodyBytes = 1 << 20
	httpTimeout  = 30 * time.Second

	// MaxPRs is the most pull requests one identity may name (fpr). It is the
	// same bound task.Spec validation holds review_prs to (internal/task):
	// that is where a launch's own input is refused, and this is where the
	// claim that reaches the signer is, so a task that got past the spec's
	// rule cannot mint a claim it would have refused.
	MaxPRs = 4
	// MaxContextRepos is the most context repositories one identity may name
	// (fcr), held to task.MaxContextRepos's bound for the same reason MaxPRs
	// is held to the review_prs rule: the claim the signer sees is refused
	// here even when the task's own validation was bypassed.
	MaxContextRepos = 5
	// MaxClaimsBytes is the most bytes a custom token's developer claims may
	// take. Firebase refuses a custom token whose claims are over 1000 bytes
	// ("Claims must be less than or equal to 1000 bytes"), and it refuses it
	// at the exchange — in the run, an hour after the launcher was told the
	// launch succeeded. The launcher measures the set it is about to sign
	// (ClaimsSize) and refuses the launch instead, where the person is still
	// there to drop what made it too big.
	MaxClaimsBytes = 1000
)

// ClaimBranch, ClaimPRs, ClaimContextRepos, ClaimWorkflow, ClaimPurpose,
// ClaimProfileJob and ClaimRepo are the wire names of the branch,
// pull-request, context-repository, workflow, purpose, profile-job and
// repository claims (fb, fpr, fcr, fw, fpu, fpj and frp). They are exported
// because the credentials service reads this same wire (internal/credsvc): one
// literal on both sides, so a rename on one side cannot pass both suites. The
// profile job is fpj and not fp: fp is the Fugaro project's claim, and the two
// are different facts.
const (
	ClaimBranch       = "fb"
	ClaimPRs          = "fpr"
	ClaimContextRepos = "fcr"
	ClaimWorkflow     = "fw"
	ClaimPurpose      = "fpu"
	ClaimProfileJob   = "fpj"
	// ClaimRepo is the canonical repository the run belongs to (frp), the
	// "<provider>/<owner>/<name>" its slug hashes to (projectpolicy.Canonical,
	// task.Slug). The issuer signs it once it has validated the name (D3740),
	// and the credentials service reads it back to resolve a run's repository
	// without its table. It sits beside fs, the slug, which stays the
	// data-isolation key.
	ClaimRepo = "frp"
	// ClaimTaskDigest is the digest of the task.json the service checked at the
	// launch (ftd, task.Digest's form).
	ClaimTaskDigest = "ftd"
)

var taskDigestRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// ValidTaskDigest reports whether s is a digest as task.Digest writes it.
func ValidTaskDigest(s string) bool { return taskDigestRE.MatchString(s) }

// PurposeCode and PurposeReview are the two things a run can be for, and they
// are the values of the purpose claim (fpu, RS7): a run codes, or it reviews.
// They are declared here because the signer is what applies their rules — the
// read-only rule below is one of them — and the run-scope contract's own
// Purpose constants are these two values, typed (internal/identitywire, which
// reads this wire and so cannot be imported back here).
const (
	PurposeCode   = "code"
	PurposeReview = "review"
)

// Claims are the facts a run's token proves (R5).
type Claims struct {
	Slug string    // fs: the repository slug
	Run  string    // fr: the run id
	FX   time.Time // fx: when the identity stops being honoured by the rules
	FP   string    // fp: the Fugaro project (must equal /fugaro/project)
	RB   string    // rb: requested_by, the launcher's own identity
	// Branch is the branch the run may push (fb): fugaro/<run id> on a first
	// run, the branch it continues on a follow-up. Empty on a review or
	// artifact run, which pushes nothing, and on every identity a launcher
	// minted before this claim existed — such a token stays valid and reads
	// back empty.
	Branch string
	// PRs are the pull requests the run may write (fpr): the one a follow-up
	// continues, or the one to four a review run reviews. Empty when the run
	// writes no pull request.
	PRs []int
	// ContextRepos are the repositories this run reads and never writes
	// (fcr, plan task C5a): the list the launcher recorded on the task, in
	// the claim the credentials service reads — the service cannot read the
	// task, and the task object is writable by the job, so the identity is
	// the half a service may trust. Empty on every other run, and on every
	// identity a launcher minted before this claim existed — such a token
	// stays valid and reads back empty, exactly as Branch's own note says.
	ContextRepos []string
	// Workflow is the workflow the run implements (fw, RS7): it decides which
	// of the repository's declared workflow secrets the run may fetch, which
	// the job a run of an earlier release was in carried and a profile job
	// cannot. Empty on every identity a launcher minted before this claim
	// existed, which is a run served nothing under that contract rather than a
	// run served its repository's default workflow.
	Workflow string
	// Purpose is whether the run codes or reviews (fpu, RS7), in the two
	// spellings this package declares (PurposeCode and PurposeReview), which
	// are the run-scope contract's own. The git token's permission set is
	// chosen by it and by nothing else.
	//
	// A claim set that names the code purpose must name the branch the run
	// pushes: a launcher with read access only — an ask that names no branch,
	// which is a review, an artifact and an evaluate launch alike — is refused
	// the code purpose here, and it is refused HERE because the signer's rules
	// are applied where the claims are signed: at the ticket route, before the
	// launch is told its run exists, and at the launcher's own local mint.
	Purpose string
	// ProfileJob is the job the launcher landed the run on (fpj, RS7), as the
	// job-name contract derives it — `fugaro-p-<profile>-<entry>` — and it is
	// empty on a run whose launcher named none: a per-account job of the
	// release behind, whose placement is that job's own. It is the LAUNCHER's
	// word and not the service's observation (one service account serves every
	// profile job), and a name is written and never parsed back.
	ProfileJob string
	// Repo is the canonical repository the run belongs to (frp, D3740):
	// "<provider>/<owner>/<name>", projectpolicy.Canonical's form, as the
	// issuer validated and signed it (internal/credsvc's ValidateRepoClaim).
	// It is the name the credentials service resolves a run's repository from
	// once its table is gone, next to fs, the slug it hashes to.
	//
	// It is omitempty so an identity that carries no name is the record every
	// earlier release wrote, which a reader of that release still decodes (an
	// old service instance refuses a record that carries one, which is the skew
	// the issuer's release notes). It is empty on every identity a launcher
	// minted before this claim existed and on one whose issuer had no validated
	// name to sign — such a token stays valid and reads back empty, exactly as
	// Branch's own note says, and the service falls back to its table for it.
	Repo string `json:"Repo,omitempty"`
	// TaskDigest is the digest of the task.json the launch was checked against
	// (ftd); empty means not stated. It is never in the stored record, which a
	// service one release behind decodes strictly: it waits on the launch mark.
	TaskDigest string `json:"-"`
}

// UID is the Firebase uid of the run: r~<slug>~<run>.
func (c Claims) UID() string { return UID(c.Slug, c.Run) }

// UID returns the Firebase uid of a run.
func UID(slug, run string) string { return "r~" + slug + "~" + run }

// ValidSegment reports whether s may be a slug or run id inside a uid and an
// object path: non-empty, no '~' (the uid separator: slug "a~b" with run "c"
// must not collide with slug "a" and run "b~c"), no '/', no control or space.
// It is exported because the credentials service re-checks the uid of a run
// identity it is handed (internal/credsvc), and the rule it must apply there
// is this one, not a copy of it.
func ValidSegment(s string) bool {
	if s == "" || len(s) > maxFieldLen || s == "." || s == ".." || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r == '~' || r == '/' || r == '\\' || unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

// claimSet is the developer claims of this identity: the map under "claims" in
// the custom token, and the object Firebase's own byte bound is on. It is built
// in one place because two readers need exactly the same bytes — MintAt, which
// signs them, and ClaimsSize, which measures them before the launcher asks for
// a signature (MaxClaimsBytes).
//
// A claim a run does not have is not written at all: fb and fpr are written only
// when the run pushes or writes a pull request, and fcr only when the launch
// named a context repository, so a run with none of them mints the claim set
// every earlier release minted.
func (c Claims) claimSet() map[string]any {
	extra := map[string]any{
		"fs": c.Slug, "fr": c.Run, "fx": c.FX.UnixMilli(), "fp": c.FP, "rb": c.RB,
	}
	if c.Branch != "" {
		extra[ClaimBranch] = c.Branch
	}
	if len(c.PRs) > 0 {
		extra[ClaimPRs] = c.PRs
	}
	if len(c.ContextRepos) > 0 {
		extra[ClaimContextRepos] = c.ContextRepos
	}
	if c.Workflow != "" {
		extra[ClaimWorkflow] = c.Workflow
	}
	if c.Purpose != "" {
		extra[ClaimPurpose] = c.Purpose
	}
	if c.ProfileJob != "" {
		extra[ClaimProfileJob] = c.ProfileJob
	}
	if c.Repo != "" {
		extra[ClaimRepo] = c.Repo
	}
	if c.TaskDigest != "" {
		extra[ClaimTaskDigest] = c.TaskDigest
	}
	return extra
}

// ClaimsSize is the number of bytes c's developer claims take once encoded, the
// figure Firebase's bound is on (MaxClaimsBytes): json.Marshal's own bytes of
// claimSet, which is exactly what MintAt puts under "claims" in the payload it
// signs. It is exported so the launcher can refuse a launch whose claim set
// would be refused at the exchange, where no one could act on it — and so a
// test can state the bound without minting.
func ClaimsSize(c Claims) int {
	data, err := json.Marshal(c.claimSet())
	if err != nil {
		// The map holds only strings, numbers and slices of strings, so this
		// is unreachable; a caller that got it would be measuring nothing.
		return 0
	}
	return len(data)
}

// ValidateAt holds a claim set to the rules this package signs it under: the
// bounds on its lists, the shape of every value that reaches the wire, the
// window fx has to fall in, and the read-only rule the purpose claim carries.
//
// It is exported because the runner re-checks the identity it was handed
// (internal/runner): the claims of a run's identity arrive as a token, and a
// token is bytes another writer can put in a job's environment, so the run
// holds what it reads back to the rules the signer applied — the same rules and
// not a copy of them.
func (c Claims) ValidateAt(now time.Time) error {
	for _, n := range c.PRs {
		if n <= 0 {
			return errors.New("budget token: a pull request claim must be a positive number")
		}
	}
	switch {
	case len(c.PRs) > MaxPRs:
		return fmt.Errorf("budget token: the identity names more than %d pull requests", MaxPRs)
	case len(c.ContextRepos) > MaxContextRepos:
		return fmt.Errorf("budget token: the identity names more than %d context repositories", MaxContextRepos)
	case !utf8.ValidString(c.Slug) || !utf8.ValidString(c.Run) || !utf8.ValidString(c.FP) || !utf8.ValidString(c.RB) || !utf8.ValidString(c.Branch) || !utf8.ValidString(c.Workflow) || !utf8.ValidString(c.Purpose) || !utf8.ValidString(c.ProfileJob):
		return errors.New("budget token: a claim is not valid UTF-8")
	case !validClaimStrings(c.ContextRepos):
		return errors.New("budget token: invalid context repository claim")
	case c.Branch != "" && (len(c.Branch) > maxFieldLen || strings.ContainsFunc(c.Branch, unicode.IsControl)):
		return errors.New("budget token: invalid branch claim")
	case c.Workflow != "" && (len(c.Workflow) > maxFieldLen || strings.ContainsFunc(c.Workflow, unicode.IsControl)):
		// The workflow's own shape is the repository's to declare
		// (config.WorkflowNameRE) and is not held here: this package must not
		// import that world to hold a claim to it. What is refused is what must
		// never reach a signed payload — a value past a field's bound and text
		// a log line or a JSON document cannot carry.
		return errors.New("budget token: invalid workflow claim")
	case c.ProfileJob != "" && (len(c.ProfileJob) > maxFieldLen || strings.ContainsFunc(c.ProfileJob, unicode.IsControl)):
		return errors.New("budget token: invalid job-shape job claim")
	case c.Purpose != "" && c.Purpose != PurposeCode && c.Purpose != PurposeReview:
		// A run codes or it reviews (PurposeCode, PurposeReview): a claim set
		// naming a third purpose is refused rather than signed and left to a
		// reader's guess at which set it meant.
		return fmt.Errorf("budget token: the purpose claim is not one a run has (%s or %s)", PurposeCode, PurposeReview)
	case c.Purpose == PurposeCode && c.Branch == "":
		// The read-only rule (RS7, F26): a coding run pushes its branch, so an
		// identity that names the code purpose and no branch is the ask of a
		// launcher that holds read access only — a review, an artifact or an
		// evaluate launch — and it is refused rather than signed and answered
		// with the write set its launch may not have.
		return errors.New("budget token: the identity names the code purpose and no branch, and a launcher with read access only is not a coding run")
	case c.TaskDigest != "" && !ValidTaskDigest(c.TaskDigest):
		return errors.New("budget token: invalid task digest claim")
	case !ValidSegment(c.Slug):
		return errors.New("budget token: invalid slug")
	case !ValidSegment(c.Run):
		return errors.New("budget token: invalid run id")
	case len(c.UID()) > maxUIDBytes:
		return errors.New("budget token: the uid is longer than 128 bytes")
	case c.FP == "" || len(c.FP) > maxFieldLen || strings.ContainsFunc(c.FP, unicode.IsControl):
		return errors.New("budget token: invalid project claim")
	case c.RB == "" || len(c.RB) > maxFieldLen || strings.ContainsFunc(c.RB, unicode.IsControl):
		return errors.New("budget token: invalid requested_by claim")
	case !c.FX.After(now):
		return errors.New("budget token: fx must be in the future")
	case c.FX.After(now.Add(30 * 24 * time.Hour)):
		return errors.New("budget token: fx is more than 30 days away")
	}
	return nil
}

// validClaimStrings reports whether every element of a claim that is a list of
// strings is one this package will put on the wire: non-empty, at most
// maxFieldLen bytes, valid UTF-8 and holding no control character. It is not
// the *shape* of a context repository — that rule is task.ContextReposProblem's
// and is applied where the value is read from a person (the launcher and
// Spec.Validate), because this package must not import internal/task's whole
// world to hold a claim to it. What is refused here is what must never reach a
// signed payload whatever the value meant: an empty element, a value past a
// field's bound, and text a log line or a JSON document cannot carry.
func validClaimStrings(vals []string) bool {
	for _, v := range vals {
		if v == "" || len(v) > maxFieldLen || !utf8.ValidString(v) || strings.ContainsFunc(v, unicode.IsControl) {
			return false
		}
	}
	return true
}

// ClaimStrings reads a claim that is a JSON array of strings, like fcr; it is
// false for anything else, including an element that is not a string, so no
// caller reads a claim it cannot parse as an empty one. It is exported because
// the credentials service reads this same wire (internal/credsvc), and what the
// claim may hold is one rule held in one place (ClaimInts is the same
// arrangement).
func ClaimStrings(m map[string]any, k string) ([]string, bool) {
	arr, ok := m[k].([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(arr))
	for _, el := range arr {
		s, ok := el.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// parseJWT decodes the payload of a JWT WITHOUT verifying it (Google does);
// it is for reading claims we minted or were issued.
func parseJWT(tok string) (map[string]any, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, fmt.Errorf("%w: not a JWT", ErrTokenInvalid)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return nil, fmt.Errorf("%w: bad payload encoding", ErrTokenInvalid)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("%w: bad payload", ErrTokenInvalid)
	}
	return out, nil
}

func claimString(m map[string]any, k string) string { s, _ := m[k].(string); return s }

func claimInt(m map[string]any, k string) (int64, bool) {
	n, ok := m[k].(json.Number)
	if !ok {
		return 0, false
	}
	v, err := n.Int64()
	return v, err == nil
}

// ClaimInts reads a claim that is a JSON array of whole numbers, like fpr; it
// is false for anything else, including an element that is not a whole number,
// so no caller reads a claim it cannot parse as an empty one. It is exported
// because the credentials service reads this same wire (internal/credsvc), and
// what the claim may hold is one rule held in one place (ValidSegment is the
// same arrangement).
func ClaimInts(m map[string]any, k string) ([]int, bool) {
	arr, ok := m[k].([]any)
	if !ok {
		return nil, false
	}
	out := make([]int, 0, len(arr))
	for _, el := range arr {
		n, ok := el.(json.Number)
		if !ok {
			return nil, false
		}
		v, err := n.Int64()
		if err != nil {
			return nil, false
		}
		out = append(out, int(v))
	}
	return out, true
}

// sameRun reports whether got (the payload of a token) names the run and
// carries the claims of want, which is the payload of the custom token.
func sameIdentity(got, want map[string]any) bool {
	uid := claimString(want, "uid")
	if uid == "" {
		return false
	}
	// Whichever of user_id and sub the token carries must be the uid, and at
	// least one must be there.
	uidGot, subGot := claimString(got, "user_id"), claimString(got, "sub")
	if (uidGot == "" && subGot == "") || (uidGot != "" && uidGot != uid) || (subGot != "" && subGot != uid) {
		return false
	}
	extra, _ := want["claims"].(map[string]any)
	if len(extra) == 0 {
		return false
	}
	for k, v := range extra {
		if fmt.Sprint(got[k]) != fmt.Sprint(v) {
			return false
		}
	}
	return true
}

// httpDo performs one request and returns the status and a bounded body. A
// transport failure is ErrUnavailable with no URL (it can hold the API key)
// and no cause text; a cancelled context is returned as itself.
func httpDo(ctx context.Context, c *http.Client, method, u, contentType string, body []byte, hdr http.Header) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return 0, nil, errors.New("budget token: building the request failed")
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	resp, err := c.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		var ne net.Error
		why := "request failed"
		if errors.As(err, &ne) && ne.Timeout() {
			why = "timed out"
		}
		return 0, nil, fmt.Errorf("%w: %s", ErrUnavailable, why)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, ctx.Err()
		}
		return 0, nil, fmt.Errorf("%w: reading the answer failed", ErrUnavailable)
	}
	return resp.StatusCode, data, nil
}

// newHTTPClient returns c, or a default client; either way it never follows a
// redirect (a custom token must not be resent to a Location).
func newHTTPClient(c *http.Client) *http.Client {
	var out http.Client
	if c != nil {
		out = *c
	}
	if out.Timeout == 0 {
		out.Timeout = httpTimeout
	}
	out.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &out
}

// errorCode extracts the server's upper-case error code from a Google error
// body ("INVALID_CUSTOM_TOKEN : detail" gives INVALID_CUSTOM_TOKEN) and
// nothing else, so an answer that echoes a credential cannot reach an error.
func errorCode(body []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &e) != nil {
		return ""
	}
	msg := e.Error.Message
	if i := strings.IndexAny(msg, " :"); i >= 0 {
		msg = msg[:i]
	}
	for _, r := range msg {
		if !(r >= 'A' && r <= 'Z' || r == '_' || r >= '0' && r <= '9') {
			return ""
		}
	}
	return msg
}

// statusError classifies a non-2xx answer: 429 and 5xx are ErrUnavailable,
// anything else wraps sentinel (when not nil) with the status and code.
func statusError(op string, status int, body []byte, sentinel error) error {
	code := errorCode(body)
	suffix := fmt.Sprintf("%s: http %d", op, status)
	if code != "" {
		suffix += " " + code
	}
	if status == http.StatusTooManyRequests || status == http.StatusRequestTimeout || status == 425 || status >= 500 {
		return fmt.Errorf("%w: %s", ErrUnavailable, suffix)
	}
	if sentinel == nil {
		return errors.New("budget token: " + suffix)
	}
	return fmt.Errorf("%w: %s", sentinel, suffix)
}

func keyURL(base, path, key string) string {
	return strings.TrimRight(base, "/") + path + "?key=" + url.QueryEscape(key)
}

// expiredAnswer reports whether a Google error body says a token expired
// (only the fact is used; the text is never copied anywhere).
func expiredAnswer(body []byte) bool {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	return json.Unmarshal(body, &e) == nil && strings.Contains(strings.ToLower(e.Error.Message), "expired")
}

// checkURL requires a URL that will carry credentials to be https, or plain
// http to a loopback host (test fakes), with no userinfo, query or fragment.
func checkURL(what, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("budget token: %s is not a valid URL", what)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Contains(raw, "#") || strings.Contains(raw, "?") {
		return fmt.Errorf("budget token: %s must not carry userinfo, a query or a fragment", what)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		h := u.Hostname()
		if h == "localhost" {
			return nil
		}
		if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	return fmt.Errorf("budget token: %s must be https (http is allowed only to a loopback host)", what)
}
