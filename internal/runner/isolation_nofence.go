//go:build fugaro_nofence

package runner

import "github.com/dimipaun/fugaro/internal/toolpath"

// A binary built with this tag is one internal/testutil builds for the
// end-to-end tests, which run a cloud-mode runner on machines whose kernel
// refuses unprivileged user namespaces (isolation.go, IsolationOff). No
// release is built with it. No tool location check either: in a worker image,
// which carries toolpath.Mark, a test run does not see its tools as root-owned
// (#7212).
func init() { IsolationOff, toolpath.Mark = true, "" }
