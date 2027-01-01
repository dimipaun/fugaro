package imagecheck

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"google.golang.org/api/option"
	htransport "google.golang.org/api/transport/http"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/googlecred"
)

// ErrManifestUnknown means the registry has no such tag or digest.
var ErrManifestUnknown = errors.New("the registry has no such manifest")

// manifestAccept are the manifest types a digest may be of: a multi-arch
// index or a single-platform manifest, OCI or Docker.
var manifestAccept = []string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.docker.distribution.manifest.v2+json",
	"application/vnd.oci.image.manifest.v1+json",
}

var (
	repoNameRE  = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)*$`)
	tagRE       = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	arHostRE    = regexp.MustCompile(`^[a-z0-9-]+-docker\.pkg\.dev$`)
	cloudScopes = []string{"https://www.googleapis.com/auth/cloud-platform"}
)

// Registry reads image digests with a HEAD of the manifest (the OCI
// distribution API). Artifact Registry (*-docker.pkg.dev) is read with
// Google's Application Default Credentials: the job account's metadata
// server token in the check job, the operator's ADC locally. Any other
// registry, ghcr.io included, is read anonymously, with a pull token
// from the registry's own token endpoint when it asks for one.
type Registry struct {
	// HTTP reads the anonymous registries; nil is a plain client.
	HTTP *http.Client
	// Google reads Artifact Registry; nil is a client on Project's credential,
	// made on first use.
	Google *http.Client
	// Project is the GCP project whose sign-in reads Artifact Registry; "" is ADC.
	Project string
	// Endpoint is a registry host's base URL; nil is https://<host>.
	Endpoint func(host string) string

	once      sync.Once
	googleErr error
}

// Digest is the digest ref's manifest has now: ref itself when it is
// pinned by digest. A missing tag is ErrManifestUnknown.
//
// An index's digest is the index's own: a base image is one, and records
// hold it as such.
func (r *Registry) Digest(ctx context.Context, ref string) (string, error) {
	_, _, tag, err := parseImageRef(ref)
	if err != nil {
		return "", err
	}
	if gcp.IsDigest(tag) {
		return tag, nil
	}
	res, err := r.fetch(ctx, http.MethodHead, ref)
	return res.digest, err
}

// AMD64Digest is Digest, except that an index answers its linux/amd64
// child: what Cloud Run and Batch run of it, and what a build record names
// once a catalog tag also carries an ARM half (D4522).
func (r *Registry) AMD64Digest(ctx context.Context, ref string) (string, error) {
	digest, platforms, err := r.index(ctx, ref)
	if err != nil || platforms == nil {
		return digest, err
	}
	child := platforms["linux/amd64"]
	if child == "" {
		return "", fmt.Errorf("%s: its index has no linux/amd64 image", ref)
	}
	return child, nil
}

// Platforms is the image digest of each "os/arch" of the index ref names, nil
// when ref names a single image.
func (r *Registry) Platforms(ctx context.Context, ref string) (map[string]string, error) {
	_, platforms, err := r.index(ctx, ref)
	return platforms, err
}

// index reads ref's digest and, when it is an index, its children.
func (r *Registry) index(ctx context.Context, ref string) (string, map[string]string, error) {
	host, name, tag, err := parseImageRef(ref)
	if err != nil {
		return "", nil, err
	}
	digest := tag
	if !gcp.IsDigest(tag) {
		head, err := r.fetch(ctx, http.MethodHead, ref)
		if err != nil || !isIndexType(head.mediaType) {
			return head.digest, nil, err
		}
		digest = head.digest
	}
	// By digest, so a tag that moves between the two reads cannot mix them.
	got, err := r.fetch(ctx, http.MethodGet, host+"/"+name+"@"+digest)
	if err != nil || !isIndexType(got.mediaType) {
		return digest, nil, err
	}
	if fmt.Sprintf("sha256:%x", sha256.Sum256(got.body)) != digest {
		return "", nil, fmt.Errorf("%s: the registry sent an index that does not hash to %s", ref, digest)
	}
	var ix struct {
		Manifests []struct {
			Digest   string `json:"digest"`
			Platform struct {
				OS           string `json:"os"`
				Architecture string `json:"architecture"`
			} `json:"platform"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(got.body, &ix); err != nil {
		return "", nil, fmt.Errorf("%s: its index is not JSON: %w", ref, err)
	}
	platforms := map[string]string{}
	for _, m := range ix.Manifests {
		p := m.Platform.OS + "/" + m.Platform.Architecture
		if gcp.IsDigest(m.Digest) && platforms[p] == "" {
			platforms[p] = m.Digest
		}
	}
	return digest, platforms, nil
}

