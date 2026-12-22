package credsvc

// The person project route (D4745, R12): key and UUID of repositories a person
// names, and of the projects they want pinned, from the same cache admission
// reads. It lists nothing: a repository allow_repos does not admit, and one
// that does not exist, both answer "none".

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// PersonProjectsPath is the person route; creds.PersonProjectsPath is the
// client's spelling.
const PersonProjectsPath = creds.PersonProjectsPath

// personProjectReadsPerHour is D4749's budget of Bitbucket reads.
const personProjectReadsPerHour = 60

const personProjectsCallers = "this route answers a person, and the caller is not one of this installation's people"

func (s *Server) personProjects(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	tok, err := PersonBearerFromHTTP(r)
	if err != nil {
		s.refuse(w, StatusUnverified, ErrorUnverifiedJobIdentity, err.Error())
		return
	}
	caller, err := s.cfg.Auth.VerifyPersonCaller(ctx, tok)
	if err != nil {
		s.refuseOutsider(ctx, w, r, PurposePersonProjects, ErrorUnverifiedJobIdentity, personProjectsCallers)
		return
	}
	line := func(status string) error {
		return s.audit.Write(ctx, AuditEvent{Caller: caller, Credential: config.BitbucketSecret, Purpose: PurposePersonProjects, Status: status})
	}
	refuse := func(status int, typ, msg string) {
		if err := line(typ); err != nil {
			s.log.Error("credsvc: a refused project question could not be audited", "error", err)
		}
		s.refuse(w, status, typ, msg)
	}
	for _, h := range []string{HeaderRunIdentity, HeaderRunJob, HeaderBuild, HeaderPersonProxy} {
		if r.Header.Get(h) != "" {
			refuse(StatusUnverified, ErrorUnverifiedRunIdentity, "this route takes no run or build identity")
			return
		}
	}
	cl, err := readCall(r, []string{tok})
	if err != nil {
		refuse(StatusRequestRefused, ErrorRequestRefused, requestRefused+err.Error())
		return
	}
	var req creds.PersonProjectsRequest
	if err := json.Unmarshal(cl.body, &req); err != nil {
		refuse(StatusRequestRefused, ErrorRequestRefused, requestRefused+"the body is not one JSON object of this route's fields")
		return
	}
	names := req.Repositories
	for _, q := range req.Pins {
		names = append(names[:len(names):len(names)], q.Repository)
	}
	for _, name := range names {
		if !canonicalBitbucketRepo(name) {
			refuse(StatusRequestRefused, ErrorRequestRefused, requestRefused+"a repository is not a canonical bitbucket/<workspace>/<name>")
			return
		}
	}
	on, which, err := s.cfg.Kills.Stop(ctx, "")
	if err != nil {
		refuse(StatusUnavailable, ErrorStateUnavailable, "the operator's stop switches could not be read")
		return
	}
	if on {
		refuse(StatusUnavailable, ErrorStateUnavailable, "the credentials service is stopped by the "+which+" kill switch")
		return
	}
	shared, err := s.sharedForProjects(ctx)
	if err != nil {
		refuse(StatusUnavailable, ErrorStateUnavailable, "the project's published policy could not be read")
		return
	}

	ctx = bbtokens.WithReadGate(ctx, s.projectReads.allow)
	resolver := serviceProjects{s, shared}
	// lookup is repo's project where allow_repos admits it under pins, and the
	// zero one where it does not; ok is false for a read that failed.
	lookup := func(repo string, pins map[string]string) (p projectpolicy.RepoProject, ok bool) {
		admitted, err := projectpolicy.AdmitRepoIn(ctx, resolver, shared.AllowRepos, pins, repo)
		if err == nil && admitted {
			p, err = resolver.RepoProject(ctx, repo)
		}
		if err != nil {
			s.log.Warn("credsvc: a repository's project could not be read", "repository", repo, "error", err)
		}
		return p, err == nil
	}
	var ans creds.PersonProjectsAnswer
	for _, repo := range req.Repositories {
		if p, ok := lookup(repo, shared.BitbucketProjectPins); ok {
			ans.Repositories = append(ans.Repositories, creds.RepositoryProject{Repository: repo, Key: p.Key, UUID: p.UUID})
		}
	}
	for _, q := range req.Pins {
		// Without pins: a key that now names another project has to be
		// answered, or nobody could see that the pin no longer matches it.
		p, ok := lookup(q.Repository, nil)
		project := strings.ToLower(q.Project)
		if ws := strings.Split(q.Repository, "/")[1]; !ok || p.UUID == "" || project != ws+"/"+strings.ToLower(p.Key) {
			continue
		}
		if ans.Pins == nil {
			ans.Pins = map[string]string{}
		}
		ans.Pins[project] = p.UUID
	}
	body, err := json.Marshal(ans)
	if err != nil {
		refuse(StatusUnavailable, ErrorStateUnavailable, "the answer could not be built")
		return
	}
	// One line per answer, written before it leaves (D143).
	if err := line(StatusOK); err != nil {
		s.log.Error("credsvc: a project answer's audit line was not written", "error", err)
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the question could not be audited, so it was not answered")
		return
	}
	writeReadAnswer(w, body)
}

// canonicalBitbucketRepo reports a name spelled bitbucket/<ws>/<slug>.
func canonicalBitbucketRepo(name string) bool {
	rest, ok := strings.CutPrefix(name, gitprov.KindBitbucket+"/")
	if !ok || strings.Count(rest, "/") != 1 {
		return false
	}
	canonical, err := projectpolicy.Canonical(gitprov.KindBitbucket, rest)
	return err == nil && canonical == name
}
