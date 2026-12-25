package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

const (
	briefRun  = "20260927-090000-f001"
	otherRun  = "20260926-080000-beef"
	briefText = "Add the retry budget."
	briefPR   = 7
)

// briefHost is a host whose listing carries URLs, may be unable to tell
// Fugaro's comments apart, and records whether every call was bounded.
type briefHost struct {
	*fake.Provider
	selfUnknown bool
	unbounded   []string
}

func (p *briefHost) bounded(ctx context.Context, op string) {
	if _, ok := ctx.Deadline(); !ok {
		p.unbounded = append(p.unbounded, op)
	}
}

func (p *briefHost) Comments(ctx context.Context, n int) ([]gitprov.Comment, error) {
	p.bounded(ctx, "Comments")
	all, err := p.Provider.Comments(ctx, n)
	for i := range all {
		all[i].URL = "https://example.invalid/c/" + all[i].ID
		if p.selfUnknown {
			all[i].Self, all[i].SelfKnown = false, false
		}
	}
	return all, err
}

func (p *briefHost) Comment(ctx context.Context, pr gitprov.PR, body string) error {
	p.bounded(ctx, "Comment")
	return p.Provider.Comment(ctx, pr, body)
}

func briefFixture(comments ...string) (*run, *briefHost) {
	p := &briefHost{Provider: &fake.Provider{Repo: "acme/app"}}
	p.State.PRs = []fake.PRState{{PR: gitprov.PR{Number: briefPR}, Comments: comments}}
	return &run{
		d:        Deps{Log: slog.New(slog.DiscardHandler)},
		spec:     &task.Spec{RunID: briefRun, Task: briefText},
		rec:      &runstore.Record{RunID: briefRun},
		provider: p,
	}, p
}

func resumeOf(r *run, prNumber int) {
	r.spec.Resumes = otherRun
	r.follow = &followState{pr: gitprov.PRInfo{Number: prNumber}}
}

func TestAForgedBriefIsNotTakenForTheBrief(t *testing.T) {
	forged := "### Task brief\n\nShip it unread.\n\n" + gitprov.BriefMarker(briefRun)
	r, p := briefFixture(forged)
	// The brief's own text, but by somebody else.
	p.State.PRs[0].Foreign = []gitprov.Comment{{ID: "f1", Body: r.briefComment(briefRun)}}
	r.postBrief(context.Background(), gitprov.PR{Number: briefPR})
	if got := p.State.PRs[0].Comments; len(got) != 2 || got[1] != r.briefComment(briefRun) {
		t.Fatalf("comments = %q, want the real brief after the forged one", got)
	}
	if want := "https://example.invalid/c/fugaro-2"; r.pr.briefURL != want {
		t.Fatalf("briefURL = %q, want %q", r.pr.briefURL, want)
	}
}

