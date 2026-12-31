package cli

//fugaro:labels watch

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/testutil"
	"github.com/dimipaun/fugaro/internal/watch"
)

// TestWatchNames: a person's names are the ones their daemon approves under,
// and a Google login that never answers costs a bounded wait, not the screen.
func TestWatchNames(t *testing.T) {
	testutil.IsolateGit(t)
	oldLogin, oldWait := authenticatedUser, watchLoginWait
	t.Cleanup(func() { authenticatedUser, watchLoginWait = oldLogin, oldWait })
	lc := &localcfg.Config{User: "sam@example.com"}

	authenticatedUser = func(context.Context, *localcfg.Config) (string, error) { return "sam@corp.example", nil }
	if got, unread := watchNames(t.Context(), lc); unread != "" || !slices.Equal(got, []string{"sam@example.com", "sam@corp.example"}) {
		t.Fatalf("names = %v, unread %q", got, unread)
	}
	for err, want := range map[error]string{errors.New("offline"): watch.LoginRetry, errServiceAccount: "", loginError{errors.New("none"), watch.NoLogin}: watch.NoLogin} {
		authenticatedUser = func(context.Context, *localcfg.Config) (string, error) { return "", err }
		if _, unread := watchNames(t.Context(), lc); unread != want {
			t.Errorf("%v: unread = %q, want %q", err, unread, want)
		}
	}

	release := make(chan struct{})
	defer close(release)
	authenticatedUser = func(context.Context, *localcfg.Config) (string, error) { <-release; return "late@example.com", nil }
	watchLoginWait = 10 * time.Millisecond
	if got, unread := watchNames(t.Context(), lc); unread != watch.LoginRetry || !slices.Equal(got, []string{"sam@example.com"}) {
		t.Fatalf("names = %v, unread %q, want the local one alone and the login unread", got, unread)
	}
	if v := (&watchOptions{}).viewer(t.Context(), lc); v.LoginUnread != watch.LoginRetry {
		t.Error("the viewer does not say the login was not read")
	}
}

// seedTwoPeople is the fixture person's own runs (seedWatch) beside a running
// and a just-finished one of alex's.
func seedTwoPeople(t *testing.T, f *budgetFixture) (alexFinished string) {
	t.Helper()
	seedWatch(f, "my own run")
	now := time.Now().UnixMilli()
	f.db.Set(budget.PathAgent(appSlug, "20261002-090000-cccc"), map[string]any{
		"repo": "acme/app", "title": "alex is running", "stage": "code", "auth": "api_key",
		"startedAt": now - 60_000, "updatedAt": now, "requestedBy": "alex@example.com"})
	run := runID(time.Minute, "a1e8")
	f.writeTask(t, appSlug, run, `,"requested_by":"alex@example.com"`)
	f.writeFinishedResult(t, appSlug, run, "succeeded", "ready", 7, "https://github.com/acme/app/pull/7", time.Minute)
	return run
}

