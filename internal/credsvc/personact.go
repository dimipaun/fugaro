package credsvc

// The person act route (G2, R8, D3900, D3907, D3908, D3909): a Bitbucket push a
// person asks the service to make, with the bundle's narrowest covering token,
// which never leaves this process.
//
// Three acts and nothing else. A starter pushes fugaro.yaml on
// fugaro/starter-fugaro-yaml in a repository of the inventory; a state save
// pushes one file under the published reports_commit folder on
// fugaro/state-<stamp>, in that block's repository only, which may be outside
// the inventory. The first two are create-only (a branch that exists is never written),
// based on the default branch, and end in a pull request opened or returned.
// The third, config-mirror (configmirror.go), differs: it commits the published
// project config and appends to fugaro/config-mirror, opening no pull request.
// The branch families, the starter's path and the destination of a state save
// are this file's, not fields of the call.
//
// The route cannot tell an agent session from its person: the CLI refuses an
// agent before it calls, and the fences here are the operators list, the fixed
// branches, create-only, the rate limit and the audit.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"

	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
)

// PersonActPath is the path the act is asked for on; creds.PersonActPath is the
// client's spelling.
const PersonActPath = creds.PersonActPath

const (
	personActStarterBranch = "fugaro/starter-fugaro-yaml"
	personActStarterFile   = "fugaro.yaml"
	personActStateBranch   = "fugaro/state-"

	personActMaxContent = 512 << 10
	personActMaxSubject = 200
	personActMaxBody    = 8 << 10
	personActMaxAnswer  = 1 << 20
)

