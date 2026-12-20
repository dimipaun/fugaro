package cli

//fugaro:labels doctor,init

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/infra"
)

// The owner's 0.43.0 update left the minter row on an operator and gave the
// orchestrator no runner role. The first is the update's own move, gated on
// the issuer's answer; the second is a row no update has written since
// modules/project went, so its finding must not promise one.

func TestUpdateAndTheOperatorMinterRow(t *testing.T) {
	r := newGrantRig(t)
	stubIdentityProbe(t, func(string) (identitywire.ProbeResponse, error) {
		return identitywire.ProbeResponse{Signer: grantSigner, SignedAt: time.Now()}, nil
	})
	out := grantUpdate(t, r)
	if !strings.Contains(out, "the runs' identity grant moved to the credentials service") || !grantMoved(t, "installation") {
		t.Fatalf("an update whose issuer answers leaves the minter rows where they are:\n%s", out)
	}

	f := infra.SignerFinding{OldMinter: true, Member: "user:bob@example.invalid", Role: "projects/p/roles/fugaroTokenMinter", Account: "s@p.iam.gserviceaccount.com"}
	c := signerCheck("token-signers-1", "p", f, "operator")
	if !strings.Contains(c.Fix, "update, which moves the grant") {
		t.Errorf("the operator's row is the update's to move, and its advice says so: %q", c.Fix)
	}
}

