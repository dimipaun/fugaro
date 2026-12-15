package infra

import (
	"slices"
	"testing"
)

// TestProfileJobsAreCarriedOnlyByName: CarriedProjectJobNames answers for the
// names a retirement kept and for a job of the job model alone; a project job
// the record still holds under the retired keys is never put back.
func TestProfileJobsAreCarriedOnlyByName(t *testing.T) {
	deployed := []byte(`{
	  "project_jobs": {"shared": {"profile": "standard", "provider": "github", "account": "team-a", "job": "shared"}},
	  "profile_jobs": {"prof-job": {"profile": "standard", "entry": "base", "job": "prof-job"}}
	}`)
	fresh := []byte(`{"profile_jobs": {"live": {"profile": "standard", "entry": "base", "job": "live", "cpu": "4"}}}`)

	got, carried, err := CarriedProjectJobNames(fresh, deployed, []string{"prof-job", "shared", "absent"})
	if err != nil {
		t.Fatalf("the keep-carry failed: %v", err)
	}
	if !slices.Equal(carried, []string{"prof-job"}) {
		t.Errorf("the keep-carry answered for %v; want the profile job alone", carried)
	}
	doc, err := varsDoc(got)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := doc[ProjectJobsKey]; ok {
		t.Errorf("the keep-carry wrote a project_jobs key: %s", got)
	}
	jobs, _ := doc[ProfileJobsKey].(map[string]any)
	if _, ok := jobs["prof-job"]; !ok {
		t.Errorf("the keep-carry left the kept profile job out: %s", got)
	}
	if live, _ := jobs["live"].(map[string]any); live["cpu"] != "4" {
		t.Errorf("the spec's own job was changed: %v", jobs["live"])
	}
	if _, carried, _ := CarriedProjectJobNames(fresh, deployed, []string{"live"}); len(carried) != 0 {
		t.Errorf("the carry answered for %v for a job the document composes itself", carried)
	}
	if _, carried, err := CarriedProjectJobNames(fresh, nil, []string{"prof-job"}); err != nil || len(carried) != 0 {
		t.Errorf("with no record the carry answered %v, %v; want nothing", carried, err)
	}
}
