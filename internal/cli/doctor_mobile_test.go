package cli

//fugaro:labels doctor

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// mobileBool is a written switch for the fixtures below: the members are
// pointers so that a written false is a decision and not the absent key
// (projectpolicy.Mobile).
func mobileBool(v bool) *bool { return &v }

// mobilePolicy is the node a project that has run `fugaro update` carries: the
// block update publishes, mutated by the test that wants another shape.
func mobilePolicy(mutate func(*projectpolicy.Mobile)) *projectpolicy.Policy {
	m := projectpolicy.DefaultMobile()
	if mutate != nil {
		mutate(m)
	}
	return doctorPolicy(func(p *projectpolicy.Policy) { p.Mobile = m })
}

// TestDoctorReportsWhatMobileSyncStores: the one line P6's acceptance asks for
// — what is stored in the identity project when sync is on — and the two states
// beside it. The check is a measurement: nothing is wrong with sync on, it is
// the default, and the operator has nothing to do about it, so it is classed
// with project-account-stored (printed by --all and --json, counted as no
// finding by the one screen) rather than as an item of the default view.
func TestDoctorReportsWhatMobileSyncStores(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*projectpolicy.Mobile)
		want   string
		// wantAll are the facts the line an admin reads has to carry: where the
		// list lives and who can read it, or the line answers a different
		// question than "what is stored". They are the sync-on line's, because
		// the state where nothing is stored has no list to describe.
		wantAll []string
	}{
		{
			name:    "the block update publishes",
			want:    "the identity project stores each signed-in person's list of paired projects",
			wantAll: []string{"opaque project ids and endpoints", "Cloud KMS", "staying on the phone"},
		},
		{
			name:   "sync turned off",
			mutate: func(m *projectpolicy.Mobile) { m.Sync = mobileBool(false) },
			want:   "the identity project stores no paired-project list",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, db := doctorPolicyRig(t, mobilePolicy(tc.mutate), "")
			db.Set(mobilesession.EnabledPath, true)
			db.Set(mobileDeploymentPath, map[string]any{"serving": true})
			c, ok := doctorChecksByID(t)[doctorMobileID]
			if !ok {
				t.Fatalf("doctor prints no %s check for a project whose mobile block is in force", doctorMobileID)
			}
			if !c.OK || c.Severity != "info" {
				t.Errorf("%s = ok %v, severity %q, want ok and info: this is a measurement and never a finding", doctorMobileID, c.OK, c.Severity)
			}
			if !strings.Contains(c.Problem, tc.want) {
				t.Errorf("%s's problem does not say what is stored: %q", doctorMobileID, c.Problem)
			}
			for _, want := range tc.wantAll {
				if !strings.Contains(c.Problem, want) {
					t.Errorf("%s does not mention %q: %q", doctorMobileID, want, c.Problem)
				}
			}
			if tc.name == "sync turned off" && !strings.Contains(c.Fix, "A paired phone removes its entry; one with another address or key stays until forgotten in the app. Its phone can re-save it") {
				t.Errorf("%s does not say when a stored entry goes: %q", doctorMobileID, c.Fix)
			}
			if got := doctorClassOf(c); got != doctorClassMeasure {
				t.Errorf("%s is classed %q, want the measurement class", doctorMobileID, got)
			}
		})
	}
}

// A project nobody turned on hears nothing, whatever the published policy says, and
// one whose switch no update has applied is told the one command that applies it.
func TestDoctorReportsThePhoneAccessSwitch(t *testing.T) {
	serving := func(on bool) map[string]any {
		return map[string]any{"endpoint": "https://m.example.com", "serving": on}
	}
	for name, tc := range map[string]struct {
		chosen, node any
		want, fix    string
	}{
		"nobody chose":               {},
		"off, and removed":           {chosen: false, node: serving(false)},
		"on, not started":            {chosen: true, want: "phone access is on, but its public mobile service is not running", fix: "run fugaro update"},
		"off, still running":         {chosen: false, node: serving(true), want: "phone access is off, but its public mobile service still runs", fix: "run fugaro update"},
		"off, an older node":         {chosen: false, node: map[string]any{"endpoint": "https://m.example.com"}, want: "still runs", fix: "run fugaro update"},
		"a value that is not a bool": {chosen: "maybe", want: "could not be read, so no new phone can join", fix: "fugaro settings set mobile.enabled true"},
	} {
		t.Run(name, func(t *testing.T) {
			_, db := doctorPolicyRig(t, mobilePolicy(func(m *projectpolicy.Mobile) { m.Enabled = mobileBool(true) }), "")
			db.Set(mobilesession.EnabledPath, tc.chosen)
			db.Set(mobileDeploymentPath, tc.node)
			checks := doctorChecksByID(t)
			if c, ok := checks[doctorMobileID]; ok {
				t.Errorf("doctor describes storage for phone access that is not on: %+v", c)
			}
			c, ok := checks[doctorMobileAccessID]
			if ok != (tc.want != "") || !strings.Contains(c.Problem, tc.want) || !strings.Contains(c.Fix, tc.fix) {
				t.Errorf("got %+v, want %q and %q", c, tc.want, tc.fix)
			}
		})
	}
}
