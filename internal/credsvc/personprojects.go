package credsvc

// The person project route (D4745, R12): key and UUID of repositories a person
// names, and of the projects they want pinned, from the same cache admission
// reads. It lists nothing: a repository allow_repos does not admit, and one
// that does not exist, both answer "none".

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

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

// maxPersonProjectNames bounds one request's repositories and pins together.
const maxPersonProjectNames = 256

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
	if len(names) > maxPersonProjectNames {
		refuse(StatusRequestRefused, ErrorRequestRefused, requestRefused+"more than "+strconv.Itoa(maxPersonProjectNames)+" repositories and pins; ask in batches")
		return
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

	var tokens bbtokens.BundleTokens
	// A bundle that cannot be read fails each lookup below.
	if bundle, err := s.cfg.Bundles.Load(ctx); err == nil {
		tokens = bundleTokensOf(bundle)
	}
	records := tokenRecords(bbtokens.Snapshot{Policy: shared})
	decided := decidedBy(shared, records, tokens)
	s.personNones.keep(decided)
	// lookup is repo's project where allow_repos admits it under pins, and the
	// zero one where it does not; ok is false where neither can be said. A
	// "none" comes only from the held map or a question whose worst case was
	// reserved first, so what the budget has left never tells a hidden
	// repository from a missing one (R12).
	lookup := func(repo string, pins map[string]string) (p projectpolicy.RepoProject, ok bool) {
		var none projectpolicy.RepoProject
		held := repo
		if len(pins) == 0 {
			held = "unpinned " + repo
		}
		if s.personNones.has(held, s.now()) {
			return none, true
		}
		// One token answering "none" hides a dead one beside it, which leaves a
		// missing repository out: each must answer. One alone already does.
		var probe []bbtokens.Name
		for _, name := range coveringTokens(shared, records, repo) {
			if tokens == nil {
				break
			}
			if _, ok := tokens.Value(name); ok {
				probe = append(probe, name)
			}
		}
		if len(probe) < 2 {
			probe = nil
		}
		n := worstReads(shared, records, repo) + len(probe)
		at, reserved := s.projectReads.reserve(n)
		used := 0
		gated := bbtokens.WithReadGate(ctx, func() bool {
			if !reserved || used >= n {
				return false
			}
			used++
			return true
		})
		resolver := &askedOnce{ProjectResolver: serviceProjects{s, shared}}
		admitted, err := projectpolicy.AdmitRepoIn(gated, resolver, shared.AllowRepos, pins, repo)
		if err == nil && admitted {
			p, err = resolver.RepoProject(gated, repo)
		}
		switch {
		case err != nil:
			s.log.Warn("credsvc: a repository's project could not be read", "repository", repo, "error", err)
		case admitted && p != none:
			if reserved {
				s.projectReads.refund(at, n-used)
			}
			return p, true
		case reserved && !s.coveringTokenHeld(ctx, shared, records, repo) && s.allAnswer(gated, records, tokens, repo, probe):
			s.personNones.hold(held, decided, s.now())
			return none, true
		}
		return none, false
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

// heldNones is when each "none" answer stops being served. Without it a
// repeated question would be charged, or left out, by what Bitbucket said.
type heldNones struct {
	mu    sync.Mutex
	key   [sha256.Size]byte
	until map[string]time.Time
}

// keep drops every answer when what decided them changed.
func (h *heldNones) keep(key [sha256.Size]byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.key != key || h.until == nil {
		h.key, h.until = key, map[string]time.Time{}
	}
}

func (h *heldNones) has(name string, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return now.Before(h.until[name])
}

// hold keeps one answer, unless what decided it has changed since. Only a
// reserved question is held, so the budget bounds the map.
func (h *heldNones) hold(name string, key [sha256.Size]byte, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.key != key {
		return
	}
	maps.DeleteFunc(h.until, func(_ string, t time.Time) bool { return !now.Before(t) })
	h.until[name] = now.Add(bbtokens.ProjectLookupTTL)
}

// decidedBy digests the token records, the bundle's values and the policy's
// admission.
func decidedBy(shared *projectpolicy.Policy, records []bbtokens.Record, tokens bbtokens.BundleTokens) [sha256.Size]byte {
	docs := documentsKey(records, tokens)
	// Marshalling strings and lists of strings cannot fail.
	admission, _ := json.Marshal([]any{shared.AllowRepos, shared.BitbucketProjectPins, shared.BitbucketToken})
	return sha256.Sum256(append(docs[:], admission...))
}

// worstReads bounds the reads one question about repo can make: one per record
// whose own reach may need a lookup, and one for the answer.
func worstReads(shared *projectpolicy.Policy, records []bbtokens.Record, repo string) int {
	if shared.BitbucketToken != nil {
		records = append(records[:len(records):len(records)], bbtokens.Record{Coverage: shared.BitbucketToken.AllowRepos})
	}
	ws := strings.Split(repo, "/")[1]
	n := 1
	for _, rec := range records {
		if slices.ContainsFunc(rec.Coverage, func(pattern string) bool {
			if w, _, _, ok := projectpolicy.ProjectPattern(pattern); ok {
				return w == ws
			}
			return rec.Type == bbtokens.TypeProject && projectpolicy.MatchRepo(pattern, repo)
		}) {
			n++
		}
	}
	return n
}

// coveringTokens names the tokens whose coverage could reach repo, the legacy
// one included.
func coveringTokens(shared *projectpolicy.Policy, records []bbtokens.Record, repo string) []bbtokens.Name {
	legacy := bbtokens.Record{Name: bbtokens.LegacyName}
	if shared.BitbucketToken != nil {
		legacy.Coverage = shared.BitbucketToken.AllowRepos
	}
	ws := strings.Split(repo, "/")[1]
	var names []bbtokens.Name
	for _, rec := range append(records[:len(records):len(records)], legacy) {
		if slices.ContainsFunc(rec.Coverage, func(pattern string) bool {
			if w, _, _, ok := projectpolicy.ProjectPattern(pattern); ok {
				return w == ws
			}
			return projectpolicy.MatchRepo(pattern, repo)
		}) {
			names = append(names, rec.Name)
		}
	}
	return names
}

// coveringTokenHeld reports a token that could reach repo and is broken or
// throttled, or whose status cannot be read: a "none" got without it could be a
// hidden repository's while a missing one is left out (R12).
func (s *Server) coveringTokenHeld(ctx context.Context, shared *projectpolicy.Policy, records []bbtokens.Record, repo string) bool {
	store, ok := scopeOfCall(ctx, s).Forge().Bitbucket().(bbtokens.StatusStore)
	if !ok {
		return true
	}
	for _, name := range coveringTokens(shared, records, repo) {
		st, err := store.Read(ctx, name)
		if err != nil || !st.Available() && (st.Until.IsZero() || s.now().Before(st.Until)) {
			return true
		}
	}
	return false
}

// allAnswer reports whether every token in probe can be asked about repo: one
// that is dead but not marked yet fails here.
func (s *Server) allAnswer(ctx context.Context, records []bbtokens.Record, tokens bbtokens.BundleTokens, repo string, probe []bbtokens.Name) bool {
	lookup := s.projectCache(scopeOfCall(ctx, s).Forge().Bitbucket()).lookupFor(records, tokens)
	for _, name := range probe {
		if _, err := lookup.RepoProjectOf(ctx, repo, name); err != nil {
			s.log.Warn("credsvc: a token could not read a repository's project", "repository", repo, "token", name, "error", err)
			return false
		}
	}
	return true
}

// askedOnce keeps one question's answer, so admitting a repository and then
// answering it read once.
type askedOnce struct {
	projectpolicy.ProjectResolver
	done    bool
	project projectpolicy.RepoProject
	err     error
}

func (a *askedOnce) RepoProject(ctx context.Context, canonical string) (projectpolicy.RepoProject, error) {
	if !a.done {
		a.project, a.err = a.ProjectResolver.RepoProject(ctx, canonical)
		a.done = true
	}
	return a.project, a.err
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
