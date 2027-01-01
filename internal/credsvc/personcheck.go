package credsvc

// The person check route (G3, D3902): the two diagnostics `doctor`, `init` and
// `project sync` used to make with a key or token they read from the bundle,
// answered by the service instead, and the Bitbucket workspace listing a bulk
// `repos add` makes (repos-add-bulk R4). The App check signs as the App inside
// this process (U4: an installation's permissions are read with the App's JWT,
// not an installation token); the token check presents each bundle token to
// bitbucket.org through bbtokens.Verifier. The answer is a verdict: no key, no
// token and no value of either is in it, in a log line or in an error.
//
// A repository's permissions are answered only for one in the project's
// inventory, as every person route does. The list of repositories the App is
// installed on is the App's own and holds names alone. The token check is the
// one that spends calls against Bitbucket, so it is held to six per hour per
// instance, in memory.
//
// The workspace listing answers only the names allow_repos admits, with a count
// of the rest, and every project's key and UUID so an exclude list can resolve
// (F13). It has its own six an hour. Bitbucket documents a project access token
// as reaching "a single project and any repositories in that project", so a
// workspace held only by project tokens is listed with each and the union
// answered (U2).
//
// The accounts listing (docs/followup-trust, R12) is personaccounts.go's.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// PersonCheckPath is the path the checks are asked on; creds.PersonCheckPath is
// the client's spelling.
const PersonCheckPath = creds.PersonCheckPath

const (
	personCheckProbesPerHour = 6
	personCheckWindow        = time.Hour
)

// personCheckRate holds one kind of upstream call to max in a sliding hour
// (zero is personCheckProbesPerHour), for the whole instance and in its memory
// only.
type personCheckRate struct {
	mu  sync.Mutex
	now func() time.Time
	at  []time.Time
	max int
}

func (r *personCheckRate) allow() bool {
	_, ok := r.reserve(1)
	return ok
}

// reserve takes n of the window's calls at once, or none.
func (r *personCheckRate) reserve(n int) (time.Time, bool) {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.at = slices.DeleteFunc(r.at, func(t time.Time) bool { return now.Sub(t) >= personCheckWindow })
	if len(r.at)+n > cmp.Or(r.max, personCheckProbesPerHour) {
		return now, false
	}
	for range n {
		r.at = append(r.at, now)
	}
	return now, true
}

// refund gives back n of the calls reserved at at.
func (r *personCheckRate) refund(at time.Time, n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.at = slices.DeleteFunc(r.at, func(t time.Time) bool {
		if n == 0 || !t.Equal(at) {
			return false
		}
		n--
		return true
	})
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
	if req.Check != creds.PersonCheckBitbucketRepos && req.Workspace != "" {
		refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+"only the workspace listing takes a workspace")
		return
	}
	workspace := ""
	var accountsOf bodyRepo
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
	case creds.PersonCheckBitbucketRepos:
		credential = config.BitbucketSecret
		var ok bool
		workspace, ok = bitbucketWorkspaceOf(req.Workspace)
		if !ok || req.AppID != "" || req.Repository != "" {
			refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+"the listing takes one Bitbucket workspace slug and nothing else")
			return
		}
	case creds.PersonCheckGitAccounts:
		var ok bool
		accountsOf, credential, ok = gitAccountsRepo(req.Repository)
		if !ok || req.AppID != "" {
			refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+"the accounts listing takes one repository (provider/owner/name) and nothing else")
			return
		}
	default:
		refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+"the call names no check this route answers: it answers github-app, bitbucket-tokens, bitbucket-repositories and git-accounts")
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
		msg := BundleRefusal(err)
		if req.Check == creds.PersonCheckGitAccounts {
			msg += passAccountID
		}
		refuse("", StatusUnavailable, ErrorStateUnavailable, msg)
		return
	}
	var ans creds.PersonCheckAnswer
	repo := ""
	switch req.Check {
	case creds.PersonCheckBitbucketRepos:
		repo = workspace
		var status int
		var typ, msg string
		ans, credential, status, typ, msg = s.listBitbucketWorkspace(ctx, b, shared, workspace)
		if typ != "" {
			refuse(repo, status, typ, msg)
			return
		}
	case creds.PersonCheckApp:
		var status int
		var typ, msg string
		ans, repo, status, typ, msg = s.checkGitHubApp(ctx, b, shared, req)
		if typ != "" {
			refuse(repo, status, typ, msg)
			return
		}
	case creds.PersonCheckGitAccounts:
		repo = accountsOf.slug
		var status int
		var typ, msg string
		ans, credential, status, typ, msg = s.listGitAccounts(ctx, b, shared, caller, credential, accountsOf)
		if typ != "" {
			refuse(repo, status, typ, msg)
			return
		}
	default:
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
	for _, g := range rep.Optional {
		in.Optional = append(in.Optional, g.Display())
	}
	return creds.PersonCheckAnswer{Installation: in}, slug, 0, "", ""
}