func isIndexType(mediaType string) bool {
	return mediaType == manifestAccept[0] || mediaType == manifestAccept[1]
}

// fetch reads ref's manifest with the credentials its host takes.
func (r *Registry) fetch(ctx context.Context, method, ref string) (manifest, error) {
	host, name, tag, err := parseImageRef(ref)
	if err != nil {
		return manifest{}, err
	}
	base := "https://" + host
	if r.Endpoint != nil {
		base = strings.TrimSuffix(r.Endpoint(host), "/")
	}
	u := base + "/v2/" + name + "/manifests/" + tag
	if arHostRE.MatchString(host) {
		hc, err := r.googleClient(ctx)
		if err != nil {
			return manifest{}, err
		}
		return readManifest(ctx, hc, method, u, "", ref)
	}
	hc := r.HTTP
	if hc == nil {
		hc = &http.Client{}
	}
	m, err := readManifest(ctx, hc, method, u, "", ref)
	var ch *challengeError
	if !errors.As(err, &ch) {
		return m, err
	}
	token, err := anonymousToken(ctx, hc, ch.header, name, base)
	if err != nil {
		return manifest{}, fmt.Errorf("%s: %w", ref, err)
	}
	return readManifest(ctx, hc, method, u, token, ref)
}

// HasManifest reports whether the registry still holds ref's manifest. ref
// must be pinned by digest: the lock entry's own digest is what a caller has,
// and a tag answers a different question. It is the read Digest cannot make —
// Digest hands a digest-pinned ref straight back, because the digest is what
// its caller wanted, and this asks whether that digest is still there.
//
// A registry that answers 404 is (false, nil): the manifest is gone, which is
// the state a crash between §9's two deletes leaves (design §9, the lock entry
// doctor reports). Every other failure is an error, because a read that did
// not answer is not the same fact as a manifest that is not there.
func (r *Registry) HasManifest(ctx context.Context, ref string) (bool, error) {
	host, name, digest, err := parseImageRef(ref)
	if err != nil {
		return false, err
	}
	if !gcp.IsDigest(digest) {
		return false, fmt.Errorf("reading %s: it is not pinned by digest, and whether a digest is still there is this read's question", ref)
	}
	base := "https://" + host
	if r.Endpoint != nil {
		base = strings.TrimSuffix(r.Endpoint(host), "/")
	}
	u := base + "/v2/" + name + "/manifests/" + digest
	hc := r.HTTP
	if arHostRE.MatchString(host) {
		if hc, err = r.googleClient(ctx); err != nil {
			return false, err
		}
	} else if hc == nil {
		hc = &http.Client{}
	}
	_, err = readManifest(ctx, hc, http.MethodHead, u, "", ref)
	switch {
	case errors.Is(err, ErrManifestUnknown):
		return false, nil
	case err != nil:
		return false, err
	}
	return true, nil
}

