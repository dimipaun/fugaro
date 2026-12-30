package cli

//fugaro:labels project

import (
	"testing"
)

// projectJobShapeRemovedRepoExtra is the state `fugaro project repos rm` leaves
// behind: the job shape still admits the repository the removal dropped, and the
// account's own allow_data_to still reaches it, because the removal deletes
// repos.<key> and touches nothing else (T6 narrows the job shape's list; until
// then both stand). acme/kept stays enrolled, so this is an ordinary config
// with one repository gone.
const projectJobShapeRemovedRepoExtra = `
claude_accounts:
  team-a:
    allow_data_to:
      - acme/other
repos:
  acme/kept:
    provider: github
job_shapes:
  standard:
    provider: github
    cpu: 2
    memory: 4Gi
    timeout_class: 6h
    allow_repos:
      - github/acme/other
    claude_accounts:
      - team-a
`

// TestProjectJobShapeEditLandsOnARemovedRepository: an unrelated edit — `cpu 4` —
// lands on the config a `fugaro project repos rm` left behind. The account's own
// record cannot carry acme/other (no repos entry, so no provider), and the
// guard reads the block the deploy gate does (localcfg.GateAccounts), so the
// edit lands on a config `fugaro update` converges on.
func TestProjectJobShapeEditLandsOnARemovedRepository(t *testing.T) {
	_, path := modelsWriteHomeWith(t, projectJobShapeRemovedRepoExtra)
	out, _, err := execute(t, "project", "job-shape", "set", "standard", "cpu", "4")
	if err != nil {
		t.Fatalf("an unrelated edit was refused on a repos-rm leftover config: %v\n%s", err, out)
	}
	if pr := projectJobShapeLocal(t, path).JobShapes["standard"]; pr.CPU != 4 {
		t.Errorf("profiles.standard.cpu = %d, want 4", pr.CPU)
	}
}
