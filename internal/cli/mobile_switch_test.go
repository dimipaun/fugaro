package cli

//fugaro:labels settings

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/mobilesession"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const mobileOffOut = "phone access is off for aurora: no new phone can join, and paired phones stop within about an hour\n"

// The one switch writes one value in the project's database, says what happens to
// phones now and what the next update does, and asks nothing.
func TestSettingsSetMobileEnabled(t *testing.T) {
	on := "phone access is on for aurora: run `fugaro update` to start its public mobile service\n"
	for name, tc := range map[string]struct {
		was, node, want any
		noPolicy        bool
		args            []string
		out             string
	}{
		"on":            {args: []string{"true"}, want: true, out: on},
		"on, no policy": {noPolicy: true, args: []string{"true"}, want: true, out: on + "no phone can join until the project has a policy: run `fugaro project policy publish`\n"},
		"on again":      {was: true, args: []string{"true"}, want: true, out: strings.Replace(on, "is on", "is already on", 1)},
		"off, deployed": {was: true, node: map[string]any{"serving": true}, args: []string{"false"}, want: false, out: mobileOffOut + "nothing of theirs is deleted, and people still sign in on their computers\n"},
		"off, a service of an older release": {was: true, node: map[string]any{"endpoint": "https://m.example.com"}, args: []string{"false"}, want: false,
			out: "the switch is off, but phones of aurora connect until you run `fugaro update`: an older release's service ignores it\nnothing of the paired phones is deleted\n"},
		"off, never run": {args: []string{"false"}, want: false, out: mobileOffOut},
		"on before the update that removes it": {was: false, node: map[string]any{"serving": true}, args: []string{"true"}, want: true,
			out: "phone access is on for aurora: its paired phones connect\n"},
		"a value nobody could read": {was: "maybe", args: []string{"false"}, want: false, out: mobileOffOut},
		"a dry run":                 {was: false, args: []string{"true", "--dry-run"}, want: false, out: "dry run: phone access would be on for aurora; nothing was written\n"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newProjectFixture(t, "")
			f.db.Set(mobilesession.EnabledPath, tc.was)
			f.db.Set(mobileDeploymentPath, tc.node)
			if !tc.noPolicy {
				f.db.Set(projectpolicy.PathShared(), map[string]any{"version": projectpolicy.Version})
			}
			out, _, err := execute(t, append([]string{"settings", "set", mobileEnabledKey}, tc.args...)...)
			if err != nil || out != tc.out {
				t.Errorf("err %v, printed\n%s\nwant\n%s", err, out, tc.out)
			}
			if got := f.db.Value(mobilesession.EnabledPath); got != tc.want {
				t.Errorf("the switch is %v, want %v", got, tc.want)
			}
		})
	}
}

// Turning it on opens a public service, so an agent's session is refused; turning
// it off is open to one.
func TestSettingsSetMobileEnabledFromAnAgentSession(t *testing.T) {
	f := newProjectFixture(t, "")
	t.Setenv("CLAUDECODE", "1")
	_, _, err := execute(t, "settings", "set", mobileEnabledKey, "true")
	if err == nil || !strings.Contains(err.Error(), "settings set mobile.enabled true --project=aurora") {
		t.Errorf("err = %v, want the owner's own command", err)
	}
	if got := f.db.Value(mobilesession.EnabledPath); got != nil {
		t.Errorf("the refused session wrote %v", got)
	}
	if out, _, err := execute(t, "settings", "set", mobileEnabledKey, "false"); err != nil || f.db.Value(mobilesession.EnabledPath) != false {
		t.Errorf("an agent could not turn it off: %v\n%s", err, out)
	}
}

func TestSettingsSetMobileEnabledRefusesOtherForms(t *testing.T) {
	for _, args := range [][]string{
		{"set", mobileEnabledKey, "yes"}, {"set", mobileEnabledKey}, {"set", mobileEnabledKey, "true", "--layer", "local"},
		{"set", mobileEnabledKey, "true", "--repo", "acme/app"}, {"unset", mobileEnabledKey},
	} {
		f := newProjectFixture(t, "")
		_, _, err := execute(t, append([]string{"settings"}, args...)...)
		if err == nil || !strings.Contains(err.Error(), "fugaro settings set mobile.enabled") {
			t.Errorf("%v: err = %v", args, err)
		}
		if got := f.db.Value(mobilesession.EnabledPath); got != nil {
			t.Errorf("%v wrote %v", args, got)
		}
	}
}

// The read shows the value, that the project's database decides it, and that the
// next update applies it where the service does not match yet.
func TestSettingsReadsMobileEnabled(t *testing.T) {
	const applies = "run `fugaro update` to apply it"
	for name, tc := range map[string]struct {
		chosen, node                any
		value, wins, state, pending string
	}{
		"nobody chose":          {value: "", wins: "default", state: "ok"},
		"on, not applied":       {chosen: true, value: "true", wins: "caps", state: "ok", pending: applies},
		"on, applied":           {chosen: true, node: map[string]any{"serving": true}, value: "true", wins: "caps", state: "ok"},
		"off, the service runs": {chosen: false, node: map[string]any{"serving": true}, value: "false", wins: "caps", state: "ok"},
		"off, not applied":      {chosen: false, node: map[string]any{"endpoint": "https://m.example.com"}, value: "false", wins: "caps", state: "ok", pending: applies},
		"a value it can't read": {chosen: "maybe", wins: "default", state: "unread: " + mobilesession.EnabledPath + " is not true or false"},
	} {
		t.Run(name, func(t *testing.T) {
			f := settingsCloudFixture(t)
			f.db.Set(mobilesession.EnabledPath, tc.chosen)
			f.db.Set(mobileDeploymentPath, tc.node)
			row := rowOf(t, readSettingsJSON(t, mobileEnabledKey), mobileEnabledKey, "project")
			if tc.value != "" && deref(row.Value) != tc.value || row.Wins != tc.wins || row.State != tc.state || row.Pending != tc.pending {
				t.Errorf("got %q/%q/%q pending %q", deref(row.Value), row.Wins, row.State, row.Pending)
			}
			if !row.Writable || row.Owner != "fugaro settings set" {
				t.Errorf("writable %v, owner %q", row.Writable, row.Owner)
			}
			out, _, err := execute(t, "settings", mobileEnabledKey)
			if err != nil || strings.Contains(out, applies) != (tc.pending != "") {
				t.Errorf("err %v, the table prints\n%s", err, out)
			}
		})
	}
}
