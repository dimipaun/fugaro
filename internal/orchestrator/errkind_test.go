package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

func cancelled() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func TestErrKindSorts(t *testing.T) {
	answer := func(status int, body string) error {
		return fmt.Errorf("the service answered %w", httpjson.NewServiceAnswer(status, nil, []byte(body)))
	}
	for name, c := range map[string]struct {
		err  error
		want FailureKind
	}{
		"nil":              {nil, FailureWork},
		"anything":         {errors.New("the job failed"), FailureWork},
		"conflict":         {&httpjson.StatusError{Status: 409}, FailureWork},
		"cancelled":        {&url.Error{Op: "Get", Err: context.Canceled}, FailureWork},
		"no answer":        {&url.Error{Op: "Get", Err: errors.New("refused")}, FailureInfrastructure},
		"unreachable":      {httpjson.ErrServiceUnreachable, FailureInfrastructure},
		"deadline":         {context.DeadlineExceeded, FailureInfrastructure},
		"502":              {&httpjson.StatusError{Status: 502}, FailureInfrastructure},
		"429":              {&googleapi.Error{Code: 429}, FailureRateLimit},
		"403":              {&googleapi.Error{Code: 403}, FailurePermission},
		"403 with a wait":  {&googleapi.Error{Code: 403, Header: http.Header{"Retry-After": {"60"}}}, FailureRateLimit},
		"service state":    {answer(503, `{"error":"state_unavailable"}`), FailureInfrastructure},
		"upstream missing": {answer(503, `{"class":"upstream","upstream_status":404}`), FailureWork},
		"upstream down":    {answer(503, `{"class":"upstream"}`), FailureInfrastructure},
		"upstream limit":   {answer(503, `{"class":"upstream","upstream_status":429}`), FailureRateLimit},
		"no app id":        {answer(503, `{"class":"app_id"}`), FailureWork},
		"one repo's cap":   {answer(503, `{"reason":"rate-limited"}`), FailureWork},
		"no token":         {answer(503, `{"reason":"no-token"}`), FailureWork},
		"no app key":       {answer(503, `{"reason":"no-app-key"}`), FailureWork},
		"not granted":      {answer(503, `{"error":"merge_refused","reason":"not-granted"}`), FailureWork},
		"bypass unknown":   {answer(503, `{"error":"merge_refused","reason":"bypass-unknown"}`), FailureWork},
		"rules forbidden":  {answer(503, `{"error":"merge_refused","reason":"rules-forbidden"}`), FailureWork},
		"a reason unknown": {answer(400, `{"error":"merge_refused","reason":"a-later-one"}`), FailureWork},
		"may bypass":       {answer(503, `{"error":"merge_refused","reason":"may-bypass"}`), FailureWork},
		"bad app key":      {answer(503, `{"reason":"bad-app-key"}`), FailureWork},
		"cancelled call":   {fmt.Errorf("%w", httpjson.Unreachable(cancelled())), FailureWork},
		"read of upstream": {&httpjson.StatusError{Status: 503, Body: `{"class":"upstream","upstream_status":403}`}, FailurePermission},
	} {
		if got := ErrKind(c.err); got.Kind != c.want || got.Dependency != "" {
			t.Errorf("%s: %+v, want %s and no dependency", name, got, c.want)
		}
	}
}

// The database client's errors carry an unexported sentinel, so they are made
// by the client itself.
func TestErrKindDatabase(t *testing.T) {
	for status, want := range map[int]FailureKind{401: FailurePermission, 429: FailureRateLimit, 503: FailureInfrastructure, 400: FailureWork} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		c, err := rtdb.New(srv.URL, rtdb.Auth{IDToken: func() string { return "t" }})
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Get(t.Context(), "a", new(any))
		srv.Close()
		if got := ErrKind(err); got.Kind != want {
			t.Errorf("%d (%v): %s, want %s", status, err, got.Kind, want)
		}
	}
}

func TestErrKindDependency(t *testing.T) {
	down := &url.Error{Op: "Get", Err: errors.New("refused")}
	tagged := TagDep(DepCloudRun, down)
	if tagged.Error() != down.Error() {
		t.Errorf("the tag changed the words: %v", tagged)
	}
	if got := ErrKind(TagDep(DepGitHub, fmt.Errorf("launching: %w", tagged))); got.Dependency != DepCloudRun || got.Kind != FailureInfrastructure {
		t.Errorf("the innermost tag: %+v", got)
	}
	skip := &RepoUnavailable{Refusal: &DepError{Dependency: DepGitHub, Err: errors.New("unread"), Cause: down}}
	if got := ErrKind(skip); got.Dependency != DepGitHub || got.Kind != FailureInfrastructure {
		t.Errorf("a skip's refusal: %+v", got)
	}
	blamed := httpjson.NewServiceAnswer(503, nil, []byte(`{"class":"upstream","upstream_status":500}`))
	for err, want := range map[error]Dependency{
		httpjson.ErrServiceUnreachable:           DepCredentialsService,
		httpjson.NewServiceAnswer(500, nil, nil): DepCredentialsService,
		blamed:                                   DepBitbucket,
	} {
		if got := ErrKind(TagCall(DepBitbucket, err, err)).Dependency; got != want {
			t.Errorf("%v: %s, want %s", err, got, want)
		}
	}
	project := httpjson.NewServiceAnswer(503, nil, []byte(`{"reason":"project-unreadable"}`))
	if got := ErrKind(TagCall(DepGitHub, project, project)).Dependency; got != DepBitbucket {
		t.Errorf("an unreadable project: %s", got)
	}
	limited := httpjson.NewServiceAnswer(503, http.Header{"Retry-After": {"90"}}, []byte(`{"class":"upstream","upstream_status":429}`))
	if f := ErrKind(limited); f.Kind != FailureRateLimit || time.Until(f.RetryAt) < 80*time.Second {
		t.Errorf("a relayed wait: %+v", f)
	}
	if TagDep(DepGitHub, nil) != nil {
		t.Error("a tag made an error of nil")
	}
}

func TestErrKindCapsTheRetryTime(t *testing.T) {
	for _, v := range []string{"999999999999999999", "86400", time.Now().Add(1000 * time.Hour).UTC().Format(http.TimeFormat)} {
		f := ErrKind(&httpjson.StatusError{Status: 429, RetryAfter: v})
		if wait := time.Until(f.RetryAt); wait <= 0 || wait > maxServerRetry {
			t.Errorf("Retry-After %q waits %s", v, wait)
		}
	}
	for _, v := range []string{"", "-5", "soon"} {
		if f := ErrKind(&httpjson.StatusError{Status: 429, RetryAfter: v}); !f.RetryAt.IsZero() {
			t.Errorf("Retry-After %q gave %s", v, f.RetryAt)
		}
	}
}
