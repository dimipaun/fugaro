package gcpfake

import (
	"maps"
	"net/http"
	"regexp"
	"sync"
	"testing"
)

// Scheduler is a fake of the Cloud Scheduler v1 calls fugaro makes: a job's
// get (discovery) and a job's run (the preload rebuild).
type Scheduler struct {
	*Server

	// RefuseRuns is how many run calls are answered 403 PERMISSION_DENIED,
	// which is what a run whose identity's binding has not propagated gets.
	// It counts down with each run call.
	RefuseRuns int

	// RefuseRunMessage replaces the refusal's message. A permanent denial --
	// the caller does not hold cloudscheduler.jobs.run -- and a propagated one
	// arrive as the same status, and the retry is keyed on the status alone
	// (infra.propagating), so a test can set this to the permanent wording and
	// see that it is retried the same way.
	RefuseRunMessage string

	mu   sync.Mutex
	jobs map[string]map[string]any // projects/<p>/locations/<r>/jobs/<name> → fields
	runs []string
	// deleted are the full names a delete removed, in order.
	deleted []string
	paused  []string
}

var (
	schedulerPauseRE = regexp.MustCompile(`^/v1/(projects/[^/]+/locations/[^/]+/jobs/[^/:]+):pause$`)
	schedulerJobRE   = regexp.MustCompile(`^/v1/(projects/[^/]+/locations/[^/]+/jobs/[^/:]+)$`)
	schedulerRunRE   = regexp.MustCompile(`^/v1/(projects/[^/]+/locations/[^/]+/jobs/[^/:]+):run$`)
)

// Runs are the jobs a run was asked for, in order.
func (f *Scheduler) Runs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.runs...)
}

// Paused are the jobs a pause was accepted for, in order.
func (f *Scheduler) Paused() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.paused...)
}

// Deleted are the jobs a delete removed, by full name, in order.
func (f *Scheduler) Deleted() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.deleted...)
}

// HasJob reports whether the job still exists, by full name.
func (f *Scheduler) HasJob(full string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.jobs[full] != nil
}

// NewScheduler starts a Cloud Scheduler fake that lives until the test
// ends.
func NewScheduler(t *testing.T) *Scheduler {
	t.Helper()
	f := &Scheduler{jobs: map[string]map[string]any{}}
	f.Server = newServer(t, f.handle)
	return f
}

// SetJob makes the job exist in project and region, posting to uri as the
// service account email.
func (f *Scheduler) SetJob(project, region, name, uri, email string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	full := "projects/" + project + "/locations/" + region + "/jobs/" + name
	f.jobs[full] = map[string]any{
		"name": full, "schedule": "17 5 * * *", "timeZone": "Etc/UTC", "state": "PAUSED",
		"httpTarget": map[string]any{"uri": uri, "httpMethod": "POST", "oauthToken": map[string]any{"serviceAccountEmail": email}},
	}
}

// SetState sets an existing job's state, such as "ENABLED", by full name.
func (f *Scheduler) SetState(full, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jobs[full]["state"] = state
}

func (f *Scheduler) handle(w http.ResponseWriter, r *http.Request, _ []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m := schedulerRunRE.FindStringSubmatch(r.URL.Path); m != nil && r.Method == http.MethodPost {
		if f.RefuseRuns > 0 {
			f.RefuseRuns--
			msg := "The caller does not have permission to act as the job's service account."
			if f.RefuseRunMessage != "" {
				msg = f.RefuseRunMessage
			}
			writeErrorInfo(w, http.StatusForbidden, "PERMISSION_DENIED", msg, "IAM_PERMISSION_DENIED", nil)
			return
		}
		if f.jobs[m[1]] == nil {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "Job not found.")
			return
		}
		f.runs = append(f.runs, m[1])
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	if m := schedulerPauseRE.FindStringSubmatch(r.URL.Path); m != nil && r.Method == http.MethodPost {
		if f.jobs[m[1]] == nil {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "Job not found.")
			return
		}
		if f.jobs[m[1]]["state"] != "ENABLED" {
			writeError(w, http.StatusBadRequest, "FAILED_PRECONDITION", "Job.state must be ENABLED for PauseJob.")
			return
		}
		f.jobs[m[1]]["state"] = "PAUSED"
		f.paused = append(f.paused, m[1])
		writeJSON(w, http.StatusOK, maps.Clone(f.jobs[m[1]]))
		return
	}
	m := schedulerJobRE.FindStringSubmatch(r.URL.Path)
	if m == nil || (r.Method != http.MethodGet && r.Method != http.MethodDelete) {
		f.unhandled(w, r)
		return
	}
	if r.Method == http.MethodDelete {
		if f.jobs[m[1]] == nil {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "Job not found.")
			return
		}
		delete(f.jobs, m[1])
		f.deleted = append(f.deleted, m[1])
		writeJSON(w, http.StatusOK, map[string]any{})
		return
	}
	j := f.jobs[m[1]]
	if j == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Job not found.")
		return
	}
	writeJSON(w, http.StatusOK, maps.Clone(j))
}
