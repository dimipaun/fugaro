package credsvc

// The run's project route (D4744, R13): key and UUID of the repositories a
// run's identity names, read off its signed claims and never off the call.

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// RunProjectsPath is the run route; creds.RunProjectsPath is the client's spelling.
const RunProjectsPath = creds.RunProjectsPath

const runProjectsCallers = "this route answers a run about its own repositories, and the call carries no run identity"

// callerNamer is the Authenticator's NameCaller, for the refusal line of a
// caller of another class.
type callerNamer interface {
	NameCaller(ctx context.Context, tok string) (string, error)
}

// refuseOutsider refuses a caller of another class, with one line where its
// token proves who called.
func (s *Server) refuseOutsider(ctx context.Context, w http.ResponseWriter, r *http.Request, purpose, typ, message string) {
	tok, err := PersonBearerFromHTTP(r)
	if err != nil {
		s.refuse(w, StatusUnverified, typ, message)
		return
	}
	s.refuseOutsiderToken(ctx, w, tok, purpose, typ, message)
}

// refuseOutsiderToken is refuseOutsider for a token the route has read.
func (s *Server) refuseOutsiderToken(ctx context.Context, w http.ResponseWriter, tok, purpose, typ, message string) {
	refuse := func() { s.refuse(w, StatusUnverified, typ, message) }
	namer, ok := s.cfg.Auth.(callerNamer)
	if !ok {
		refuse()
		return
	}
	caller, err := namer.NameCaller(ctx, tok)
	if err != nil {
		s.refuseVerifier(w, err)
		return
	}
	if err := s.audit.Write(ctx, AuditEvent{Caller: caller, Purpose: purpose, Status: typ}); err != nil {
		s.log.Error("credsvc: a refused call could not be audited", "error", err)
	}
	refuse()
}

// runProjects answers the signed repository and the signed context list. A
// failed read leaves its repository out, which the runner reads as an error.
func (s *Server) runProjects(ctx context.Context, w http.ResponseWriter, id Identity, canonical string) {
	refuse := func(msg string) {
		s.refuseCall(ctx, w, id, PurposeRunProjects, config.BitbucketSecret, "", StatusUnavailable, ErrorStateUnavailable, msg)
	}
	shared, err := s.sharedForProjects(ctx)
	if err != nil {
		refuse("the project's published policy could not be read")
		return
	}
	// fcr is bare owner/name, of the run's own provider.
	provider, _, _ := strings.Cut(canonical, "/")
	repos := []string{canonical}
	for _, entry := range id.ContextRepos {
		if c, err := projectpolicy.Canonical(provider, entry); err == nil {
			repos = append(repos, c)
		}
	}
	resolver := serviceProjects{s, shared}
	var ans creds.RunProjectsAnswer
	for _, repo := range repos {
		var p projectpolicy.RepoProject
		// GitHub has no projects, so it is never asked about.
		if provider == gitprov.KindBitbucket {
			if p, err = resolver.RepoProject(ctx, repo); err != nil {
				s.log.Warn("credsvc: a repository's project could not be read", "repository", repo, "error", err)
				continue
			}
		}
		ans.Repositories = append(ans.Repositories, creds.RepositoryProject{Repository: repo, Key: p.Key, UUID: p.UUID})
	}
	body, err := json.Marshal(ans)
	if err != nil {
		refuse("the answer could not be built")
		return
	}
	// One line per answer, written before it leaves (D143).
	if err := s.auditCall(ctx, id, PurposeRunProjects, config.BitbucketSecret, "", StatusOK); err != nil {
		s.log.Error("credsvc: a run's project answer could not be audited", "error", err)
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the call could not be audited, so it was not answered")
		return
	}
	writeReadAnswer(w, body)
}
