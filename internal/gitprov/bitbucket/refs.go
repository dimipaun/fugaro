package bitbucket

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// ResolveRef returns the commit a branch or tag name points at. It reads the
// ref list (GET .../refs, the call the person proxy admits), which answers
// branches and tags in one page, so a name held by both is refused as
// ls-remote would. The filter is only a narrowing: the commit is taken from an
// entry whose name equals name exactly.
func (p *Provider) ResolveRef(ctx context.Context, name string) (string, error) {
	q := url.Values{"q": {`name="` + escapeBBQL(name) + `"`}}
	path := "/repositories/" + url.PathEscape(p.o.Workspace) + "/" + url.PathEscape(p.o.Slug) + "/refs?" + q.Encode()
	var page struct {
		Values []struct {
			Name   string `json:"name"`
			Target struct {
				Hash string `json:"hash"`
			} `json:"target"`
		} `json:"values"`
	}
	if err := p.api.Do(ctx, http.MethodGet, path, nil, &page); err != nil {
		return "", err
	}
	hash, n := "", 0
	for _, r := range page.Values {
		if r.Name == name {
			hash, n = r.Target.Hash, n+1
		}
	}
	switch {
	case n == 0:
		return "", &httpjson.StatusError{
			Method: http.MethodGet, URL: path, Status: http.StatusNotFound,
			Body: "no branch or tag named " + pluginwire.Printable(name),
		}
	case n > 1:
		return "", fmt.Errorf("%s is both a branch and a tag", pluginwire.Printable(name))
	case !gitops.ValidCommitSHA(hash):
		return "", fmt.Errorf("%s resolved to %s, which is not a full commit", pluginwire.Printable(name), pluginwire.Printable(hash))
	}
	return hash, nil
}