// CanPush reports why this caller may not push to ref's repository: it starts
// a blob upload, which the registry admits only for a writer, and leaves the
// session to expire.
func (r *Registry) CanPush(ctx context.Context, ref string) error {
	host, name, _, err := parseImageRef(ref)
	if err != nil {
		return err
	}
	if !arHostRE.MatchString(host) {
		return fmt.Errorf("%s is not in Artifact Registry", ref)
	}
	base := "https://" + host
	if r.Endpoint != nil {
		base = strings.TrimSuffix(r.Endpoint(host), "/")
	}
	hc, err := r.googleClient(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v2/"+name+"/blobs/uploads/", nil)
	if err != nil {
		return err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("asking the registry about a push: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusAccepted {
		return fmt.Errorf("you may not push to the shared registry (HTTP %d)", resp.StatusCode)
	}
	return nil
}

// DeleteManifest removes the manifest ref names from its registry, which is
// how `fugaro image prune` takes a shared image away (design §9).
//
// ref must be pinned by digest — the lock entry's own digest, or a build
// record's, is what a caller has, and a tag is not what a delete names: the
// shared image's name is untagged (§2.6) and its only tag is the registry's
// own moving `latest`, which deleting would leave pointing at nothing.
//
// Only Artifact Registry is deleted from, with the ADC client Digest reads
// with: a shared image and a repository's own image both live in the
// installation's Artifact Registry, and the anonymous path a public registry
// is read through carries a pull token, which cannot delete. A registry
// missing the manifest is ErrManifestUnknown — already gone, which is the
// state a crash between §9's two deletes leaves and the one a rerun
// finishes.
func (r *Registry) DeleteManifest(ctx context.Context, ref string) error {
	host, name, digest, err := parseImageRef(ref)
	if err != nil {
		return err
	}
	if !gcp.IsDigest(digest) {
		return fmt.Errorf("deleting %s: it is not pinned by digest, and a tag is not what an image's removal names", ref)
	}
	if !arHostRE.MatchString(host) {
		return fmt.Errorf("deleting %s: only this installation's Artifact Registry images can be removed", ref)
	}
	base := "https://" + host
	if r.Endpoint != nil {
		base = strings.TrimSuffix(r.Endpoint(host), "/")
	}
	hc, err := r.googleClient(ctx)
	if err != nil {
		return err
	}
	u := base + "/v2/" + name + "/manifests/" + digest
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", strings.Join(manifestAccept, ", "))
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("deleting %s's manifest: %w", ref, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	switch {
	case resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusOK:
		return nil
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("%s: %w", ref, ErrManifestUnknown)
	}
	return fmt.Errorf("deleting %s's manifest: HTTP %d", ref, resp.StatusCode)
}

func (r *Registry) googleClient(ctx context.Context) (*http.Client, error) {
	if r.Google != nil {
		return r.Google, nil
	}
	r.once.Do(func() {
		// The client outlives ctx: it serves every later read.
		r.Google, _, r.googleErr = htransport.NewClient(context.WithoutCancel(ctx),
			append(googlecred.ClientOptions(r.Project), option.WithScopes(cloudScopes...))...)
	})
	if r.googleErr != nil {
		return nil, fmt.Errorf("Google credentials for Artifact Registry: %w", r.googleErr)
	}
	return r.Google, nil
}

// challengeError is a 401 that names a bearer token endpoint.
type challengeError struct{ header string }

func (e *challengeError) Error() string { return "the registry asks for a token" }

// manifest is one manifest read: body is empty for a HEAD.
type manifest struct {
	digest, mediaType string
	body              []byte
}

func readManifest(ctx context.Context, hc *http.Client, method, u, token, ref string) (manifest, error) {
	var none manifest
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return none, err
	}
	req.Header.Set("Accept", strings.Join(manifestAccept, ", "))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return none, fmt.Errorf("reading %s's manifest: %w", ref, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return none, fmt.Errorf("reading %s's manifest: %w", ref, err)
	}
	switch {
	case resp.StatusCode == http.StatusOK:
		d := resp.Header.Get("Docker-Content-Digest")
		if !gcp.IsDigest(d) {
			return none, fmt.Errorf("the registry sent %s's manifest without a sha256 digest", ref)
		}
		mediaType, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
		return manifest{d, strings.TrimSpace(mediaType), body}, nil
	case resp.StatusCode == http.StatusNotFound:
		return none, fmt.Errorf("%s: %w", ref, ErrManifestUnknown)
	case resp.StatusCode == http.StatusUnauthorized && token == "":
		if h := resp.Header.Get("WWW-Authenticate"); strings.HasPrefix(strings.ToLower(h), "bearer ") {
			return none, &challengeError{header: h}
		}
	}
	return none, fmt.Errorf("reading %s's manifest: HTTP %d", ref, resp.StatusCode)
}

// anonymousToken fetches a pull token for name from the token endpoint a
// Bearer challenge names, without credentials. The endpoint must be https,
// or on the registry's own host (base): a plain-http URL elsewhere, such
// as the metadata server, is never asked.
func anonymousToken(ctx context.Context, hc *http.Client, header, name, base string) (string, error) {
	params := parseChallenge(header[len("bearer "):])
	realm, err := url.Parse(params["realm"])
	reg, _ := url.Parse(base)
	if err != nil || realm.Host == "" || (realm.Scheme != "https" && (reg == nil || realm.Scheme != reg.Scheme || realm.Host != reg.Host)) {
		return "", fmt.Errorf("the registry's token endpoint %q is not an https URL", params["realm"])
	}
	q := realm.Query()
	if s := params["service"]; s != "" {
		q.Set("service", s)
	}
	q.Set("scope", "repository:"+name+":pull")
	realm.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
	if err != nil {
		return "", err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("getting an anonymous pull token: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("getting an anonymous pull token: HTTP %d", resp.StatusCode)
	}
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return "", fmt.Errorf("the anonymous pull token: %w", err)
	}
	if body.Token == "" {
		body.Token = body.AccessToken
	}
	if body.Token == "" {
		return "", errors.New("the registry's token endpoint returned no token")
	}
	return body.Token, nil
}

// parseChallenge parses the key="value" pairs of a WWW-Authenticate
// challenge's parameters.
func parseChallenge(s string) map[string]string {
	out := map[string]string{}
	for s = strings.TrimSpace(s); s != ""; {
		k, rest, ok := strings.Cut(s, "=")
		if !ok {
			break
		}
		k = strings.ToLower(strings.TrimSpace(k))
		var v string
		if strings.HasPrefix(rest, `"`) {
			end := strings.Index(rest[1:], `"`)
			if end < 0 {
				break
			}
			v, rest = rest[1:end+1], rest[end+2:]
		} else {
			v, rest, _ = strings.Cut(rest, ",")
		}
		out[k] = v
		s = strings.TrimLeft(strings.TrimSpace(rest), ",")
		s = strings.TrimSpace(s)
	}
	return out
}

// parseImageRef splits an image reference into its registry host, its
// repository name and its tag or digest (latest when neither is given).
// A reference without a registry host is Docker Hub's.
func parseImageRef(ref string) (host, name, tagOrDigest string, err error) {
	bad := func() (string, string, string, error) {
		return "", "", "", fmt.Errorf("the image %q is not a registry/name[:tag|@digest] reference", ref)
	}
	rest := ref
	if i := strings.Index(rest, "@"); i >= 0 {
		named, digest := rest[:i], rest[i+1:]
		if !gcp.IsDigest(digest) {
			return bad()
		}
		// name[:tag]@digest is ONE reference (distribution/reference's own
		// grammar), and the pin keeps its version tag beside the digest. The
		// tag is redundant next to the digest but it must come off here: left
		// on, it stays part of the repository name, repoNameRE refuses the
		// whole reference and readBaseDigests logs "its base trigger is
		// skipped" on every check, forever, silently.
		if colon := strings.LastIndex(named, ":"); colon > strings.LastIndex(named, "/") {
			if !tagRE.MatchString(named[colon+1:]) {
				return bad()
			}
			named = named[:colon]
		}
		rest, tagOrDigest = named, digest
	}
	if slash := strings.LastIndex(rest, "/"); tagOrDigest == "" {
		if colon := strings.LastIndex(rest, ":"); colon > slash {
			rest, tagOrDigest = rest[:colon], rest[colon+1:]
			if !tagRE.MatchString(tagOrDigest) {
				return bad()
			}
		} else {
			tagOrDigest = "latest"
		}
	}
	first, remainder, ok := strings.Cut(rest, "/")
	if ok && (strings.ContainsAny(first, ".:") || first == "localhost") {
		host, name = first, remainder
	} else {
		host, name = "registry-1.docker.io", rest
		if !strings.Contains(name, "/") {
			name = "library/" + name
		}
	}
	if !repoNameRE.MatchString(name) {
		return bad()
	}
	return host, name, tagOrDigest, nil
}