func TestUpdateAndTheOrchestratorRows(t *testing.T) {
	// No declaration of the root or its modules grants the orchestrator a role
	// on a job, so an update cannot apply one.
	err := filepath.WalkDir("../../deploy/terraform/gcp", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".tf") {
			return err
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		for _, body := range jobIAMBlocks(string(b)) {
			// The orchestrator's account is named var.orchestrator.account_id or google_service_account.orchestrator.
			if strings.Contains(body, "orchestrator") && strings.Contains(body, "job_runner") ||
				strings.Contains(body, "var.orchestrator") || strings.Contains(body, "google_service_account.orchestrator") {
				t.Errorf("%s grants the orchestrator a job role: update would apply it, so the advice below is wrong", p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	r := newOrchestratorIdentityRig(t)
	r.asDesigned(t)
	r.run.SetJobPolicy(oiJob, gcpfake.Binding{Role: oiRunnerRole, Members: []string{"user:someone@example.com"}})
	o, derr := r.doctor(t)
	if derr != nil {
		t.Fatal(derr)
	}
	ck, ok := checkByID(o, "orchestrator-identity")
	if !ok || ck.OK || !strings.Contains(ck.Problem, "cannot start a run") {
		t.Fatalf("the orchestrator with no runner role on a job is not reported: %+v", ck)
	}
	if !strings.Contains(ck.Fix, "update does not grant it") || !strings.Contains(ck.Fix, "gcloud run jobs add-iam-policy-binding") {
		t.Errorf("the fix still promises an update grants the runner role: %q", ck.Fix)
	}
}

// jobIAMBlocks is the bodies of every google_cloud_run_v2_job_iam_* resource
// (member, binding, policy) in a .tf source, comments removed, found by
// counting braces.
func jobIAMBlocks(src string) []string {
	var lines []string
	for _, l := range strings.Split(src, "\n") {
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "#") || strings.HasPrefix(t, "//") {
			continue
		}
		lines = append(lines, l)
	}
	text := strings.Join(lines, "\n")
	var out []string
	for rest := text; ; {
		i := strings.Index(rest, `resource "google_cloud_run_v2_job_iam_`)
		if i < 0 {
			return out
		}
		rest = rest[i:]
		depth, end := 0, len(rest)
		for k, c := range rest {
			if c == '{' {
				depth++
			} else if c == '}' {
				depth--
				if depth == 0 {
					end = k + 1
					break
				}
			}
		}
		out = append(out, rest[:end])
		rest = rest[end:]
	}
}

func TestJobIAMBlocksReadsBlocksNotComments(t *testing.T) {
	src := "resource \"google_cloud_run_v2_job_iam_member\" \"history_runner\" {\n  # not the orchestrator\n  member = \"x\"\n}\n" +
		"resource \"google_cloud_run_v2_job_iam_binding\" \"b\" {\n  members = [var.orchestrator.account_id]\n}"
	got := jobIAMBlocks(src)
	if len(got) != 2 || strings.Contains(got[0], "orchestrator") || !strings.Contains(got[1], "var.orchestrator") {
		t.Fatalf("blocks = %q", got)
	}
}

// TestUpdateRemovesAPersonsMinterRowTheFirebaseStateHolds is the owner's
// token-signers-2 after 0.43.0 and 0.44.0: a person's minter row on the
// signer, which the Firebase root's state still holds. Only an apply of that
// root removes it (LM18: the module no longer declares it), and a plain update
// skipped that root on a converged installation, because its state check asked
// about the indexes, the workspace read and the issuer's row and never about
// the old rows. The control is the same installation without the row: the
// skip stands.
func TestUpdateRemovesAPersonsMinterRowTheFirebaseStateHolds(t *testing.T) {
	screenOnly(t)
	const (
		issuer = `module.firebase.google_service_account_iam_member.issuer_minter[0]`
		row    = `module.firebase.google_service_account_iam_member.minter["user:operator@example.com"]`
	)
	for _, tc := range []struct {
		name    string
		managed []string
		want    bool
	}{
		{"the state holds a person's row", append(runIndexAddresses(), issuer, row), true},
		{"the state holds none", append(runIndexAddresses(), issuer), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := alwaysRig(t)
			convergedFirebase(t, r)
			mayCreate(t, r)
			svc := credentialsServiceOutput()
			svc["account"] = "fugaro-credentials@proj-1234.iam.gserviceaccount.com"
			r.script["output"] = map[string]any{"stdout": outputsJSONWith(t, map[string]any{
				"credentials_service":     svc,
				"history_service_account": historyAccount,
				"history_job":             nil,
			})}
			r.fbPlan(t, nil, nil, tc.managed)
			r.script["plan@firebase"] = map[string]any{"exit": 2, "stdout": planJSON(t, planChange{
				"address": row, "type": "google_service_account_iam_member",
				"change": map[string]any{"actions": []string{"delete"}, "before": map[string]any{}, "after": nil}})}
			r.save(t)
			fakeTerminal(t)

			out, err := updateRun(t, r.initRig, "update")
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if got := slices.Contains(r.applies(t), "firebase"); got != tc.want {
				t.Errorf("the Firebase root applied = %v, want %v: a person's minter row in its state is removed by that apply alone\n%s", got, tc.want, out)
			}
		})
	}
}

// TestOrchestratorRunnerFixNamesTheJobs: the manual grant names the jobs the
// check read, never a <job> placeholder, and no longer says update re-applies
// a row it does not have.
func TestOrchestratorRunnerFixNamesTheJobs(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra bool
		want  string
	}{
		{"one job", false, "gcloud run jobs add-iam-policy-binding " + oiJob + " --project "},
		{"two jobs", true, "for j in fugaro-shared " + oiJob + "; do gcloud run jobs add-iam-policy-binding \"$j\" --project "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newOrchestratorIdentityRig(t)
			r.asDesigned(t)
			r.run.SetJobPolicy(oiJob)
			profile := map[string]string{"fugaro": "managed", "fugaro_profile": "standard"}
			r.run.SetJob("fugaro-coordinator", map[string]string{"fugaro": "managed", "fugaro_role": "coordinator"}, "img:2")
			if tc.extra {
				r.run.SetJob("fugaro-shared", profile, "img:1")
			}
			o, err := r.doctor(t)
			if err != nil {
				t.Fatal(err)
			}
			ck, _ := checkByID(o, "orchestrator-identity")
			for _, want := range []string{tc.want, "--member serviceAccount:" + oiAccount, oiRunnerRole} {
				if !strings.Contains(ck.Fix, want) {
					t.Errorf("the fix does not carry %q:\n%s", want, ck.Fix)
				}
			}
			if strings.Contains(ck.Fix, "fugaro-coordinator") {
				t.Errorf("the fix grants the runner role on an installation job:\n%s", ck.Fix)
			}
			if strings.Contains(ck.Fix, "<job>") || strings.Contains(ck.Fix, "re-applies") {
				t.Errorf("the fix names a placeholder or promises an update re-applies the row:\n%s", ck.Fix)
			}
		})
	}
}

// A runner row on an installation job (the coordinator runs as another
// account) is reach the table does not price, never the launch reach.
func TestOrchestratorRunnerRowOnAnInstallationJobIsExtra(t *testing.T) {
	r := newOrchestratorIdentityRig(t)
	r.asDesigned(t)
	r.run.SetJobPolicy(oiJob)
	r.run.SetJob("fugaro-coordinator", map[string]string{"fugaro": "managed", "fugaro_role": "coordinator"}, "img:2")
	r.run.SetJobPolicy("fugaro-coordinator", gcpfake.Binding{Role: oiRunnerRole, Members: []string{oiMember}})
	o, err := r.doctor(t)
	if err != nil {
		t.Fatal(err)
	}
	ck, _ := checkByID(o, "orchestrator-identity")
	if ck.OK || !strings.Contains(ck.Problem, "cannot start a run") || !strings.Contains(ck.Problem, "installation Cloud Run job") {
		t.Fatalf("a runner row on the coordinator reads as launch reach: %+v", ck)
	}
}
