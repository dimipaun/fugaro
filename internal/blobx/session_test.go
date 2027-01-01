package blobx

import (
	"context"
	"testing"

	"golang.org/x/oauth2"

	"github.com/dimipaun/fugaro/internal/googlecred"
)

type sessionStub struct{ src oauth2.TokenSource }

func (s sessionStub) TokenSource(context.Context) oauth2.TokenSource         { return s.src }
func (s sessionStub) Person() (string, string)                               { return "", "" }
func (s sessionStub) FrontDoorToken(context.Context, string) (string, error) { return "", nil }
func (s sessionStub) PersonToken(context.Context) (string, error)            { return "", nil }
func TestOpenOnTheProjectsSession(t *testing.T) {
	t.Setenv(googlecred.EnvFile, "")
	t.Cleanup(googlecred.Reset)
	src := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "t"})
	googlecred.Register("one", func() googlecred.Provider { return sessionStub{src} }, "gs://fugaro-runs-one")
	b, err := Open(t.Context(), "gs://fugaro-runs-one")
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.tokenSrc != src || b.GCSName != "fugaro-runs-one" {
		t.Errorf("the bucket is on %v", b.tokenSrc)
	}
}