func watchOnceOut(t *testing.T, args ...string) string {
	t.Helper()
	out, _, err := execute(t, append([]string{"watch", "--once"}, args...)...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestWatchShowsMineByDefault(t *testing.T) {
	f := newBudgetFixture(t, "")
	seedTwoPeople(t, f)
	out := watchOnceOut(t)
	if !strings.Contains(out, "my own run") || !strings.Contains(out, "mine · 1 running by others") ||
		strings.Contains(out, "alex is running") || strings.Contains(out, "pull/7") {
		t.Fatalf("not the person's own work alone:\n%s", out)
	}
	out = watchOnceOut(t, "--everyone")
	if !strings.Contains(out, "my own run") || !strings.Contains(out, "alex is running") || !strings.Contains(out, "pull/7") {
		t.Fatalf("--everyone left something out:\n%s", out)
	}
}

// TestWatchJSONIgnoresMine: the feed is every row, whoever watches it.
func TestWatchJSONIgnoresMine(t *testing.T) {
	f := newBudgetFixture(t, "")
	alex := seedTwoPeople(t, f)
	ids := func(args ...string) (got []string) {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal([]byte(watchOnceOut(t, args...)), &raw); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"runs", "finished", "ready"} {
			var rows []struct {
				Run string `json:"run"`
			}
			if err := json.Unmarshal(raw[k], &rows); err != nil {
				t.Fatal(err)
			}
			for _, r := range rows {
				got = append(got, k+" "+r.Run)
			}
		}
		return got
	}
	plain := ids("--json")
	for _, want := range []string{"runs 20261002-090000-cccc", "finished " + alex, "ready " + alex} {
		if !slices.Contains(plain, want) {
			t.Errorf("--json has %v, want %s", plain, want)
		}
	}
	if all := ids("--json", "--everyone"); !slices.Equal(plain, all) {
		t.Errorf("--everyone changed the feed: %v, %v", plain, all)
	}
}

func TestWatchLaunchedByReplacesMine(t *testing.T) {
	f := newBudgetFixture(t, "")
	alex := seedTwoPeople(t, f)
	f.writeLaunchBy(t, appSlug, alex, "alex@example.com", time.Now().Add(-2*time.Minute))
	out := watchOnceOut(t, "--launched-by", "alex@example.com")
	if !strings.Contains(out, "pull/7") || strings.Contains(out, "my own run") || strings.Contains(out, "mine") {
		t.Fatalf("--launched-by did not replace the default:\n%s", out)
	}
	_, _, err := execute(t, "watch", "--once", "--everyone", "--launched-by", "alex")
	if err == nil || !strings.Contains(err.Error(), "--everyone and --launched-by don't go together") {
		t.Fatalf("err = %v", err)
	}
}

func TestWatchUnknownPersonShowsEveryone(t *testing.T) {
	f := newBudgetFixture(t, "")
	seedTwoPeople(t, f)
	testutil.IsolateGit(t)
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Chdir(t.TempDir())
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Replace(string(data), "user: someone@example.com\n", "", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	out := watchOnceOut(t)
	if !strings.Contains(out, "alex is running") || !strings.Contains(out, "pull/7") || !strings.Contains(out, "cannot tell who you are") {
		t.Fatalf("a person nobody can name does not see everyone:\n%s", out)
	}
}

func TestWatchDegradedShowsMine(t *testing.T) {
	f := newBudgetFixture(t, "budget: { mode: observe, firebase_project: proj-1234 }\n")
	mine, alex := runID(2*time.Minute, "d001"), runID(2*time.Minute, "d002")
	f.writeTask(t, appSlug, mine, `,"requested_by":"someone@example.com"`)
	f.writeResult(t, appSlug, mine, "succeeded")
	f.writeTask(t, appSlug, alex, `,"requested_by":"alex@example.com"`)
	f.writeResult(t, appSlug, alex, "succeeded")
	if out := watchOnceOut(t); !strings.Contains(out, "d001") || strings.Contains(out, "d002") || !strings.Contains(out, "\nmine\n") {
		t.Fatalf("not the person's own runs alone:\n%s", out)
	}
	for _, flag := range []string{"--json", "--everyone"} {
		if out := watchOnceOut(t, flag); !strings.Contains(out, "d001") || !strings.Contains(out, "d002") {
			t.Fatalf("%s left a run out:\n%s", flag, out)
		}
	}
}

// TestWatchTaskDecidesWhoseALiveRunIs: a resume the orchestrator starts puts a
// service account in the registry entry, so the run's task says whose it is and,
// until that is read, nobody is named.
func TestWatchTaskDecidesWhoseALiveRunIs(t *testing.T) {
	f := newBudgetFixture(t, "")
	now := time.Now().UnixMilli()
	live := func(suffix, title, requestedBy string) {
		run := runID(5*time.Minute, suffix)
		f.db.Set(budget.PathAgent(appSlug, run), map[string]any{
			"repo": "acme/app", "title": title, "stage": "code", "auth": "api_key",
			"startedAt": now - 60_000, "updatedAt": now, "requestedBy": "orch@proj-1234.iam.gserviceaccount.com"})
		if requestedBy != "" {
			f.writeTask(t, appSlug, run, `,"requested_by":"`+requestedBy+`"`)
		}
	}
	live("e001", "mine resumed", "someone@example.com")
	live("e002", "alex resumed", "alex@example.com")
	live("e003", "not read yet", "")
	out := watchOnceOut(t)
	if !strings.Contains(out, "mine resumed") || !strings.Contains(out, "not read yet") ||
		strings.Contains(out, "alex resumed") || !strings.Contains(out, "mine · 1 running by others") {
		t.Fatalf("a run is shown as the wrong person's:\n%s", out)
	}
}

// TestWatchJSONStreamHasNoFrameForTheScope: the first scan landing changes the
// scope line alone, which the feed does not have.
func TestWatchJSONStreamHasNoFrameForTheScope(t *testing.T) {
	f := newBudgetFixture(t, "")
	seedWatch(f, "streamed")
	cmd := NewRootCmd()
	out := &lockedBuf{}
	cmd.SetOut(out)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"watch", "--json"})
	first := make(chan struct{})
	old := openQueueBucket
	t.Cleanup(func() { openQueueBucket = old })
	openQueueBucket = func(ctx context.Context, lc *localcfg.Config) (*blobx.Bucket, error) {
		<-first
		return old(ctx, lc)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- cmd.ExecuteContext(ctx) }()
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(out.String(), "\n") && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	close(first)
	time.Sleep(2500 * time.Millisecond) // past the feed's one document a second
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), "\n"); n != 1 {
		t.Fatalf("%d documents for one unchanged state:\n%s", n, out.String())
	}
}
