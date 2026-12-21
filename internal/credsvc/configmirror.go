package credsvc

// The config-mirror act (GM2, D4099, R15): the third act of the person route.
// The service reads the published project config itself, from the runs bucket
// at the generation the caller names, and commits those bytes to the one
// repository, folder and branch the published node's config_mirror names. The
// caller supplies no content, no path, no repository and no branch: only which
// document, which generation and a commit message.
//
// Unlike the other two acts it appends to its branch (fugaro/config-mirror),
// created when absent and never another branch, and it opens no pull request.

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// ConfigObjectReader reads one object of the runs bucket at a generation. A
// generation the object does not hold is blobx.ErrNotExist, so a generation of
// another object can never be read through this key.
type ConfigObjectReader interface {
	ReadGeneration(ctx context.Context, key string, gen int64) ([]byte, error)
}

const (
	configMirrorBranch = "fugaro/config-mirror"
	// configMirrorProjectKey is infra.ProjectConfigObject, spelled here because
	// infra imports this package.
	configMirrorProjectKey = "fugaro/project-config.yaml"
	configMirrorLayerFile  = "layer.yaml"
	configMirrorProjFile   = "project-config.yaml"
)

// configMirrorDirOK holds the node's folder to plain segments and keeps it out
// of the paths a push could turn into code that runs: .github and .bitbucket*.
func configMirrorDirOK(dir string) bool {
	if dir == "" {
		return true
	}
	if !personActFileOK(dir) {
		return false
	}
	for _, seg := range strings.Split(dir, "/") {
		l := strings.ToLower(seg)
		if l == ".github" || strings.HasPrefix(l, ".bitbucket") {
			return false
		}
	}
	return true
}

func (s *Server) configMirror(ctx context.Context, w http.ResponseWriter, caller string, body []byte) {
	credential := string(bbtokens.LegacyName)
	refuse := func(repo string, status int, typ, msg string) {
		s.refusePersonAct(ctx, w, caller, repo, credential, status, typ, msg)
	}
	var req creds.ConfigMirrorRequest
	if err := decodeStrict(body, &req); err != nil {
		refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+"the body is not one JSON object of this act's fields")
		return
	}
	var key, file string
	switch req.Document {
	case creds.ConfigMirrorLayer:
		key, file = config.ReposKey, configMirrorLayerFile
	case creds.ConfigMirrorProject:
		key, file = configMirrorProjectKey, configMirrorProjFile
	default:
		refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+"the document is layer or project")
		return
	}
	if req.Generation <= 0 {
		refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+"the generation is a positive number")
		return
	}
	msg := req.Message
	if msg == "" {
		msg = "config: " + req.Document + " generation " + strconv.FormatInt(req.Generation, 10)
	}
	if len(msg) > personActMaxSubject || strings.ContainsAny(msg, "\r\n") {
		refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+"the message is one line of at most 200 bytes")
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
	if shared.ConfigMirror == nil || shared.ConfigMirror.Repo == "" {
		refuse("", StatusRequestRefused, ErrorRequestRefused,
			requestRefused+"the project publishes no config_mirror: see `fugaro project policy publish`")
		return
	}
	br, ok := bodyRepoOf(gitprov.KindBitbucket, shared.ConfigMirror.Repo)
	if !ok {
		refuse("", StatusRequestRefused, ErrorRequestRefused, requestRefused+"the published config_mirror names no repository (owner/name)")
		return
	}
	// The node names no host: a repository the project records a GitHub App
	// for is a GitHub mirror, any other is Bitbucket's (GM3).
	gh, _ := bodyRepoOf(gitprov.KindGitHub, shared.ConfigMirror.Repo)
	appID := s.cfg.RepoAppIDs[gh.slug]
	if appID != "" {
		br = gh
	}
	dir := shared.ConfigMirror.Dir
	if !configMirrorDirOK(dir) {
		refuse(br.slug, StatusRequestRefused, ErrorRequestRefused,
			requestRefused+"the config_mirror folder is not allowed: plain segments, never .github or .bitbucket")
		return
	}
	file = path.Join(dir, file)
	if !personActFileOK(file) || personActReserved[file] {
		refuse(br.slug, StatusRequestRefused, ErrorRequestRefused, requestRefused+"the file is not one this act writes under the published folder")
		return
	}
	if s.cfg.ConfigObjects == nil {
		refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, "this service reads no published config object")
		return
	}
	content, err := s.cfg.ConfigObjects.ReadGeneration(ctx, key, req.Generation)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		refuse(br.slug, StatusRequestRefused, ErrorRequestRefused, requestRefused+"the generation is not a published generation of that document")
		return
	case err != nil:
		refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, "the published document could not be read")
		return
	}
	if len(content) == 0 || len(content) > personActMaxContent {
		refuse(br.slug, StatusRequestRefused, ErrorRequestRefused, requestRefused+"the published document is empty or larger than the act's cap")
		return
	}
	m := mirrorJob{br: br, file: file, msg: msg, content: content, caller: caller, shared: shared, sc: sc, w: w, appID: appID}
	if appID != "" {
		s.mirrorGitHub(ctx, m)
		return
	}
	s.mirrorBitbucket(ctx, m)
}

