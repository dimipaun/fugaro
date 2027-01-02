package fake

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

func TestLandReadAnswersOnlyForARecordedHead(t *testing.T) {
	ctx, sha := context.Background(), strings.Repeat("a", 40)
	p := &Provider{Repo: "acme/web", State: State{PRs: []PRState{{
		PR: gitprov.PR{Number: 1}, Spec: gitprov.PRSpec{Branch: "fugaro/x", Base: "main"}, Head: sha}}}}
	if got, err := p.LandRead(ctx, 1, sha); err == nil || got.PR.Base != "main" {
		t.Fatalf("an unrecorded read = %+v, %v; want an error beside the pull request", got, err)
	}
	p.State.LandReads = map[string]gitprov.LandRead{sha: {Checks: gitprov.LandChecksPass}}
	if got, err := p.LandRead(ctx, 1, sha); err != nil || got.Checks != gitprov.LandChecksPass || got.PR.HeadSHA != sha || got.Fork {
		t.Fatalf("LandRead = %+v, %v", got, err)
	}
	if _, err := p.LandRead(ctx, 1, strings.Repeat("b", 40)); !errors.Is(err, gitprov.ErrHeadMoved) {
		t.Fatalf("another head = %v", err)
	}
}