// bitbucketRecords are the published node's token records plus the legacy
// token's. The legacy token has no record of its own: its coverage is the
// node's bitbucket_token list, read as repositories or as whole workspaces,
// whichever its entries are.
func bitbucketRecords(held bundleTokens, shared *projectpolicy.Policy) []bbtokens.Record {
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
	return records
}

// probeBitbucketTokens asks bitbucket.org about every token the bundle holds
// against the record the published node states for it.
func (s *Server) probeBitbucketTokens(ctx context.Context, b *Bundle, shared *projectpolicy.Policy) []creds.PersonCheckToken {
	held := bundleTokensOf(b)
	records := bitbucketRecords(held, shared)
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

// bitbucketWorkspaceOf is a request's workspace as a canonical slug, held to
// the rule a repository's owner is (bodyRepoOf).
func bitbucketWorkspaceOf(ws string) (string, bool) {
	if ws == "" || strings.Contains(ws, "/") {
		return "", false
	}
	br, ok := bodyRepoOf(gitprov.KindBitbucket, ws+"/r")
	return br.owner, ok
}

// workspaceNamed reports whether an allow_repos entry names the workspace in
// its provider and workspace segments (R4): "*", "bitbucket/*/*", "*/ws/*" and a
// project pattern of the workspace all do.
func workspaceNamed(allow []string, ws string) bool {
	for _, e := range allow {
		segs := strings.Split(e, "/")
		if e == "*" || (len(segs) == 3 && config.MatchSegment(segs[0], gitprov.KindBitbucket) && config.MatchSegment(segs[1], ws)) {
			return true
		}
		if pws, _, _, ok := projectpolicy.ProjectPattern(e); ok && pws == ws {
			return true
		}
	}
	return false
}

// listedProject answers with the project the workspace listing itself named.
type listedProject projectpolicy.RepoProject

func (p listedProject) RepoProject(context.Context, string) (projectpolicy.RepoProject, error) {
	return projectpolicy.RepoProject(p), nil
}

// workspaceTokenRecords are the held tokens that cover the whole workspace ws:
// wide the workspace tokens, project the project ones.
func workspaceTokenRecords(held bundleTokens, shared *projectpolicy.Policy, ws string) (wide, project []bbtokens.Record) {
	whole := "bitbucket/" + ws + "/*"
	for _, rec := range bitbucketRecords(held, shared) {
		// A pattern covers the workspace when it admits every repository of it:
		// "*", "bitbucket/*/*" or "bitbucket/<ws>/*".
		if _, ok := held.Value(rec.Name); !ok || !slices.ContainsFunc(rec.Coverage, func(c string) bool { return projectpolicy.MatchRepo(c, whole) }) {
			continue
		}
		// Only a workspace token lists a workspace whole (the legacy token is
		// one once its coverage names a workspace, bitbucketRecords): any other
		// type fails closed, whatever coverage its record states.
		switch rec.Type {
		case bbtokens.TypeProject:
			project = append(project, rec)
		case bbtokens.TypeWorkspace:
			wide = append(wide, rec)
		}
	}
	return wide, project
}

// listBitbucketWorkspace answers the workspace listing: credential names the
// tokens used, and typ is the refusal's type, or empty when ans is the answer.
func (s *Server) listBitbucketWorkspace(ctx context.Context, b *Bundle, shared *projectpolicy.Policy, ws string) (ans creds.PersonCheckAnswer, credential string, status int, typ, msg string) {
	credential = config.BitbucketSecret
	fail := func(status int, typ, msg string) (creds.PersonCheckAnswer, string, int, string, string) {
		return creds.PersonCheckAnswer{}, credential, status, typ, msg
	}
	if !workspaceNamed(shared.AllowRepos, ws) {
		return fail(StatusRequestRefused, ErrorRequestRefused, requestRefused+"no allow_repos entry names the workspace "+ws)
	}
	held := bundleTokensOf(b)
	wide, project := workspaceTokenRecords(held, shared, ws)
	use := project
	if len(wide) > 0 {
		use = wide[:1]
	}
	if len(use) == 0 {
		return fail(StatusUnavailable, ErrorStateUnavailable, "the bundle holds no Bitbucket token for "+ws+": add one with fugaro creds set")
	}
	names := make([]string, 0, len(use))
	for _, rec := range use {
		names = append(names, string(rec.Name))
	}
	credential = auditCredentials(names)
	if !s.bitbucketLists.allow() {
		return fail(StatusUnavailable, ErrorStateUnavailable,
			"this service lists a workspace 6 times an hour per instance, and has listed as often as that")
	}
	listed := map[string]bitbucket.RepositoryProject{}
	for _, rec := range use {
		value, _ := held.Value(rec.Name)
		rps, err := bitbucket.ListRepositoryProjects(ctx, bitbucket.ListOptions{Workspace: ws, Token: value, HTTP: s.cfg.Client})
		var se *httpjson.StatusError
		switch {
		case errors.Is(err, bitbucket.ErrListTooLong):
			return fail(StatusUnavailable, ErrorStateUnavailable, "bitbucket.org lists more than 2000 repositories in "+ws+": refused, not truncated")
		case errors.As(err, &se):
			return fail(StatusUnavailable, ErrorStateUnavailable, fmt.Sprintf("bitbucket.org answered %d to the listing of %s with %s", se.Status, ws, rec.Name))
		case err != nil:
			s.log.Warn("credsvc: a Bitbucket workspace listing failed", "workspace", ws, "credential", string(rec.Name))
			return fail(StatusUnavailable, ErrorStateUnavailable, "bitbucket.org did not answer the listing of "+ws)
		}
		for _, rp := range rps {
			listed[rp.Name] = rp
		}
	}
	byProject := map[[2]string]*creds.PersonCheckBitbucketProject{}
	for _, rp := range listed {
		k := [2]string{rp.ProjectKey, rp.ProjectUUID}
		p := byProject[k]
		if p == nil {
			p = &creds.PersonCheckBitbucketProject{Key: rp.ProjectKey, UUID: rp.ProjectUUID}
			byProject[k] = p
		}
		canonical, err := projectpolicy.Canonical(gitprov.KindBitbucket, rp.Name)
		admitted := false
		if err == nil && strings.HasPrefix(canonical, "bitbucket/"+ws+"/") {
			// listedProject never errors.
			admitted, _ = projectpolicy.AdmitRepoIn(ctx, listedProject{Key: rp.ProjectKey, UUID: rp.ProjectUUID}, shared.AllowRepos, shared.BitbucketProjectPins, canonical)
		}
		if !admitted {
			ans.NotAdmitted++
			continue
		}
		p.Repositories = append(p.Repositories, canonical)
	}
	for _, p := range byProject {
		slices.Sort(p.Repositories)
		ans.BitbucketProjects = append(ans.BitbucketProjects, *p)
	}
	slices.SortFunc(ans.BitbucketProjects, func(a, b creds.PersonCheckBitbucketProject) int {
		return cmp.Or(strings.Compare(a.Key, b.Key), strings.Compare(a.UUID, b.UUID))
	})
	return ans, credential, 0, "", ""
}

// auditCredentials is the audit line's credential for the tokens a listing
// used: their names, or the first and how many more past the field's bound.
func auditCredentials(names []string) string {
	if all := strings.Join(names, ","); len(all) <= maxCredentialNameBytes {
		return all
	}
	return fmt.Sprintf("%s,+%d", names[0], len(names)-1)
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