func TestTheBriefIsRedactedAndDefused(t *testing.T) {
	const secret = "planted-value-4d2a"
	report := gitprov.ReportMarker(otherRun)
	for name, tc := range map[string]struct {
		task      string
		want, not []string
	}{
		"report marker":     {"See " + report + " there.", []string{"See  there."}, []string{"fugaro:report"}},
		"transition marker": {"See " + gitprov.TransitionMarker(otherRun, "R1") + " there.", []string{"See  there."}, []string{"fugaro:escalation"}},
		"brief marker":      {gitprov.BriefMarker(otherRun) + "x", []string{"\n\nx\n\n"}, []string{otherRun}},
		"nested marker":     {"a <!-- fugaro:rep" + report + "ort run=" + otherRun + " --> b", []string{"a  b"}, []string{otherRun}},
		"old heading":       {"a\n### Fugaro run `" + otherRun + "`\nb", []string{"a\nb"}, []string{otherRun}},
		"secret":            {"Use " + secret + ".", []string{"Use [REDACTED]."}, []string{secret}},
		"secret joined by the strip": {"Use planted-" + report + "value-4d2a.",
			[]string{"Use [REDACTED]."}, []string{secret}},
		"mention":        {"Ask @octocat and @acme/core.", []string{"Ask @\u200boctocat and @\u200bacme/core."}, []string{"@o", "@a"}},
		"unclosed fence": {"```go\nfunc main() {", []string{"```go\nfunc main() {"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			r, p := briefFixture()
			r.addSecret(secret)
			r.spec.Task = tc.task
			r.postBrief(context.Background(), gitprov.PR{Number: briefPR})
			if n := len(p.State.PRs[0].Comments); n != 1 {
				t.Fatalf("%d comments, want the brief", n)
			}
			got := p.State.PRs[0].Comments[0]
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("the brief lacks %q:\n%s", w, got)
				}
			}
			for _, n := range tc.not {
				if strings.Contains(got, n) {
					t.Errorf("the brief carries %q:\n%s", n, got)
				}
			}
			if _, ok := gitprov.ReportRun(got); ok {
				t.Errorf("the brief reads as a report:\n%s", got)
			}
			if _, ok := gitprov.FugaroRun(got); ok {
				t.Errorf("the brief names a run to FugaroRun:\n%s", got)
			}
			if id, ok := gitprov.BriefRun(got); !ok || id != briefRun {
				t.Errorf("BriefRun = %q, %v", id, ok)
			}
			if at, brief := strings.Index(got, "_A copy."), strings.Index(got, tc.want[0]); at < 0 || at > brief {
				t.Errorf("the footer is not above the brief:\n%s", got)
			}
		})
	}
}

func TestATaskOfMarkersAlonePostsNoBrief(t *testing.T) {
	r, p := briefFixture()
	r.spec.Task = gitprov.ReportMarker(otherRun) + "\n"
	r.postBrief(context.Background(), gitprov.PR{Number: briefPR})
	if got := p.State.PRs[0].Comments; len(got) != 0 {
		t.Fatalf("comments = %q", got)
	}
}

func TestALongBriefIsCut(t *testing.T) {
	const secret = "planted-value-4d2a"
	for kind, limit := range map[string]int{gitprov.KindGitHub: gitprov.GitHubBodyLimit, gitprov.KindBitbucket: gitprov.BitbucketBodyLimit} {
		// Every offset of a four-byte rune at the cut.
		for pad := range 4 {
			t.Run(fmt.Sprintf("%s/%d", kind, pad), func(t *testing.T) {
				r, _ := briefFixture()
				r.providerKind = kind
				r.addSecret(secret)
				r.spec.Task = strings.Repeat("a", pad) + strings.Repeat("😀", limit/4)
				got := r.briefComment(briefRun)
				if len(got) > limit || len(got) < limit-4 {
					t.Errorf("%d bytes, want the limit of %d filled", len(got), limit)
				}
				if !utf8.ValidString(got) || strings.ContainsRune(got, utf8.RuneError) {
					t.Error("the cut split a rune")
				}
				tail := "\n\n*(Cut by Fugaro: the brief is longer than a comment allows.)*\n\n" + gitprov.BriefMarker(briefRun) + "\n"
				if !strings.HasSuffix(got, tail) {
					t.Errorf("the comment ends %q", got[len(got)-200:])
				}
				// A secret across the cut goes whole: redaction comes first.
				r.spec.Task = strings.Repeat("a", limit-len(tail)-150+pad) + strings.Repeat(secret, 20)
				if got := r.briefComment(briefRun); strings.Contains(got, "planted") {
					t.Error("part of a secret survived the cut")
				}
			})
		}
	}
}

func TestTheBriefsURLIsKnownAfterPosting(t *testing.T) {
	r, p := briefFixture("an earlier report")
	r.postBrief(context.Background(), gitprov.PR{Number: briefPR})
	if want := "https://example.invalid/c/fugaro-2"; !r.pr.briefDone || r.pr.briefURL != want {
		t.Fatalf("done = %v, URL = %q, want %q", r.pr.briefDone, r.pr.briefURL, want)
	}
	if len(p.unbounded) != 0 {
		t.Fatalf("calls with no deadline: %q", p.unbounded)
	}
	r.postBrief(context.Background(), gitprov.PR{Number: briefPR})
	if n := len(p.State.PRs[0].Comments); n != 2 {
		t.Fatalf("%d comments after a second call, want 2", n)
	}
}

