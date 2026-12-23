package localcfg

import "testing"

func TestLocalMaxJobsDefaultZero(t *testing.T) {
	c, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if c.LocalRuns.MaxJobs != 0 {
		t.Errorf("local_runs.max_jobs defaults to %d, want 0", c.LocalRuns.MaxJobs)
	}
	if c, err = Parse([]byte(sample + "local_runs: {max_jobs: 3}\n")); err != nil || c.LocalRuns.MaxJobs != 3 {
		t.Fatalf("max_jobs: %v", err)
	}
	if c.Shared().LocalRuns != (LocalRuns{}) {
		t.Error("local_runs was published")
	}
}
