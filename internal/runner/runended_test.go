package runner

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/credsvc"
)

func TestRunnerExitsOnRunEnded(t *testing.T) {
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(credsvc.StatusUnverified)
		_, _ = io.WriteString(w, `{"error":"run_ended","message":"the run has ended"}`)
	}))
	defer svc.Close()
	exits := 0
	defer func(f func(int)) { exitRunEnded = f; outcomeWritten.Store(false) }(exitRunEnded)
	exitRunEnded = func(code int) {
		if code == 0 {
			t.Error("exit status 0")
		}
		exits++
	}
	outcomeWritten.Store(false)

	r := svcRun(t, func(r *run) {
		r.d.Execution = localExecution
		r.d.Env = []string{
			backend.LocalExecutionEnv + "=" + localExecution,
			backend.DeployedJobEnv + "=" + svcJob,
			credentialsServiceURLEnv + "=" + svc.URL,
			noMetadata(t),
		}
	})
	r.sess = svcSession(t)
	ctx := context.Background()

	calls := map[string]func(){
		"storage token": func() { _, _, _ = r.storageToken(ctx, svc.URL) },
		"service call": func() {
			up, err := r.serviceUpstream()
			if err != nil {
				t.Fatal(err)
			}
			_, _, _ = up.Service.Post(ctx, svc.URL, credsvc.MessagesPath, []byte("{}"))
		},
		"git mint": func() {
			tokens, err := r.serviceTokens(ctx)
			if err != nil {
				t.Fatal(err)
			}
			_, _, _ = tokens.Token(ctx, 0)
		},
	}
	for name, call := range calls {
		exits = 0
		call()
		if exits != 1 {
			t.Errorf("%s: exits = %d, want 1", name, exits)
		}
	}

	exits = 0
	outcomeWritten.Store(true)
	calls["service call"]()
	outcomeWritten.Store(false)
	r.d.Env = []string{credentialsServiceURLEnv + "=" + svc.URL}
	r.d.Execution = svcExecution
	r.runEnded()
	if exits != 0 {
		t.Errorf("exited %d times after its own outcome or in the cloud", exits)
	}
}
