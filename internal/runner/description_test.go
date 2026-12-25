package runner_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/runner"
)

const (
	noticeLine   = "> Fugaro rewrites this description. Put notes in comments."
	pendingLine  = "The agent's account goes here when the run ends."
	noPRFileLine = "The agent wrote no pr.md."
	unlinkedTask = `**Task:** ` + firstTask + ` · full brief in the "Task brief" comment`
	linkedTask   = "**Task:** " + firstTask + " · [full brief](https://example.invalid/pr/1#fugaro-1)"
)

// described is the description outside the status section that holds account
// under the notice and a task line.
func described(taskLine, account string) string {
	return noticeLine + "\n\n" + taskLine + "\n\n" + account
}

// outside is pull request 1's description without its status section.
func outside(t *testing.T, p *fake.Provider) string {
	t.Helper()
	return gitprov.StripStatus(onlyPR(t, p).Body)
}

// edited runs s after edit has changed the open pull request, as a person
// would while the run works.
func edited(h *harness, s step, edit func(pr *fake.PRState)) step {
	return func(t *testing.T, ctx context.Context, req agent.Request) (agent.Result, error) {
		edit(&h.provider.State.PRs[0])
		return s(t, ctx, req)
	}
}

func TestAnEditedDescriptionStillGetsTheAccount(t *testing.T) {
	h := prHarness(t, prCfg(t, 2, ""))
	_, err := h.run(t, implement("feature"), edited(h, review("ship", 0), func(pr *fake.PRState) {
		pr.Body = "A person's note.\n\n" + pr.Body
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := outside(t, h.provider), described(linkedTask, owedBody("Adds feature.txt.")); got != want {
		t.Fatalf("description:\n%s\nwant:\n%s", got, want)
	}
	if pr := onlyPR(t, h.provider); pr.Title != "Add feature" || !strings.Contains(pr.Body, "**Ready for review**") {
		t.Fatalf("title %q, body:\n%s", pr.Title, pr.Body)
	}
}

func TestARenamedPullRequestKeepsItsTitle(t *testing.T) {
	h := prHarness(t, prCfg(t, 2, ""))
	rec, err := h.run(t, implement("feature"), edited(h, review("ship", 0), func(pr *fake.PRState) {
		pr.Title = "A person's title"
	}))
	mustReady(t, rec, err)
	if pr := onlyPR(t, h.provider); pr.Title != "A person's title" || !strings.Contains(pr.Body, "Adds feature.txt.") {
		t.Fatalf("title %q, body:\n%s", pr.Title, pr.Body)
	}
	if rec.PR.TitleDigest == "" || rec.PR.Desc != "" {
		t.Fatalf("record's pr = %+v, want the title's digest and no desc", rec.PR)
	}
}

func TestTheDraftNeverShowsAPartialAccount(t *testing.T) {
	h := prHarness(t, prCfg(t, 2, ""))
	var title, body string
	// implement has written its pr.md by the time the draft opens.
	_, err := h.run(t, implement("feature"), probe(func(t *testing.T) {
		title, body = onlyPR(t, h.provider).Title, outside(t, h.provider)
	}, review("ship", 0)))
	if err != nil {
		t.Fatal(err)
	}
	if want := described(linkedTask, pendingLine); title != firstTask || body != want {
		t.Fatalf("draft: title %q, description:\n%s\nwant:\n%s", title, body, want)
	}
}

func TestTheTaskLineLinksTheBrief(t *testing.T) {
	run := func(t *testing.T, fails int) (draft, final string) {
		h := prHarness(t, prCfg(t, 2, ""))
		// The listings before and after the draft's brief fail, and
		// finalize's two do when fails says so.
		h.provider.FailComments = fails
		_, err := h.run(t, implement("feature"), probe(func(t *testing.T) { draft = outside(t, h.provider) }, review("ship", 0)))
		if err != nil {
			t.Fatal(err)
		}
		return draft, outside(t, h.provider)
	}
	t.Run("URL known", func(t *testing.T) {
		draft, final := run(t, 0)
		if !strings.Contains(draft, linkedTask) || !strings.Contains(final, linkedTask) {
			t.Fatalf("draft:\n%s\nfinal:\n%s", draft, final)
		}
	})
	t.Run("URL unknown", func(t *testing.T) {
		draft, final := run(t, 2)
		if !strings.Contains(draft, unlinkedTask) || !strings.Contains(final, unlinkedTask) {
			t.Fatalf("draft:\n%s\nfinal:\n%s", draft, final)
		}
	})
	t.Run("posted at finalize only", func(t *testing.T) {
		h := newHarness(t, prCfg(t, 2, ""), nil)
		h.deps.OpenProvider = gitprov.Static(&failPosts{Provider: h.provider, n: 1})
		if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
			t.Fatal(err)
		}
		if got := outside(t, h.provider); !strings.Contains(got, linkedTask) {
			t.Fatalf("description:\n%s", got)
		}
	})
}

func TestTheTaskLineUsesTheAgentsSummary(t *testing.T) {
	const md = "# Add it\n\n## Task\n\nAdd a feature flag. Keep the default off.\n\n---\n\nI added it."
	h := prHarness(t, prCfg(t, 2, ""))
	if _, err := h.run(t, writesState(implement("feature"), "pr.md", md), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	want := described(strings.Replace(linkedTask, firstTask, "Add a feature flag. Keep the default off.", 1), owedBody("---\n\nI added it."))
	if got := outside(t, h.provider); got != want {
		t.Fatalf("description:\n%s\nwant:\n%s", got, want)
	}
}

// What the agent wrote as one paragraph, or as a title alone, is still its
// account: neither an empty one nor "wrote no pr.md" is true of it.
func TestAnAccountThatIsOnlyASummaryIsKept(t *testing.T) {
	for name, tc := range map[string]struct{ md, want string }{
		"one paragraph": {"# Add it\n\n## Task\n\nAdd a flag. I added it.", "## Task\n\nAdd a flag. I added it."},
		"a title alone": {"# Add the flag, tested", "Add the flag, tested"},
		"no title text": {"#\n\nI added it.", "I added it."},
	} {
		t.Run(name, func(t *testing.T) {
			h := prHarness(t, prCfg(t, 2, ""))
			h.noHandBack = true
			if _, err := h.run(t, writesState(implement("feature"), "pr.md", tc.md), review("ship", 0)); err != nil {
				t.Fatal(err)
			}
			if got := outside(t, h.provider); !strings.HasSuffix(got, "\n\n"+tc.want) || strings.Contains(got, noPRFileLine) {
				t.Fatalf("description:\n%s\nwant the account %q", got, tc.want)
			}
		})
	}
}

func TestNoPRFileSaysSo(t *testing.T) {
	h := prHarness(t, prCfg(t, 2, ""))
	h.noHandBack = true
	if _, err := h.run(t, noAccount(implement("feature")), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	pr := onlyPR(t, h.provider)
	if got, want := outside(t, h.provider), described(linkedTask, noPRFileLine); got != want || pr.Title != firstTask {
		t.Fatalf("title %q, description:\n%s\nwant:\n%s", pr.Title, got, want)
	}
}

func TestAStoppedDraftGetsTheAccount(t *testing.T) {
	t.Run("a refused push", func(t *testing.T) {
		h := prHarness(t, prCfg(t, 3, ""))
		runRefused(t, h, implement("feature"), review("changes", 1), workflowCommit(), review("ship", 0))
		if got := outside(t, h.provider); !strings.HasPrefix(got, described(linkedTask, "Adds CI.")) {
			t.Fatalf("description:\n%s", got)
		}
	})
	t.Run("a flip that failed", func(t *testing.T) {
		h := prHarness(t, prCfg(t, 2, ""))
		h.deps.RetryDelay = time.Millisecond
		h.deps.OpenProvider = gitprov.Static(failFlip{h.provider})
		if _, err := h.run(t, implement("feature"), review("ship", 0)); err == nil {
			t.Fatal("the flip did not fail")
		}
		if got := outside(t, h.provider); !strings.HasPrefix(got, described(linkedTask, "Adds feature.txt.")) {
			t.Fatalf("description:\n%s", got)
		}
	})
}

// pausedDraft is a harness whose first run left account as its pr.md and is
// paused with body as pull request 1's description outside the status section.
func pausedDraft(t *testing.T, account, body string) *fuHarness {
	t.Helper()
	h := followUpHarness(t, "", func(h *harness) { h.noHandBack = true },
		writesState(commitOnly("feature"), "pr.md", account), review("ship", 0))
	pausedAs(t, h, runID)
	h.editState(t, func(st *fake.State) {
		pr := &st.PRs[0]
		pr.Title = "A title"
		pr.Body = gitprov.ReplaceStatus(body, "**Paused**")
	})
	return h
}

func TestAResumeSwapsThePendingLine(t *testing.T) {
	const (
		first  = "# Add it\n\n## Task\n\nAdd a feature.\n\nThe first run's account."
		person = "A person's note above.\n\n"
	)
	draft := described(linkedTask, pendingLine)
	section := func(b string) string { return b[strings.Index(b, statusBegin):] }
	cases := []struct {
		name          string
		account, body string
		answer        string // the resume's followup.md
		edit          func(body string) string
		want          string // outside the status section
		noSection     bool
	}{
		{name: "its own account", account: first, body: draft, answer: "The resume's account.",
			want: described(linkedTask, "The resume's account.")},
		{name: "the paused run's account", account: first, body: draft,
			want: described(linkedTask, "The first run's account.")},
		{name: "a paused run's one paragraph", account: "# Add it\n\n## Task\n\nAdd a feature. I added it.", body: draft,
			want: described(linkedTask, "## Task\n\nAdd a feature. I added it.")},
		{name: "no account at all", account: " ", body: draft, want: described(linkedTask, noPRFileLine)},
		{name: "a person's edits stay", account: first, body: person + "  " + pendingLine + " \n\nAnd below.",
			want: person + "The first run's account.\n\nAnd below."},
		{name: "CRLF", account: first, body: "Above.\r\n\r\n" + pendingLine + "\r\n\r\nBelow.\r\n",
			want: "Above.\r\n\r\nThe first run's account.\r\n\r\nBelow.\r\n"},
		{name: "no blank line around it", account: first, body: "Above.\n" + pendingLine + "\nBelow.", answer: "---\n\nMine.",
			want: "Above.\n\n---\n\nMine.\n\nBelow."},
		{name: "the line deleted", account: first, body: person + "No line.", want: person + "No line."},
		{name: "the line inside a sentence", account: first, body: "It said: " + pendingLine, want: "It said: " + pendingLine},
		{name: "the line only in the status section", account: first, body: person + "x",
			edit: func(b string) string { return strings.Replace(b, "**Paused**", pendingLine, 1) }, want: person + "x"},
		{name: "text below the status section", account: first, body: draft,
			edit: func(b string) string { return b + "\n\nA person's note below." },
			want: described(linkedTask, "The first run's account.") + "\n\nA person's note below."},
		{name: "the status section deleted", account: first, body: draft, edit: gitprov.StripStatus,
			want: described(linkedTask, "The first run's account."), noSection: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := pausedDraft(t, tc.account, tc.body)
			if tc.edit != nil {
				h.editState(t, func(st *fake.State) { st.PRs[0].Body = tc.edit(st.PRs[0].Body) })
			}
			h.followUpSpec(t, resumeTask(h, firstTask))
			work := commitOnly("resumed")
			if tc.answer != "" {
				work = withAnswer(work, tc.answer)
			}
			if _, err := h.run(t, work, review("ship", 0)); err != nil {
				t.Fatal(err)
			}
			pr := h.state(t).PRs[0]
			if got := gitprov.StripStatus(pr.Body); got != tc.want || pr.Title != "A title" {
				t.Fatalf("title %q, description:\n%q\nwant:\n%q", pr.Title, got, tc.want)
			}
			if has := strings.Contains(pr.Body, statusBegin); has == tc.noSection {
				t.Fatalf("status section: %v, body:\n%s", has, pr.Body)
			} else if has && strings.Contains(section(pr.Body), "**Paused**") {
				t.Fatalf("the status section is not the resume's:\n%s", pr.Body)
			}
		})
	}
}

// A stored account is published through the resume's own redactor: it may know
// a secret the paused run did not.
func TestAnEarlierAccountIsRedactedAgain(t *testing.T) {
	h := pausedDraft(t, "# Add it\n\nAn account.", described(linkedTask, pendingLine))
	prefix := strings.Replace(h.store.Prefix(), resumeID, runID, 1)
	if err := h.bucket.WriteAll(context.Background(), prefix+"pr.md", []byte("# Add it\n\nUses "+plantedSecret+" to log in."), nil); err != nil {
		t.Fatal(err)
	}
	h.followUpSpec(t, resumeTask(h, firstTask))
	if _, err := h.run(t, commitOnly("resumed"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	if got := h.state(t).PRs[0].Body; strings.Contains(got, plantedSecret) || !strings.Contains(got, "Uses [REDACTED] to log in.") {
		t.Fatalf("description:\n%s", got)
	}
}

func TestAFollowUpLeavesAPersonsDescriptionAlone(t *testing.T) {
	h := followUpHarness(t, "", nil)
	const body = "Written by a person.\n\n**Task:** " + firstTask + ` · full brief in the "Task brief" comment`
	h.editState(t, func(st *fake.State) { st.PRs[0].Title, st.PRs[0].Body = "Theirs", body })
	h.followUp(t, followID, runID, "Tidy up.")
	rec, err := h.run(t, withAnswer(implement("tidy"), "Tidied."), review("ship", 0))
	mustReady(t, rec, err)
	if pr := h.state(t).PRs[0]; pr.Title != "Theirs" || pr.Body != body {
		t.Fatalf("title %q, body:\n%s", pr.Title, pr.Body)
	}
}

func TestAResumeThatOpensThePullRequestWritesTheAccount(t *testing.T) {
	for name, tc := range map[string]struct {
		work step
		want string
	}{
		"its own":          {withAnswer(implement("resumed"), "The resume's account."), "The resume's account."},
		"the paused run's": {commitOnly("resumed"), "Adds feature.txt."},
	} {
		t.Run(name, func(t *testing.T) {
			h := followUpHarness(t, "", func(h *harness) { h.noHandBack = true }, implement("feature"), review("ship", 0))
			pausedNoPR(t, h)
			noPRResumeTask(t, h)
			if _, err := h.run(t, tc.work, review("ship", 0)); err != nil {
				t.Fatal(err)
			}
			pr := h.state(t).PRs[0]
			line := strings.Replace(linkedTask, firstTask, "Carry the change on", 1)
			if got := gitprov.StripStatus(pr.Body); pr.Title != "Carry the change on" || !strings.HasPrefix(got, described(line, tc.want)) {
				t.Fatalf("title %q, description:\n%s", pr.Title, got)
			}
		})
	}
}

func TestALongAccountIsCutAlone(t *testing.T) {
	h := newHarness(t, prCfg(t, 2, ""), ticketSpec("github:acme/app#12"))
	h.noHandBack = true
	long := "# Add it\n\n## Task\n\nAdd a feature.\n\n" + strings.Repeat("é", 100000)
	if _, err := h.run(t, writesState(implement("feature"), "pr.md", long), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	pr := onlyPR(t, h.provider)
	got := gitprov.StripStatus(pr.Body)
	if len(pr.Body) > gitprov.GitHubBodyLimit || !strings.Contains(pr.Body, statusEnd) {
		t.Fatalf("the body is %d bytes", len(pr.Body))
	}
	if !strings.HasPrefix(got, described(strings.Replace(linkedTask, firstTask, "Add a feature.", 1), "éé")) ||
		!strings.HasSuffix(got, "longer than a pull request allows.)*\n\nFixes #12") {
		t.Fatalf("starts %.300q\nends %q", got, got[len(got)-200:])
	}
}

func TestALongAccountIsCutToThePersonsRoom(t *testing.T) {
	person := strings.Repeat("p", 30000)
	h := pausedDraft(t, "# Add it\n\n"+strings.Repeat("a", 50000), person+"\n\n"+pendingLine)
	h.followUpSpec(t, resumeTask(h, firstTask))
	if _, err := h.run(t, commitOnly("resumed"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	body := h.state(t).PRs[0].Body
	if len(body) > gitprov.GitHubBodyLimit || !strings.HasPrefix(body, person+"\n\naaa") || !strings.Contains(body, "Truncated by Fugaro") || !strings.Contains(body, statusEnd) {
		t.Fatalf("%d bytes, ends %q", len(body), body[len(body)-300:])
	}
}

func TestTheFootersStay(t *testing.T) {
	h := newHarness(t, prCfg(t, 2, ""), ticketSpec("github:acme/app#12"))
	var draft string
	if _, err := h.run(t, implement("feature"), probe(func(t *testing.T) { draft = outside(t, h.provider) }, review("ship", 0))); err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string]string{"draft": draft, "final": outside(t, h.provider)} {
		if !strings.HasSuffix(got, "\n\nFixes #12") || strings.Count(got, "Fixes #12") != 1 {
			t.Errorf("%s description:\n%s", name, got)
		}
	}
}

func TestEarlyDraftOffHasTheNoticeAndTheTaskLine(t *testing.T) {
	h := prHarness(t, prCfg(t, 2, ", early_draft: false"))
	if _, err := h.run(t, implement("feature"), review("ship", 0)); err != nil {
		t.Fatal(err)
	}
	pr := onlyPR(t, h.provider)
	if want := described(linkedTask, owedBody("Adds feature.txt.")); pr.Body != want || pr.Title != "Add feature" {
		t.Fatalf("title %q, body:\n%s\nwant:\n%s", pr.Title, pr.Body, want)
	}
}

// The runner's own lines survive an agent that names a marker, and the brief
// is in its comment alone.
func TestTheDescriptionIsRedactedAndScrubbed(t *testing.T) {
	const mounted = "mounted-secret-value-1234"
	spec := ticketSpec("")
	spec.Task = "Log in with " + mounted + "\n\nThe rest of the brief."
	h := newHarness(t, prCfg(t, 2, ""), spec)
	h.noHandBack = true
	h.deps.Env = append(h.deps.Env, "RENAMED_TOKEN="+mounted, runner.SecretEnvsVar+"=RENAMED_TOKEN")
	md := "# Add it\n\n## Task\n\nParse the fugaro:status line.\n\nmounted-secret-<!-- fugaro:report run=x -->value-1234 is gone.\n"
	var draft string
	if _, err := h.run(t, writesState(implement("feature"), "pr.md", md), probe(func(t *testing.T) {
		draft = onlyPR(t, h.provider).Title + outside(t, h.provider)
	}, review("ship", 0))); err != nil {
		t.Fatal(err)
	}
	final := outside(t, h.provider)
	if all := draft + final; strings.Contains(all, mounted) || strings.Contains(all, "The rest of the brief.") {
		t.Fatalf("draft:\n%s\nfinal:\n%s", draft, final)
	}
	if !strings.Contains(draft, "Log in with [REDACTED]") || !strings.Contains(final, "**Task:** Parse the fugaro:status line. · [full brief](") ||
		!strings.Contains(final, "\n\n[REDACTED] is gone.") {
		t.Fatalf("draft:\n%s\nfinal:\n%s", draft, final)
	}
}
