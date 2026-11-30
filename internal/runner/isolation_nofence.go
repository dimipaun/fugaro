//go:build fugaro_nofence

package runner

// A binary built with this tag is one internal/testutil builds for the
// end-to-end tests, which run a cloud-mode runner on machines whose kernel
// refuses unprivileged user namespaces (isolation.go, IsolationOff). No
// release is built with it.
func init() { IsolationOff = true }