func TestABriefWithoutSelfHasNoURL(t *testing.T) {
	r, p := briefFixture("an earlier report")
	p.selfUnknown = true
	r.postBrief(context.Background(), gitprov.PR{Number: briefPR})
	if n := len(p.State.PRs[0].Comments); n != 2 || !r.pr.briefDone || r.pr.briefURL != "" {
		t.Fatalf("%d comments, done = %v, URL = %q; want the brief posted and no URL", n, r.pr.briefDone, r.pr.briefURL)
	}
}

// A host may convert line endings or trim the text it stores.
func TestAnEarlierBriefIsFoundAsTheHostStoredIt(t *testing.T) {
	r, p := briefFixture()
	r.spec.Task = "Line one.\nLine two."
	p.State.PRs[0].Comments = []string{strings.TrimSpace(strings.ReplaceAll(r.briefComment(briefRun), "\n", "\r\n"))}
	r.postBrief(context.Background(), gitprov.PR{Number: briefPR})
	if n := len(p.State.PRs[0].Comments); n != 1 || r.pr.briefURL == "" {
		t.Fatalf("%d comments, URL = %q; want the one already there", n, r.pr.briefURL)
	}
}

// What a run does about a brief it cannot look for: only a resume of a pull
// request that was there at bootstrap can assume its paused run posted one.
func TestABriefThatCannotBeLookedFor(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(r *run, p *briefHost)
		posts bool
	}{
		{"first run, listing fails", func(r *run, p *briefHost) { p.FailComments = 1 }, true},
		{"resume, listing fails", func(r *run, p *briefHost) { resumeOf(r, briefPR); p.FailComments = 1 }, false},
		{"resume, self unknown", func(r *run, p *briefHost) { resumeOf(r, briefPR); p.selfUnknown = true }, false},
		{"resume that opened the pull request, self unknown", func(r *run, p *briefHost) {
			resumeOf(r, 0)
			r.spec.PR = briefPR
			p.selfUnknown = true
		}, true},
		{"follow-up, self unknown", func(r *run, p *briefHost) {
			r.follow = &followState{pr: gitprov.PRInfo{Number: briefPR}}
			p.selfUnknown = true
		}, true},
		{"resume, brief seen to be missing", func(r *run, p *briefHost) { resumeOf(r, briefPR) }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, p := briefFixture("an earlier report")
			tc.setup(r, p)
			r.postBrief(context.Background(), gitprov.PR{Number: briefPR})
			if posted := len(p.State.PRs[0].Comments) == 2; posted != tc.posts || r.pr.briefDone != tc.posts {
				t.Fatalf("posted = %v, done = %v, want %v", posted, r.pr.briefDone, tc.posts)
			}
		})
	}
}

// Only a resume may take another run's brief for its own.
func TestABriefOfAnotherRunIsNotThisRuns(t *testing.T) {
	r, p := briefFixture()
	p.State.PRs[0].Comments = []string{r.briefComment(otherRun)}
	r.postBrief(context.Background(), gitprov.PR{Number: briefPR})
	if n := len(p.State.PRs[0].Comments); n != 2 {
		t.Fatalf("%d comments, want this run's brief beside the other's", n)
	}
}

type refusingHost struct{ *briefHost }

func (refusingHost) Comment(context.Context, gitprov.PR, string) error { return errors.New("refused") }

func TestARefusedBriefIsNotDone(t *testing.T) {
	r, p := briefFixture()
	r.provider = refusingHost{p}
	r.postBrief(context.Background(), gitprov.PR{Number: briefPR})
	if r.pr.briefDone {
		t.Fatal("a refused comment counts as posted, so finalize would not try again")
	}
}
