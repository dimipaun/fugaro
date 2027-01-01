package credsvc

// The person check route's accounts listing (docs/followup-trust, R12, R13): who
// a project admin can link a person to. It does not read the map of linked
// accounts; the admin's own command joins the two.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const (
	accountListsPerHour = 60
	maxGitAccounts      = 2000

	accountsAdminOnly = "only a project admin may list a host's accounts"
	// passAccountID ends a refusal the admin can get past: a typed ID needs no list.
	passAccountID = ": pass the account ID"
)

// gitAccountsRepo is a canonical "<provider>/<owner>/<name>", and the credential
// a refusal names before one is chosen.
func gitAccountsRepo(repo string) (br bodyRepo, credential string, ok bool) {
	kind, name, _ := strings.Cut(repo, "/")
	credential = config.GitHubAppKeySecret
	switch kind {
	case gitprov.KindGitHub:
	case gitprov.KindBitbucket:
		credential = config.BitbucketSecret
	default:
		return bodyRepo{}, credential, false
	}
	br, ok = bodyRepoOf(kind, name)
	return br, credential, ok && br.canonical == repo
}

// listGitAccounts answers the accounts listing; typ is the refusal's type, or
// empty when ans is the answer.
func (s *Server) listGitAccounts(ctx context.Context, b *Bundle, shared *projectpolicy.Policy, caller, held string, br bodyRepo) (ans creds.PersonCheckAnswer, credential string, status int, typ, msg string) {
	credential = held
	fail := func(status int, typ, msg string) (creds.PersonCheckAnswer, string, int, string, string) {
		return creds.PersonCheckAnswer{}, credential, status, typ, msg
	}
	unavailable := func(msg string) (creds.PersonCheckAnswer, string, int, string, string) {
		return fail(StatusUnavailable, ErrorStateUnavailable, msg)
	}
	switch admin, err := s.projectAdmin(ctx, caller); {
	case err != nil:
		s.log.Warn("credsvc: the roster could not be read for an accounts listing")
		return unavailable("the project's roster could not be read")
	case !admin:
		return fail(StatusUnverified, ErrorUnverifiedJobIdentity, accountsAdminOnly)
	}
	// Before the first question to a host, which admitting a repository can be.
	if !s.accountLists.allow() {
		return unavailable(fmt.Sprintf("this service lists accounts %d times an hour per instance, and has listed as often as that", accountListsPerHour))
	}
	admitted, err := projectpolicy.AdmitRepoIn(ctx, serviceProjects{s, shared}, shared.AllowRepos, shared.BitbucketProjectPins, br.canonical)
	if err != nil {
		return unavailable("the repository's project could not be read" + passAccountID)
	}
	if !admitted {
		return fail(StatusRequestRefused, ErrorRequestRefused, requestRefused+"the repository is not in the project's inventory")
	}

	repo := br.owner + "/" + br.name
	hostFailed := func(host string, err error) (creds.PersonCheckAnswer, string, int, string, string) {
		s.log.Warn("credsvc: a host's accounts could not be listed", "repository", br.slug, "credential", credential)
		said := "did not answer"
		var se *httpjson.StatusError
		if errors.As(err, &se) {
			said = fmt.Sprintf("answered %d to", se.Status)
		}
		return unavailable(host + " " + said + " the listing of " + repo + "'s accounts" + passAccountID)
	}
	const tooMany = "the host lists more than 2000 accounts: refused, not cut" + passAccountID

	if strings.HasPrefix(br.canonical, gitprov.KindGitHub+"/") {
		appID := s.serviceAppID("", br.slug)
		key, err := appKey(b)
		if err != nil || appID == "" {
			return unavailable("this service holds no usable GitHub App key for " + repo + passAccountID)
		}
		list, err := github.Collaborators(ctx, github.Options{AppID: appID, PrivateKey: key, Owner: br.owner, Repo: br.name, HTTP: s.cfg.Client, Now: s.now})
		switch {
		case errors.Is(err, github.ErrTooManyCollaborators):
			return unavailable(tooMany)
		case err != nil:
			return hostFailed("github.com", err)
		}
		ans.Accounts = checkAccounts(list)
		return ans, credential, 0, "", ""
	}

	tokens := bundleTokensOf(b)
	opts := bitbucket.ListOptions{Workspace: br.owner, HTTP: s.cfg.Client}
	var used []string
	if wide, _ := workspaceTokenRecords(tokens, shared, br.owner); len(wide) > 0 {
		used = append(used, string(wide[0].Name))
		credential = auditCredentials(used)
		opts.Token, _ = tokens.Value(wide[0].Name)
		members, err := bitbucket.WorkspaceMembers(ctx, opts)
		var se *httpjson.StatusError
		switch {
		case err == nil:
			ans.Accounts = checkAccounts(members)
			return ans, credential, 0, "", ""
		case errors.Is(err, bitbucket.ErrListTooLong):
			return unavailable(tooMany)
		case !errors.As(err, &se) || se.Status != http.StatusForbidden && se.Status != http.StatusNotFound:
			return hostFailed("bitbucket.org", err)
		}
	}
	name, token, err := s.chooseBitbucketToken(ctx, scopeOfCall(ctx, s).Forge().Bitbucket(),
		bbtokens.Snapshot{Policy: shared, Bundle: tokens}, br.canonical, false)
	if err != nil {
		return unavailable("this service holds no usable Bitbucket token for " + repo + passAccountID)
	}
	if !slices.Contains(used, string(name)) {
		used = append(used, string(name))
	}
	credential = auditCredentials(used)
	opts.Token = token
	people, public, err := bitbucket.PullRequestPeople(ctx, opts, br.name)
	if err != nil {
		return hostFailed("bitbucket.org", err)
	}
	if len(people) > maxGitAccounts {
		return unavailable(tooMany)
	}
	ans.Accounts, ans.Partial, ans.Public = checkAccounts(people), true, public
	return ans, credential, 0, "", ""
}

// projectAdmin reports whether caller is an admin at project scope now. The
// deployed list that admitted them is the last update's (F23). An error is a
// roster that could not be read.
func (s *Server) projectAdmin(ctx context.Context, caller string) (bool, error) {
	if s.cfg.FollowUpTrust == nil {
		return false, ErrUnavailable
	}
	c := ComputerCallers{Records: s.cfg.FollowUpTrust}
	for _, address := range s.cfg.Identity.ImplicitAdmins {
		if member, err := accesslib.Member(address); err == nil {
			c.Implicit = append(c.Implicit, member)
		}
	}
	_, role, _, err := c.onRoster(ctx, caller)
	if errors.Is(err, ErrUnavailable) {
		return false, err
	}
	// Any other error is an address the roster spells two ways: no one's role.
	return err == nil && role.AtLeast(accesslib.RoleAdmin), nil
}

// addressInName is wider than an address on purpose: it catches one written
// inside brackets, or misspelled.
var addressInName = regexp.MustCompile(`\S@\S`)

// checkAccounts is a host's list as the route answers it. People type their own
// names, and some type their address: that one is left out.
func checkAccounts[P ~struct{ ID, Handle, Name string }](list []P) []creds.PersonCheckAccount {
	out := make([]creds.PersonCheckAccount, 0, len(list))
	for _, p := range list {
		a := creds.PersonCheckAccount(p)
		for _, s := range []*string{&a.Handle, &a.Name} {
			if addressInName.MatchString(*s) {
				*s = ""
			}
		}
		out = append(out, a)
	}
	return out
}
