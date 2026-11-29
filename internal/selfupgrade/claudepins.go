package selfupgrade

// The release's pinned Claude Code (D3466): the native build images/base
// fetches, as the Go constants a run carries in its own binary rather than a
// value it reads from the image, a task field or the environment. A run on an
// image built before a Claude Code bump installs this build, so the pin moves
// with a Fugaro release and forces no image rebuild of its own.
//
// TestClaudePinsMatchBase fails until these agree with images/base/Dockerfile,
// which is the release's own statement of the pin.
const (
	ClaudeVersion     = "2.1.283"
	ClaudeSHA256AMD64 = "1859583ce32920595c61ef868bee52e1b1594f7486db209935e01f1e5e804ae2"
	ClaudeSHA256ARM64 = "346d294f0103d6fc0de11ac953579b5c62dfa90698a4cfc486b6f927c615e697"
)
