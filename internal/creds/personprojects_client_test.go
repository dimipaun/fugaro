package creds

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPersonProjectsClient(t *testing.T) {
	status, body := http.StatusOK, `{"repositories":[{"repository":"bitbucket/ws/a","key":"core"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != PersonProjectsPath || r.Header.Get(PersonIdentityHeader) != "tok" {
			t.Errorf("asked %s with identity %q", r.URL.Path, r.Header.Get(PersonIdentityHeader))
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c := &ServicePersonProjects{URL: srv.URL, HTTP: srv.Client(), IDToken: func(context.Context) (string, error) { return "tok", nil }}
	ans, err := c.PersonProjects(context.Background(), PersonProjectsRequest{Repositories: []string{"bitbucket/ws/a"}})
	if err != nil || len(ans.Repositories) != 1 || ans.Repositories[0].Key != "core" {
		t.Fatalf("answer = %+v, %v", ans, err)
	}
	status, body = http.StatusForbidden, `{"message":"not for a workspace service"}`
	if _, err := c.PersonProjects(context.Background(), PersonProjectsRequest{}); !errors.Is(err, ErrPersonProjects) || !strings.Contains(err.Error(), "workspace service") {
		t.Fatalf("refusal = %v", err)
	}
}
