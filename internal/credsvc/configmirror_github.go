package credsvc

// The config-mirror act's GitHub host (GM3, D4099). The prefix, the fences and
// the answer are configmirror.go's; this file is only how the same commit is
// made on GitHub. The installation token is minted here from the bundle's App
// key for the one mirror repository, held in this process and never answered,
// logged or audited. Only git data calls are made, so no workflow file can be
// touched through the API's own contents route, and the folder fence has
// already refused .github.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
)

// mirrorGitHubPermissions is the whole reach of the mirror's token: the write
// of one branch's contents and the metadata read every request needs. It is a
// subset of the run token's, so the App's installation already grants it.
var mirrorGitHubPermissions = map[string]string{"contents": "write", "metadata": "read"}

func (s *Server) mirrorGitHub(ctx context.Context, m mirrorJob) {
	br, w, caller, file, content := m.br, m.w, m.caller, m.file, m.content
	credential := config.GitHubAppKeySecret
	refuse := func(status int, typ, msg string) {
		s.refusePersonAct(ctx, w, caller, br.slug, credential, status, typ, msg)
	}
	b, err := s.cfg.Bundles.Load(ctx)
	if err != nil {
		refuse(StatusUnavailable, ErrorStateUnavailable, BundleRefusal(err))
		return
	}
	key, err := appKey(b)
	if err != nil {
		refuse(StatusUnavailable, ErrorStateUnavailable, err.Error())
		return
	}
	token, _, err := github.MintInstallationToken(ctx, github.Options{
		Owner: br.owner, Repo: br.name, AppID: m.appID, PrivateKey: key, HTTP: s.cfg.Client, Now: s.now,
	}, mirrorGitHubPermissions)
	if err != nil {
		var se *httpjson.StatusError
		if errors.As(err, &se) && se.Status == http.StatusNotFound {
			ni := &github.NotInstalledError{AppID: m.appID, Repo: br.owner + "/" + br.name}
			refuse(StatusRequestRefused, ErrorRequestRefused, ni.Problem()+": install it in Settings, GitHub Apps")
			return
		}
		s.log.Warn("credsvc: the GitHub token of a config mirror could not be minted", "repository", br.slug)
		refuse(StatusUnavailable, ErrorStateUnavailable, "the GitHub token could not be minted")
		return
	}
	h := mirrorGitHubHost{c: s.cfg.Client, token: token, path: "/repos/" + url.PathEscape(br.owner) + "/" + url.PathEscape(br.name)}
	var info struct {
		DefaultBranch string `json:"default_branch"`
	}
	if st, err := h.get(ctx, "", &info); err != nil || st != http.StatusOK || info.DefaultBranch == "" {
		refuse(StatusUnavailable, ErrorStateUnavailable, "github.com did not answer the repository's default branch")
		return
	}
	if info.DefaultBranch == configMirrorBranch {
		refuse(StatusRequestRefused, ErrorRequestRefused, "the repository's default branch is "+configMirrorBranch+", which this act never writes")
		return
	}
	head, found, err := h.branchHead(ctx, configMirrorBranch)
	if err != nil {
		refuse(StatusUnavailable, ErrorStateUnavailable, "github.com did not answer the branch")
		return
	}
	parent := head
	if found {
		raw, st, err := h.raw(ctx, "/contents/"+escapePath(file)+"?ref="+url.QueryEscape(head))
		switch {
		case err == nil && st == http.StatusOK && bytes.Equal(raw, content):
			s.answerConfigMirror(ctx, w, caller, br.slug, credential, head)
			return
		case err != nil || (st != http.StatusOK && st != http.StatusNotFound):
			refuse(StatusUnavailable, ErrorStateUnavailable, "github.com did not answer the file")
			return
		}
	} else if parent, found, err = h.branchHead(ctx, info.DefaultBranch); err != nil || !found {
		refuse(StatusUnavailable, ErrorStateUnavailable, "github.com did not answer the default branch's head")
		return
	}
	if !s.mirrorWriteGate(ctx, w, caller, br.slug, credential) {
		return
	}
	commit, err := h.commit(ctx, configMirrorBranch, parent, head != "", file, m.msg, content)
	if err != nil {
		s.log.Warn("credsvc: a config mirror's push failed", "repository", br.slug)
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "github.com refused the push")
		return
	}
	ans, err := creds.MarshalConfigMirrorAnswer(commit, configMirrorBranch)
	if err != nil {
		s.refuse(w, StatusUnavailable, ErrorStateUnavailable, "the answer could not be built")
		return
	}
	writeReadAnswer(w, ans)
}