// personActStampRE is the part of a state branch after its prefix: one git-safe
// word, with no dot run and no separator, so the branch stays in its family.
var personActStampRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,119}$`)

// personActReserved are the form fields the src endpoint reads as its own: a
// file at one of these paths would be read as the field.
var personActReserved = map[string]bool{"message": true, "branch": true, "parents": true, "author": true, "files": true}

// readPersonActRequest decodes the body and holds it to its act's fields.
func readPersonActRequest(body []byte) (creds.PersonActRequest, error) {
	var req creds.PersonActRequest
	if err := decodeStrict(body, &req); err != nil {
		return req, errors.New("the body is not one JSON object of this route's fields")
	}
	if _, _, ok := gitprov.SplitRepo(req.Repository); !ok {
		return req, errors.New("the call names no repository (owner/name)")
	}
	switch req.Act {
	case creds.PersonActStarter:
		if req.Stamp != "" || req.File != "" {
			return req, errors.New("a starter names no stamp and no file")
		}
	case creds.PersonActState:
		if !personActStampRE.MatchString(req.Stamp) || strings.Contains(req.Stamp, "..") || !config.ValidBranchName(personActStateBranch+req.Stamp) {
			return req, errors.New("the stamp is not one word of letters, digits, dot, dash and underscore")
		}
		if !personActFileOK(req.File) {
			return req, errors.New("the file is not a relative path of plain segments")
		}
	default:
		return req, errors.New("the call names no act this route performs: it performs starter and state")
	}
	if len(req.Content) == 0 || len(req.Content) > personActMaxContent {
		return req, fmt.Errorf("the content is empty or larger than %d bytes", personActMaxContent)
	}
	if req.Subject == "" || len(req.Subject) > personActMaxSubject || strings.ContainsAny(req.Subject, "\r\n") {
		return req, fmt.Errorf("the subject is one line of at most %d bytes", personActMaxSubject)
	}
	if len(req.Body) > personActMaxBody {
		return req, fmt.Errorf("the body is larger than %d bytes", personActMaxBody)
	}
	return req, nil
}

// personActFileOK holds a state file to a relative path whose every segment is
// plain: no empty one, no dot segment, no backslash, no control byte, no .git.
func personActFileOK(file string) bool {
	if file == "" || len(file) > 240 || path.Clean(file) != file {
		return false
	}
	for _, seg := range strings.Split(file, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.EqualFold(seg, ".git") {
			return false
		}
	}
	for i := 0; i < len(file); i++ {
		if file[i] < 0x20 || file[i] == 0x7f || file[i] == '\\' {
			return false
		}
	}
	return true
}

// personAct answers one act. Order, and why: the caller first (no line before
// it is verified); the run identity the class does not take; the body; the stop
// switches before any credential is read; the destination from the published
// node; the host's read-only facts; the rate; the audit line BEFORE the write,
// because a push cannot be unmade and an act this service will not record is
// not made (D143); then the write and the pull request.
func (s *Server) personAct(ctx context.Context, w http.ResponseWriter, r *http.Request) {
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
	credential := string(bbtokens.LegacyName)
	refuse := func(repo string, status int, typ, msg string) {
		s.refusePersonAct(ctx, w, caller, repo, credential, status, typ, msg)
	}
	for _, h := range []string{HeaderRunIdentity, HeaderRunJob, HeaderBuild, HeaderPersonProxy} {
		if r.Header.Get(h) != "" {
			refuse("", StatusUnverified, ErrorUnverifiedRunIdentity,
				"this route takes no run or build identity: it acts for a person, and a call presenting one is a call of a shape it does not have")
			return
		}
	}
	cl, err := readCall(r, []string{tok})
	if err != nil {
		refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+err.Error())
		return
	}
	var peek struct {
		Act string `json:"act"`
	}
	if json.Unmarshal(cl.body, &peek) == nil && peek.Act == creds.PersonActConfigMirror {
		s.configMirror(ctx, w, caller, cl.body)
		return
	}
	req, err := readPersonActRequest(cl.body)
	if err != nil {
		refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+err.Error())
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
	br, ok := bodyRepoOf(gitprov.KindBitbucket, req.Repository)
	if !ok {
		refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+"the call names no Bitbucket repository (owner/name)")
		return
	}
	sc := scopeOfCall(ctx, s)
	shared, found, err := sc.Policy().Shared(ctx)
	if err != nil || !found {
		refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, "the project's published policy could not be read")
		return
	}
	branch, file := personActStarterBranch, personActStarterFile
	if req.Act == creds.PersonActStarter {
		admitted, err := s.admits(ctx, shared, shared.AllowRepos, br.canonical)
		if err != nil {
			refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, unreadProject)
			return
		}
		if !admitted {
			refuse(br.slug, StatusRequestRefused, ErrorRequestRefused, requestRefused+"the repository is not in the project's inventory")
			return
		}
	} else {
		if shared.ReportsCommit == nil || shared.ReportsCommit.Repo == "" {
			refuse(br.slug, StatusRequestRefused, ErrorRequestRefused,
				requestRefused+"the project publishes no reports_commit repository: publish one with `fugaro project policy publish`")
			return
		}
		want, ok := bodyRepoOf(gitprov.KindBitbucket, shared.ReportsCommit.Repo)
		if !ok || want.canonical != br.canonical {
			refuse(br.slug, StatusRequestRefused, ErrorRequestRefused,
				requestRefused+"the repository is not the published reports_commit repository: change it with `fugaro project policy publish`")
			return
		}
		branch = personActStateBranch + req.Stamp
		file = path.Join(shared.ReportsCommitDir(), req.File)
		if !personActFileOK(file) || personActReserved[file] {
			refuse(br.slug, StatusRequestRefused, ErrorRequestRefused, requestRefused+"the file is not one this route writes under the published folder")
			return
		}
	}
	b, err := s.cfg.Bundles.Load(ctx)
	if err != nil {
		refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, BundleRefusal(err))
		return
	}
	name, token, err := s.chooseBitbucketToken(ctx, sc.Forge().Bitbucket(),
		bbtokens.Snapshot{Policy: shared, Bundle: bundleTokensOf(b)}, br.canonical, true)
	if err != nil {
		var refusal *bbtokens.Refusal
		if errors.As(err, &refusal) {
			refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, refusal.Error())
			return
		}
		refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, "the Bitbucket token could not be chosen")
		return
	}
	credential = string(name)
	host := personActHost{c: s.cfg.Client, token: token, ws: br.owner, slug: br.name}
	prov, err := bitbucket.New(bitbucket.Options{Workspace: br.owner, Slug: br.name, Token: token, HTTP: s.cfg.Client})
	if err != nil {
		refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, "the Bitbucket provider could not be built")
		return
	}
	info, err := prov.Repository(ctx)
	if err != nil || info.DefaultBranch == "" {
		s.log.Warn("credsvc: the repository of a person act could not be read", "repository", br.slug, "credential", credential)
		refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, "bitbucket.org did not answer the repository's default branch")
		return
	}
	exists, _, err := host.branchHead(ctx, branch)
	if err != nil {
		s.log.Warn("credsvc: a person act's branch could not be read", "repository", br.slug, "credential", credential)
		refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, "bitbucket.org did not answer the branch list")
		return
	}
	if exists {
		pr, open, err := prov.FindPR(ctx, branch)
		if err != nil {
			refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, "bitbucket.org did not answer the pull request list")
			return
		}
		if !open {
			refuse(br.slug, StatusRequestRefused, ErrorRequestRefused,
				requestRefused+"the branch "+branch+" exists with no open pull request, and this route never writes a branch that exists: delete it on Bitbucket")
			return
		}
		s.answerPersonAct(ctx, w, caller, br.slug, credential, creds.PersonActAnswer{URL: pr.URL, Number: pr.Number, Branch: branch})
		return
	}
	_, head, err := host.branchHead(ctx, info.DefaultBranch)
	if err != nil || head == "" {
		refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, "bitbucket.org did not answer the default branch's head")
		return
	}
	if !s.personActs.allow(br.slug) {
		refuse(br.slug, StatusUnavailable, ErrorStateUnavailable,
			"this service acts for one repository 10 times an hour per instance, and this repository has been acted on as often as that")
		return
	}
	// The line is written before the push: see personAct. A write that fails
	// after it is the service's own log line and not a second audit line.
	if err := s.auditPersonAct(ctx, caller, br.slug, credential, StatusOK); err != nil {
		s.log.Error("credsvc: a person act's audit line was not written", "error", err)
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the act could not be audited, so nothing was written")
		return
	}
	if err := host.commit(ctx, branch, head, file, req.Subject, req.Content); err != nil {
		s.log.Warn("credsvc: a person act's push failed", "repository", br.slug, "credential", credential)
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "bitbucket.org refused the push")
		return
	}
	pr, err := prov.EnsurePR(ctx, gitprov.PRSpec{Branch: branch, Base: info.DefaultBranch, Title: req.Subject, Body: req.Body})
	if err != nil {
		s.log.Warn("credsvc: a person act's pull request failed", "repository", br.slug, "credential", credential)
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the branch "+branch+" was pushed and bitbucket.org refused the pull request: open it on Bitbucket")
		return
	}
	ans, err := json.Marshal(creds.PersonActAnswer{URL: pr.URL, Number: pr.Number, Branch: branch, Pushed: true})
	if err != nil {
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the answer could not be built")
		return
	}
	writeReadAnswer(w, ans)
}

// answerPersonAct audits and writes an answer that wrote nothing.
func (s *Server) answerPersonAct(ctx context.Context, w http.ResponseWriter, caller, repo, credential string, ans creds.PersonActAnswer) {
	body, err := json.Marshal(ans)
	if err != nil {
		s.refusePersonAct(ctx, w, caller, repo, credential, StatusUnavailable, ErrorStateUnavailable, "the answer could not be built")
		return
	}
	if err := s.auditPersonAct(ctx, caller, repo, credential, StatusOK); err != nil {
		s.log.Error("credsvc: a person act's audit line was not written", "error", err)
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the act could not be audited")
		return
	}
	writeReadAnswer(w, body)
}

// auditPersonAct writes one act's line: the person as caller, the repository's
// slug, the chosen token's name and no run or job.
func (s *Server) auditPersonAct(ctx context.Context, caller, repo, credential, status string) error {
	return s.audit.Write(ctx, AuditEvent{
		Caller: caller, Repository: repo, Credential: credential, Purpose: PurposePersonAct, Status: status,
	})
}

// refusePersonAct answers one refusal of a verified caller: one typed answer and
// one line, and the answer is the same whether or not the line lands.
func (s *Server) refusePersonAct(ctx context.Context, w http.ResponseWriter, caller, repo, credential string, status int, typ, message string) {
	if err := s.auditPersonAct(ctx, caller, repo, credential, typ); err != nil {
		s.log.Error("credsvc: a refused person act could not be audited", "error", err)
	}
	s.refuse(w, status, typ, message)
}

// personActHost is the few Bitbucket calls the provider does not have: a branch
// head and the one-call commit that creates a branch. Nothing it returns or
// logs carries the token or Bitbucket's own text.
type personActHost struct {
	c        *http.Client
	token    string
	ws, slug string
}

func (h personActHost) repoPath() string {
	return "/repositories/" + url.PathEscape(h.ws) + "/" + url.PathEscape(h.slug)
}

// errHostNotFound is the host answering 404, which a file read treats as absent.
var errHostNotFound = errors.New("bitbucket.org answered 404")

func (h personActHost) do(ctx context.Context, method, p string, form url.Values, out any) error {
	data, err := h.raw(ctx, method, p, form)
	if err != nil {
		return err
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return errors.New("bitbucket.org's answer is not JSON")
		}
	}
	return nil
}

func (h personActHost) raw(ctx context.Context, method, p string, form url.Values) ([]byte, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, bitbucket.DefaultBaseURL+p, body)
	if err != nil {
		return nil, errors.New("the request could not be built")
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Accept", "application/json")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	c := h.c
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, errors.New("bitbucket.org could not be reached")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, personActMaxAnswer))
	if err != nil {
		return nil, errors.New("bitbucket.org's answer could not be read")
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, errHostNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("bitbucket.org answered %d", resp.StatusCode)
	}
	return data, nil
}

// branchHead answers whether a branch exists and its head commit, from the
// branch listing: the one read that resolves a name holding a slash.
func (h personActHost) branchHead(ctx context.Context, name string) (bool, string, error) {
	q := url.Values{"q": {`name="` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name) + `"`}}
	var page struct {
		Values []struct {
			Name   string `json:"name"`
			Target struct {
				Hash string `json:"hash"`
			} `json:"target"`
		} `json:"values"`
	}
	if err := h.do(ctx, http.MethodGet, h.repoPath()+"/refs/branches?"+q.Encode(), nil, &page); err != nil {
		return false, "", err
	}
	for _, v := range page.Values {
		if v.Name == name {
			return true, v.Target.Hash, nil
		}
	}
	return false, "", nil
}

// commit creates branch with one commit on top of parent that adds file.
func (h personActHost) commit(ctx context.Context, branch, parent, file, message string, content []byte) error {
	return h.do(ctx, http.MethodPost, h.repoPath()+"/src", url.Values{
		"branch": {branch}, "parents": {parent}, "message": {message}, file: {string(content)},
	}, nil)
}
