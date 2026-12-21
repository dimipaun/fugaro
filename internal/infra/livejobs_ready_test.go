package infra

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/api/option"
	run "google.golang.org/api/run/v2"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/gcpfake"
)

func TestLiveProfileJobsReportsReady(t *testing.T) {
	fake := gcpfake.NewRun(t)
	labels := fmt.Sprintf(`{%q:%q,%q:"standard",%q:"base"}`, gcp.LabelManaged, gcp.ManagedValue, gcp.LabelProfile, gcp.LabelEntry)
	for name, cond := range map[string]string{
		"fugaro-p-ready":   `{"type":"Ready","state":"CONDITION_SUCCEEDED"}`,
		"fugaro-p-pending": `{"type":"Ready","state":"CONDITION_RECONCILING"}`,
		"fugaro-p-failed":  `{"type":"Ready","state":"CONDITION_FAILED"}`,
		"fugaro-p-other":   `{"type":"JobReady","state":"CONDITION_SUCCEEDED"}`,
		"fugaro-p-none":    ``,
	} {
		body := `{"name":"projects/proj-1234/locations/us-east5/jobs/` + name + `","labels":` + labels
		if cond != "" {
			body += `,"terminalCondition":` + cond
		}
		fake.SetJobJSON(name, body+`}`)
	}
	jobs, answered, warning := LiveProfileJobs(context.Background(), runClients(t, fake), "proj-1234", "us-east5")
	if !answered {
		t.Fatalf("not answered: %s", warning)
	}
	got := map[string]bool{}
	for _, j := range jobs {
		got[j.Name] = j.Ready
	}
	want := map[string]bool{"fugaro-p-ready": true, "fugaro-p-pending": false, "fugaro-p-failed": false, "fugaro-p-other": false, "fugaro-p-none": false}
	if len(got) != len(want) {
		t.Fatalf("jobs = %v; want %v", got, want)
	}
	for n, r := range want {
		if got[n] != r {
			t.Errorf("%s Ready = %v; want %v", n, got[n], r)
		}
	}
}

func TestProfileJobsListingRunAPIDisabled(t *testing.T) {
	const body = `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"Cloud Run Admin API has not been used in project 111 before or it is disabled.","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"SERVICE_DISABLED","domain":"googleapis.com","metadata":{"service":"run.googleapis.com","consumer":"projects/111"}}]}}`
	status := http.StatusForbidden
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	svc, err := run.NewService(context.Background(), option.WithEndpoint(srv.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	c := &Clients{Run: svc}

	jobs, disabled, err := ProfileJobsListing(context.Background(), c, "proj-1234", "us-east5")
	if err != nil || !disabled || len(jobs) != 0 {
		t.Fatalf("jobs=%v disabled=%v err=%v; want no jobs, disabled, no error", jobs, disabled, err)
	}
	if _, answered, warning := LiveProfileJobs(context.Background(), c, "proj-1234", "us-east5"); answered || warning == "" {
		t.Errorf("LiveProfileJobs answered=%v warning=%q; a disabled API stays an unanswered read for its old callers", answered, warning)
	}

	// Any other 403 is a failed read, not a disabled API.
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"denied"}}`, http.StatusForbidden)
	})
	if _, disabled, err := ProfileJobsListing(context.Background(), c, "proj-1234", "us-east5"); err == nil || disabled {
		t.Errorf("disabled=%v err=%v; want the error and not disabled", disabled, err)
	}
	if _, answered, warning := LiveProfileJobs(context.Background(), nil, "proj-1234", "us-east5"); answered || !strings.Contains(warning, "could not be read") {
		t.Errorf("no client: answered=%v warning=%q; want the unread warning", answered, warning)
	}
	if _, _, err := ProfileJobsListing(context.Background(), nil, "proj-1234", "us-east5"); err == nil {
		t.Error("no client: want an error")
	}
}
