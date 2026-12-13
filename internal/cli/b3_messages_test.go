package cli

//fugaro:labels update

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

func TestCoordinatorRefusalsAreLaconic(t *testing.T) {
	for name, o := range map[string]*initOptions{
		"no firebase project": {coordinator: true},
		"--yes":               {coordinator: true, firebase: "p", yes: true},
		"--repo":              {coordinator: true, firebase: "p", repo: true},
	} {
		err := o.checkCoordinator()
		if err == nil {
			t.Fatalf("%s: not refused", name)
		}
		if n := utf8.RuneCountInString(err.Error()); n > 140 {
			t.Errorf("%s: %d characters: %q", name, n, err)
		}
	}
	err := (&initOptions{coordinator: true, repo: true}).checkRepo()
	if err == nil || utf8.RuneCountInString(err.Error()) > 140 {
		t.Errorf("--repo refusal = %v", err)
	}
}

func TestUnreadReasonCarriesTheStatusAndFits(t *testing.T) {
	t.Setenv("CLAUDECODE", "")
	for status, body := range map[int]string{
		http.StatusBadRequest: `{"error":"request_refused"}`,
		http.StatusForbidden:  `{"error":"unverified_run_identity"}`,
	} {
		got := unreadCause(t, status, body)
		if !strings.Contains(got, fmt.Sprintf("(HTTP %d)", status)) {
			t.Errorf("%d: no status in %q", status, got)
		}
		if n := utf8.RuneCountInString(got); n > 140 {
			t.Errorf("%d: %d characters: %q", status, n, got)
		}
	}
}

func TestUpdateGitCopyLineFitsTheScreen(t *testing.T) {
	long := strings.Repeat("o", 80) + "/" + strings.Repeat("r", 80)
	h := newGitCopyRig(t, copyBundleSeed(t), "")
	old := selfCommand
	selfCommand = func() string { return "/opt/homebrew/bin/fugaro" }
	t.Cleanup(func() { selfCommand = old })
	ids := gitCopyAppRepos(t, h, map[string]localcfg.Repo{
		long + "a": {Provider: "github", GitHubAppID: "1"},
		long + "b": {Provider: "github", GitHubAppID: "2"},
		long + "c": {Provider: "github", GitHubAppID: "3"},
	})
	h.sm.Seed(ids[long+"a"], nil, []byte(appKeyPEM(t)))
	h.sm.Seed(ids[long+"b"], nil, []byte(appKeyPEM(t)))
	h.sm.AllowAccess()
	h.copyNow(t)
	out := strings.TrimSpace(h.out.String())
	if !strings.HasSuffix(out, "/opt/homebrew/bin/fugaro creds set github-app-key") {
		t.Errorf("the command was cut: %q", out)
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "GitHub App key") && utf8.RuneCountInString(l) > 140 {
			t.Errorf("%d characters: %q", utf8.RuneCountInString(l), l)
		}
	}
}

func TestJobImagesUnreadLineFits(t *testing.T) {
	got := jobImagesUnreadLine(1, 3, map[string]bool{strings.Repeat("x", 400): true})
	if n := utf8.RuneCountInString(got); n > 140 {
		t.Errorf("%d characters: %q", n, got)
	}
}
