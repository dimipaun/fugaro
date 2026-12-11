package credsvc

// The person check route (G3, D3902): the two diagnostics `doctor`, `init` and
// `project sync` used to make with a key or token they read from the bundle,
// answered by the service instead. The App check signs as the App inside this
// process (U4: an installation's permissions are read with the App's JWT, not
// an installation token); the token check presents each bundle token to
// bitbucket.org through bbtokens.Verifier. The answer is a verdict: no key, no
// token and no value of either is in it, in a log line or in an error.
//
// A repository's permissions are answered only for one in the project's
// inventory, as every person route does. The list of repositories the App is
// installed on is the App's own and holds names alone. The token check is the
// one that spends calls against Bitbucket, so it is held to six per hour per
// instance, in memory.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// PersonCheckPath is the path the checks are asked on; creds.PersonCheckPath is
// the client's spelling.
const PersonCheckPath = creds.PersonCheckPath

const (
	personCheckProbesPerHour = 6
	personCheckWindow        = time.Hour
)

// personCheckRate holds the token check to personCheckProbesPerHour in a
// sliding hour, for the whole instance and in its memory only.
type personCheckRate struct {
	mu  sync.Mutex
	now func() time.Time
	at  []time.Time
}

func (r *personCheckRate) allow() bool {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.at = slices.DeleteFunc(r.at, func(t time.Time) bool { return now.Sub(t) >= personCheckWindow })
	if len(r.at) >= personCheckProbesPerHour {
		return false
	}
	r.at = append(r.at, now)
	return true
}

func (s *Server) personCheck(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	tok, err := PersonBearerFromHTTP(r)
	if err != nil {
		s.refuse(w, StatusUnverified, ErrorUnverifiedJobIdentity, err.Error())
		return
	}
	caller, err := s.cfg.Auth.VerifyPersonCaller(ctx, tok)
	if err != nil {
		s.refuseVerifier(w, err)
		return
	}
	credential := config.GitHubAppKeySecret
	refuse := func(repo string, status int, typ, msg string) {
		s.refusePersonCheck(ctx, w, caller, repo, credential, status, typ, msg)
	}
	for _, h := range []string{HeaderRunIdentity, HeaderRunJob, HeaderBuild, HeaderPersonProxy} {
		if r.Header.Get(h) != "" {
			refuse("", StatusUnverified, ErrorUnverifiedRunIdentity,
				"this route takes no run or build identity: it answers a person, and a call presenting one is a call of a shape it does not have")
			return
		}
	}
	cl, err := readCall(r, []string{tok})
	if err != nil {
		refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+err.Error())
		return
	}
	var req creds.PersonCheckRequest
	if err := decodeStrict(cl.body, &req); err != nil {
		refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+"the body is not one JSON object of this route's fields")
		return
	}
	switch req.Check {
	case creds.PersonCheckApp:
		if req.Repository == "" && req.AppID == "" {
			refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+"the call names no App or repository")
			return
		}
	case creds.PersonCheckTokens:
		credential = config.BitbucketSecret
		if req.AppID != "" || req.Repository != "" {
			refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+"the token check takes no App and no repository")
			return
		}
	default:
		refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+"the call names no check this route answers: it answers github-app and bitbucket-tokens")
		return
	}
	on, which, err := s.cfg.Kills.Stop(ctx, "")
	if err != nil {
		refuse("", StatusUnavailable, ErrorStateUnavailable, "the operator's stop switches could not be read")
		return
	}
	if on {
		refuse("", StatusUnavailable, ErrorStateUnavailable, "the credentials service is stopped by the "+which+" kill switch")
		return
	}
	sc := scopeOfCall(ctx, s)
	shared, found, err := sc.Policy().Shared(ctx)
	if err != nil || !found {
		refuse("", StatusUnavailable, ErrorStateUnavailable, "the project's published policy could not be read")
		return
	}
	b, err := s.cfg.Bundles.Load(ctx)
	if err != nil {
		refuse("", StatusUnavailable, ErrorStateUnavailable, BundleRefusal(err))
		return
	}
	var ans creds.PersonCheckAnswer
	repo := ""
	if req.Check == creds.PersonCheckApp {
		var status int
		var typ, msg string
		ans, repo, status, typ, msg = s.checkGitHubApp(ctx, b, shared, req)
		if typ != "" {
			refuse(repo, status, typ, msg)
			return
		}
	} else {
		if !s.personChecks.allow() {
			refuse("", StatusUnavailable, ErrorStateUnavailable,
				"this service probes the Bitbucket tokens 6 times an hour per instance, and has probed as often as that")
			return
		}
		ans.Tokens = s.probeBitbucketTokens(ctx, b, shared)
	}
	body, err := json.Marshal(ans)
	if err != nil {
		refuse(repo, StatusUnavailable, ErrorStateUnavailable, "the answer could not be built")
		return
	}
	// One line per answer, written before it leaves: a check this service will
	// not record is not answered (D143).
	if err := s.auditPersonCheck(ctx, caller, repo, credential, StatusOK); err != nil {
		s.log.Error("credsvc: a person check's audit line was not written", "error", err)
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the check could not be audited, so it was not answered")
		return
	}
	writeReadAnswer(w, body)
}

