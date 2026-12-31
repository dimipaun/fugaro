package cli

//fugaro:labels doctor,access

import (
	"errors"
	"os"
	"strings"
	"testing"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/gcpfake"
)

// doctorRoleRig is a doctor rig whose caller holds role in the grants node
// ("" for none stored), may not write the state bucket, and has no terraform.
func doctorRoleRig(t *testing.T, role accesslib.Role) *doctorRig {
	t.Helper()
	const me = "user:me@example.com"
	r, db := doctorPolicyRig(t, doctorPolicy(nil), "")
	g := gcpfake.NewGCS(t)
	r.cfg = strings.Replace(r.cfg, "endpoints: { ", "endpoints: { storage: "+g.URL+"/storage/v1/, ", 1)
	if err := os.WriteFile(r.cfgPath, []byte(r.cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	userPairAs(t, me)
	if role != "" {
		db.Set(accesslib.PathNode, accessNodeDoc(userStored(t, me, role, "project")))
	}
	doctorLookPath = func(string) (string, error) { return "", errors.New("not found") }
	return r
}

func TestDoctorRole(t *testing.T) {
	for _, tc := range []struct {
		name    string
		role    accesslib.Role
		limited bool
		word    string
	}{
		{"admin", accesslib.RoleAdmin, false, "admin"},
		{"operator", accesslib.RoleOperator, true, "operator"},
		{"unknown", "", false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := doctorRoleRig(t, tc.role)
			r.billing.HideBilling("proj-1234")

			o := doctorJSON(t)
			if o.Role != tc.word {
				t.Errorf("role = %q, want %q", o.Role, tc.word)
			}
			for _, c := range o.Checks {
				if c.Audience == "" {
					t.Errorf("%s has no audience", c.ID)
				}
			}
			tf, _ := doctorCheckByID(o.Checks, "terraform")
			if tf.Skipped != tc.limited {
				t.Errorf("terraform = %+v, want skipped %v", tf, tc.limited)
			}
			if b, _ := doctorCheckByID(o.Checks, "billing-linked"); b.OK {
				t.Errorf("billing-linked = %+v, want the 403", b)
			}

			for _, flags := range [][]string{nil, {"--all"}, {"--security"}, {"--strict"}} {
				out, _, err := execute(t, append([]string{"doctor", "--dir", t.TempDir()}, flags...)...)
				t.Logf("%v:\n%s", flags, out)
				if shaped := strings.Contains(out, "your role (operator)"); shaped != (tc.limited && !strings.Contains(strings.Join(flags, ""), "all")) {
					t.Errorf("%v: role line = %v\n%s", flags, shaped, out)
				}
				if !tc.limited {
					if err == nil || !strings.Contains(out, "terraform") || strings.Contains(out, "Ask an admin") {
						t.Errorf("%v: today's screen changed (err %v):\n%s", flags, err, out)
					}
					continue
				}
				// The billing 403 is an unread: counted, and never a failure.
				if flags == nil {
					if err != nil || strings.Contains(out, "billing-linked") || strings.Contains(out, "terraform") || strings.Contains(out, "--offline") || !strings.Contains(out, "could not be read") {
						t.Errorf("operator screen (err %v):\n%s", err, out)
					}
				}
				if len(flags) == 1 && flags[0] == "--all" && (!strings.Contains(out, "billing-linked") || !strings.Contains(out, "terraform")) {
					t.Errorf("--all left a finding out:\n%s", out)
				}
			}
		})
	}
}

// A refused read is unknown, not the reader's to ask about; a missing service
// is, though its own line is only a note.
func TestDoctorRoleRefusedReadsAndNoService(t *testing.T) {
	r, f := doctorRoleRig(t, accesslib.RoleOperator), newBatchFakes(t)
	r.withBatchSelected(t, f, batchBlock, batchLists)
	r.crm.DenyPolicy("proj-1234")
	o := doctorJSON(t)
	out, _, _ := execute(t, "doctor", "--dir", t.TempDir())
	for _, id := range []string{"batch-launcher-iam", "batch-link-grant"} {
		if c, ok := doctorCheckByID(o.Checks, id); !ok || c.OK {
			t.Fatalf("%s = %+v (%v), want a refused read", id, c, ok)
		}
		if strings.Contains(out, id) {
			t.Errorf("%s was not read, and the operator is shown it:\n%s", id, out)
		}
	}

	doctorRoleRig(t, accesslib.RoleOperator)
	out, _, _ = execute(t, "doctor", "--dir", t.TempDir())
	t.Log(out)
	if !strings.Contains(out, "Ask an admin") || !strings.Contains(out, "so launches are refused") {
		t.Errorf("no service, and the operator is not told:\n%s", out)
	}
}

// The findings are crafted: what each view does with each audience is the
// renderer's, whatever the cloud said.
func TestDoctorRoleScreen(t *testing.T) {
	runs := doctorCheck{ID: "billing-linked", Problem: "no linked billing account", Fix: "gcloud billing projects link p"}
	admin := doctorCheck{ID: "base-image", Severity: "warning", Problem: "no base image recorded", Fix: "fugaro image refresh"}
	sweep := doctorCheck{ID: "token-signers-1", Severity: "warning", Problem: "someone can sign tokens", Fix: "remove the grant"}
	unread := doctorCheck{ID: "image-env-unread", Severity: "warning", unread: true, Problem: "could not read the jobs", Fix: "rerun"}
	all := []doctorCheck{runs, admin, sweep, unread}

	screen := func(t *testing.T, checks []doctorCheck, v doctorView) string {
		t.Helper()
		v.role = "viewer"
		var b strings.Builder
		printDoctorReport(&b, checks, v, doctorOutput{}.requiredStamp)
		t.Log(b.String())
		return b.String()
	}
	has := func(t *testing.T, out string, want, not []string) {
		t.Helper()
		for _, s := range want {
			if !strings.Contains(out, s) {
				t.Errorf("missing %q:\n%s", s, out)
			}
		}
		for _, s := range not {
			if strings.Contains(out, s) {
				t.Errorf("unwanted %q:\n%s", s, out)
			}
		}
	}

	has(t, screen(t, all, doctorView{}),
		[]string{"nothing to do", "Ask an admin", "billing-linked", "1 check could not be read", "your role (viewer)"},
		[]string{"everything checked is ok", "gcloud billing", "base-image", "token-signers", "image-env", "Needs you", "fix:"})
	has(t, screen(t, []doctorCheck{runs}, doctorView{}), []string{"Ask an admin"}, []string{"everything checked is ok"})
	has(t, screen(t, []doctorCheck{unread}, doctorView{}), []string{"nothing to do", "could not be read"}, []string{"everything checked is ok"})
	has(t, screen(t, []doctorCheck{admin}, doctorView{}), []string{"everything checked is ok"}, []string{"base-image"})
	has(t, screen(t, all, doctorView{all: true}), []string{"base-image", "token-signers", "image-env", "Ask an admin"}, []string{"Needs you", "everything checked is ok"})
	has(t, screen(t, all, doctorView{security: true}), []string{"Also read", "token-signers"}, []string{"base-image", "Needs you"})

	absent := doctorCheck{ID: "launch-route", Severity: "info", Problem: "not yet", blocksRuns: "launches are refused."}
	has(t, screen(t, []doctorCheck{absent}, doctorView{}), []string{"Ask an admin", "launches are refused"}, []string{"everything checked is ok"})
	mode := doctorCheck{ID: budgetModeCheckID, Severity: "warning", Problem: "the mode is off. More.", Fix: "set it"}
	has(t, screen(t, []doctorCheck{mode}, doctorView{}), []string{"the mode is off."}, []string{"could not be read"})

	const why = `new runs are on hold: "Upgrading. Back soon" (dana, 10:00, until 12:00)`
	hold := doctorCheck{ID: holdCheckID, Severity: "info", Problem: why, Fix: "run `fugaro project hold --lift`"}
	has(t, screen(t, []doctorCheck{hold}, doctorView{}), []string{"Ask an admin", why}, []string{"fix:"})
	if title := doctorShortProblem(hold); title != why {
		t.Errorf("the hold's title is cut: %s", title)
	}

	got := doctorForRole(all, "viewer")
	if len(got) != 1 || got[0].ID != runs.ID {
		t.Errorf("what can fail a viewer = %+v, want the runs finding alone", got)
	}
	if len(doctorForRole(all, "")) != len(all) {
		t.Error("an unlimited caller fails on everything")
	}
}

func TestDoctorRoleNotReadOffline(t *testing.T) {
	doctorRoleRig(t, accesslib.RoleOperator)
	if o := doctorJSON(t, "--offline"); o.Role != "" {
		t.Errorf("--offline read a role: %q", o.Role)
	}
}