// mirrorGitHubHost is the few GitHub calls the act makes. Nothing it returns
// carries the token or GitHub's own text.
type mirrorGitHubHost struct {
	c     *http.Client
	token string
	path  string // /repos/{owner}/{name}
}

func (h mirrorGitHubHost) send(ctx context.Context, method, p string, in any) ([]byte, int, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, 0, errors.New("the request could not be built")
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, github.DefaultBaseURL+h.path+p, body)
	if err != nil {
		return nil, 0, errors.New("the request could not be built")
	}
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Accept", "application/vnd.github.raw+json")
	req.Header.Set("X-Github-Api-Version", "2022-11-28")
	c := h.c
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, 0, errors.New("github.com could not be reached")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, personActMaxAnswer))
	if err != nil {
		return nil, 0, errors.New("github.com's answer could not be read")
	}
	return data, resp.StatusCode, nil
}

func (h mirrorGitHubHost) raw(ctx context.Context, p string) ([]byte, int, error) {
	return h.send(ctx, http.MethodGet, p, nil)
}

func (h mirrorGitHubHost) get(ctx context.Context, p string, out any) (int, error) {
	data, st, err := h.send(ctx, http.MethodGet, p, nil)
	if err != nil || st != http.StatusOK {
		return st, err
	}
	if json.Unmarshal(data, out) != nil {
		return st, errors.New("github.com's answer is not JSON")
	}
	return st, nil
}

// write answers the new object's sha (a ref's own answer has none, and its
// caller ignores it).
func (h mirrorGitHubHost) write(ctx context.Context, method, p string, in any) (string, error) {
	data, st, err := h.send(ctx, method, p, in)
	if err != nil {
		return "", err
	}
	if st < 200 || st > 299 {
		return "", errors.New("github.com refused the call")
	}
	var out struct {
		SHA string `json:"sha"`
	}
	_ = json.Unmarshal(data, &out)
	return out.SHA, nil
}

// branchHead is the exact ref's commit, found false on a 404. The exact-ref
// route is used because the matching-refs one answers by prefix.
func (h mirrorGitHubHost) branchHead(ctx context.Context, branch string) (string, bool, error) {
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	st, err := h.get(ctx, "/git/ref/heads/"+escapePath(branch), &ref)
	switch {
	case err != nil:
		return "", false, err
	case st == http.StatusNotFound:
		return "", false, nil
	case st != http.StatusOK || ref.Object.SHA == "":
		return "", false, errors.New("github.com did not answer the ref")
	}
	return ref.Object.SHA, true, nil
}

// commit writes file on top of parent and moves branch to it: a fast-forward
// only (force false), so a head that moved since it was read refuses the push
// instead of being overwritten. A branch not yet there is created at the commit.
func (h mirrorGitHubHost) commit(ctx context.Context, branch, parent string, exists bool, file, message string, content []byte) (string, error) {
	var pc struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if st, err := h.get(ctx, "/git/commits/"+url.PathEscape(parent), &pc); err != nil || st != http.StatusOK || pc.Tree.SHA == "" {
		return "", errors.New("the parent commit could not be read")
	}
	blob, err := h.write(ctx, http.MethodPost, "/git/blobs", map[string]string{"content": base64.StdEncoding.EncodeToString(content), "encoding": "base64"})
	if err != nil || blob == "" {
		return "", errors.New("the blob was refused")
	}
	tree, err := h.write(ctx, http.MethodPost, "/git/trees", map[string]any{
		"base_tree": pc.Tree.SHA,
		"tree":      []map[string]string{{"path": file, "mode": "100644", "type": "blob", "sha": blob}},
	})
	if err != nil || tree == "" {
		return "", errors.New("the tree was refused")
	}
	sha, err := h.write(ctx, http.MethodPost, "/git/commits", map[string]any{"message": message, "tree": tree, "parents": []string{parent}})
	if err != nil || sha == "" {
		return "", errors.New("the commit was refused")
	}
	if exists {
		_, err = h.write(ctx, http.MethodPatch, "/git/refs/heads/"+escapePath(branch), map[string]any{"sha": sha, "force": false})
	} else {
		_, err = h.write(ctx, http.MethodPost, "/git/refs", map[string]string{"ref": "refs/heads/" + branch, "sha": sha})
	}
	if err != nil {
		return "", err
	}
	return sha, nil
}
