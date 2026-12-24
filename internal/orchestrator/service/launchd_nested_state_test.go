package service

import "testing"

// The shape of a real `launchctl print`: the coalition blocks after the
// service's own state carry states of their own.
func TestLaunchdNestedStateIgnored(t *testing.T) {
	const nested = "\tresource coalition = {\n\t\tstate = active\n\t\tlast exit code = 9\n\t}\n"
	for _, tc := range []struct {
		state   string
		running bool
	}{{"running", true}, {"not running", false}} {
		st := parseLaunchdStatus("gui/501/dev.fugaro.orchestrator = {\n\tstate = " + tc.state + "\n\tlast exit code = 0\n" + nested + "}\n")
		if st.Running != tc.running || !st.ExitKnown || st.LastExit != 0 {
			t.Errorf("state %q with nested states read as %+v", tc.state, st)
		}
	}
}
