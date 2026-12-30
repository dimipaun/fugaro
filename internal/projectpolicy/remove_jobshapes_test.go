package projectpolicy

import (
	"encoding/json"
	"slices"
	"testing"
)

// TestRemoveProfilesKeepsEveryOtherByte: the named job shapes leave the block in
// place, standard is never one of them, and the rest of the node is the bytes
// it was (job-model P4).
func TestRemoveProfilesKeepsEveryOtherByte(t *testing.T) {
	raw := json.RawMessage(`{"version":16,"job_shapes":{"standard":{"cpu":2,"memory":"4Gi"},"standard-bitbucket":{"cpu":2,"memory":"4Gi"}},"allow_repos":["github/acme/app"]}`)
	out, gone, err := RemoveJobShapes(raw, []string{"standard-bitbucket", DefaultJobShapeName})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(gone, []string{"standard-bitbucket"}) {
		t.Errorf("removed %v, want standard-bitbucket alone", gone)
	}
	want := `{"version":16,"job_shapes":{"standard":{"cpu":2,"memory":"4Gi"}},"allow_repos":["github/acme/app"]}`
	if string(out) != want {
		t.Errorf("got\n%s\nwant\n%s", out, want)
	}
	if again, gone, err := RemoveJobShapes(out, []string{"standard-bitbucket"}); err != nil || len(gone) != 0 || string(again) != string(out) {
		t.Errorf("a second removal changed the node: %s, %v, %v", again, gone, err)
	}
}
