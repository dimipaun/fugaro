package infra

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// TestOptionalSecretIsOnlyTheAnthropicKey: every other secret a job mounts is
// required, so its absence still holds the job back.
//
// The predicate is the last trace of the Anthropic key's own mount: it was the
// one credential a job could go without, and it went with the key that named
// it (F3, R1) — no job mounts it now — so this is the whole of what the answer
// still decides (readiness.go, doctor.go).
func TestOptionalSecretIsOnlyTheAnthropicKey(t *testing.T) {
	if !OptionalSecret(config.AnthropicSecret) {
		t.Error("the Anthropic key is not optional")
	}
	for logical := range config.ReservedSecrets {
		if logical == config.AnthropicSecret {
			continue
		}
		if OptionalSecret(logical) {
			t.Errorf("%s is optional, and it must not be", logical)
		}
	}
}