// checkGitHubApp answers the github-app check; typ is the refusal's type, or
// empty when ans is the answer.
func (s *Server) checkGitHubApp(ctx context.Context, b *Bundle, shared *projectpolicy.Policy, req creds.PersonCheckRequest) (ans creds.PersonCheckAnswer, slug string, status int, typ, msg string) {
	fail := func(status int, typ, msg string) (creds.PersonCheckAnswer, string, int, string, string) {
		return creds.PersonCheckAnswer{}, slug, status, typ, msg
	}
	appID := req.AppID
	var br bodyRepo
	if req.Repository != "" {
		var ok bool
		br, ok = bodyRepoOf(gitprov.KindGitHub, req.Repository)
		if !ok {
			return fail(StatusRequestRefused, ErrorRequestRefused, requestRefused+"the call names no GitHub repository (owner/name)")
		}
		if !projectpolicy.AdmitRepo(shared.AllowRepos, br.canonical) {
			return fail(StatusRequestRefused, ErrorRequestRefused, requestRefused+"the repository is not in the project's inventory")
		}
		slug = br.slug
		appID = s.serviceAppID(req.AppID, br.slug)
	}
	if appID == "" {
		return fail(StatusUnavailable, ErrorStateUnavailable, ErrGitHubReadNoAppID.Error())
	}
	key, err := appKey(b)
	if err != nil {
		return fail(StatusUnavailable, ErrorStateUnavailable, err.Error())
	}
	opts := github.Options{AppID: appID, PrivateKey: key, HTTP: s.cfg.Client, Now: s.now}
	if req.Repository == "" {
		names, err := github.AppRepositories(ctx, opts)
		var bad *github.BadCredentialsError
		switch {
		case errors.As(err, &bad):
			return fail(StatusUnavailable, ErrorStateUnavailable, bad.Error())
		case err != nil:
			s.log.Warn("credsvc: the GitHub App's installations could not be listed")
			return fail(StatusUnavailable, ErrorStateUnavailable, "github.com did not answer the App's installations")
		}
		return creds.PersonCheckAnswer{Repositories: names}, "", 0, "", ""
	}
	opts.Owner, opts.Repo = br.owner, br.name
	rep, err := github.CheckInstallation(ctx, opts)
	var ni *github.NotInstalledError
	var bad *github.BadCredentialsError
	switch {
	case errors.As(err, &ni):
		return creds.PersonCheckAnswer{Installation: &creds.PersonCheckInstallation{Problem: ni.Problem(), Fix: ni.Fix()}}, slug, 0, "", ""
	case errors.As(err, &bad):
		return creds.PersonCheckAnswer{Installation: &creds.PersonCheckInstallation{Problem: bad.Error()}}, slug, 0, "", ""
	case err != nil:
		s.log.Warn("credsvc: the GitHub App's installation could not be read", "repository", slug)
		return fail(StatusUnavailable, ErrorStateUnavailable, "github.com did not answer the installation's permissions")
	}
	in := &creds.PersonCheckInstallation{Installed: true, InstallationID: rep.InstallationID, Forbidden: rep.Forbidden, Extra: rep.Extra}
	var fixes []string
	for _, g := range rep.Missing {
		in.Missing = append(in.Missing, g.Display())
		fixes = append(fixes, g.Fix())
	}
	in.Fix = strings.Join(fixes, "; ")
	return creds.PersonCheckAnswer{Installation: in}, slug, 0, "", ""
}

// probeBitbucketTokens asks bitbucket.org about every token the bundle holds
// against the record the published node states for it. The legacy token has
// no record of its own: its coverage is the node's bitbucket_token list, read
// as repositories or as whole workspaces, whichever its entries are.
func (s *Server) probeBitbucketTokens(ctx context.Context, b *Bundle, shared *projectpolicy.Policy) []creds.PersonCheckToken {
	held := bundleTokensOf(b)
	records := tokenRecords(bbtokens.Snapshot{Policy: shared, Bundle: held})
	if _, ok := held.Value(bbtokens.LegacyName); ok {
		legacy := bbtokens.Record{Name: bbtokens.LegacyName, Type: bbtokens.TypeRepo}
		if shared.BitbucketToken != nil {
			legacy.Coverage = shared.BitbucketToken.AllowRepos
		}
		for _, c := range legacy.Coverage {
			if strings.HasSuffix(c, "/*") {
				legacy.Type = bbtokens.TypeWorkspace
			}
		}
		records = append(records, legacy)
	}
	v := &bbtokens.Verifier{Client: s.cfg.Client}
	out := []creds.PersonCheckToken{}
	for _, rec := range records {
		value, ok := held.Value(rec.Name)
		if !ok {
			continue
		}
		res := v.Verify(ctx, value, rec)
		out = append(out, creds.PersonCheckToken{
			Name: string(rec.Name), Accepted: res.OK, Message: res.Message,
			Covers: rec.Coverage, ReadScopes: res.ReadScopes,
		})
	}
	return out
}

func (s *Server) auditPersonCheck(ctx context.Context, caller, repo, credential, status string) error {
	return s.audit.Write(ctx, AuditEvent{
		Caller: caller, Repository: repo, Credential: credential, Purpose: PurposePersonCheck, Status: status,
	})
}

// refusePersonCheck answers one refusal of a verified caller: one typed answer
// and one line, the same answer whether or not the line lands.
func (s *Server) refusePersonCheck(ctx context.Context, w http.ResponseWriter, caller, repo, credential string, status int, typ, message string) {
	if err := s.auditPersonCheck(ctx, caller, repo, credential, typ); err != nil {
		s.log.Error("credsvc: a refused person check could not be audited", "error", err)
	}
	s.refuse(w, status, typ, message)
}