// mirrorJob is what the host-neutral prefix settled: the destination, the
// bytes the service itself read and the one-line message.
type mirrorJob struct {
	br      bodyRepo
	file    string
	msg     string
	content []byte
	caller  string
	shared  *projectpolicy.Policy
	sc      Scope
	w       http.ResponseWriter
	appID   string
}

func (s *Server) mirrorBitbucket(ctx context.Context, m mirrorJob) {
	br, w, caller, file, msg, content, shared, sc := m.br, m.w, m.caller, m.file, m.msg, m.content, m.shared, m.sc
	credential := string(bbtokens.LegacyName)
	refuse := func(repo string, status int, typ, msg string) {
		s.refusePersonAct(ctx, w, caller, repo, credential, status, typ, msg)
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
		s.log.Warn("credsvc: the repository of a config mirror could not be read", "repository", br.slug, "credential", credential)
		refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, "bitbucket.org did not answer the repository's default branch")
		return
	}
	exists, head, err := host.branchHead(ctx, configMirrorBranch)
	if err != nil {
		refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, "bitbucket.org did not answer the branch list")
		return
	}
	parent := head
	if exists {
		if head == "" {
			refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, "bitbucket.org did not answer the mirror branch's head")
			return
		}
		cur, err := host.raw(ctx, http.MethodGet, host.repoPath()+"/src/"+url.PathEscape(head)+"/"+escapePath(file), nil)
		switch {
		case err == nil && bytes.Equal(cur, content):
			s.answerConfigMirror(ctx, w, caller, br.slug, credential, head)
			return
		case err != nil && !errors.Is(err, errHostNotFound):
			refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, "bitbucket.org did not answer the file")
			return
		}
	} else {
		_, parent, err = host.branchHead(ctx, info.DefaultBranch)
		if err != nil || parent == "" {
			refuse(br.slug, StatusUnavailable, ErrorStateUnavailable, "bitbucket.org did not answer the default branch's head")
			return
		}
	}
	if !s.mirrorWriteGate(ctx, w, caller, br.slug, credential) {
		return
	}
	if err := host.commit(ctx, configMirrorBranch, parent, file, msg, content); err != nil {
		s.log.Warn("credsvc: a config mirror's push failed", "repository", br.slug, "credential", credential)
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "bitbucket.org refused the push")
		return
	}
	_, commit, err := host.branchHead(ctx, configMirrorBranch)
	if err != nil || commit == "" {
		s.log.Warn("credsvc: a config mirror's commit could not be read back", "repository", br.slug, "credential", credential)
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the commit was pushed and bitbucket.org did not answer its hash")
		return
	}
	ans, err := creds.MarshalConfigMirrorAnswer(commit, configMirrorBranch)
	if err != nil {
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the answer could not be built")
		return
	}
	writeReadAnswer(w, ans)
}

// mirrorWriteGate is the last stop before a push, on either host: the rate
// limit, then the audit line, written BEFORE the push as personAct does because
// a push cannot be unmade. It answers the refusal itself and reports false.
func (s *Server) mirrorWriteGate(ctx context.Context, w http.ResponseWriter, caller, repo, credential string) bool {
	if !s.configMirrors.allow(repo) {
		s.refusePersonAct(ctx, w, caller, repo, credential, StatusUnavailable, ErrorStateUnavailable,
			"this service mirrors one repository 10 times an hour per instance, and this repository has been mirrored as often as that")
		return false
	}
	if err := s.auditPersonAct(ctx, caller, repo, credential, StatusOK); err != nil {
		s.log.Error("credsvc: a config mirror's audit line was not written", "error", err)
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the act could not be audited, so nothing was written")
		return false
	}
	return true
}

// answerConfigMirror audits and answers a mirror that found its branch already
// holding these bytes and wrote nothing.
func (s *Server) answerConfigMirror(ctx context.Context, w http.ResponseWriter, caller, repo, credential, commit string) {
	ans, err := creds.MarshalConfigMirrorAnswer(commit, configMirrorBranch)
	if err != nil {
		s.refusePersonAct(ctx, w, caller, repo, credential, StatusUnavailable, ErrorStateUnavailable, "the answer could not be built")
		return
	}
	if err := s.auditPersonAct(ctx, caller, repo, credential, StatusOK); err != nil {
		s.log.Error("credsvc: a config mirror's audit line was not written", "error", err)
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the act could not be audited")
		return
	}
	writeReadAnswer(w, ans)
}

func escapePath(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}
