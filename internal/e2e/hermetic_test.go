package e2e

import (
	"slices"

	"github.com/dimipaun/fugaro/internal/agentenv"
)

// hermeticEnv is base for a fugaro subprocess that must not reach real
// Google or read the developer's credentials: no application default
// credentials (a file that doesn't exist), no metadata server, and every
// https request sent to a proxy nothing listens on (Go sends loopback
// traffic, which is all the fakes use, around any proxy). It applies to the
// fugaro child only: helper processes (docker builds) keep the real
// environment, so nothing is changed process-wide.
//
// The markers of a coding agent's session (agentenv) are cleared: a child here
// plays a person's terminal or the platform's container, and one that inherited
// the agent running the tests would take the agent's own answers — fugaro logs
// would print its document rather than its lines (agentJSON, D3437).
func hermeticEnv(base []string) []string {
	out := slices.Clone(base)
	out = append(out,
		"GOOGLE_APPLICATION_CREDENTIALS=/nonexistent/fugaro-tests-have-no-credentials.json",
		"GCE_METADATA_HOST=127.0.0.1:1",
		"HTTPS_PROXY=http://127.0.0.1:1", "https_proxy=http://127.0.0.1:1",
		"STORAGE_EMULATOR_HOST=",
	)
	for _, k := range agentenv.Markers {
		out = append(out, k+"=")
	}
	return out
}
