package config

import (
	"strings"
	"testing"
)

// The landing policy is the project's: a repository's file cannot set it, and
// the refusal says where it is set.
func TestLandingPolicyRefusedInRepoFile(t *testing.T) {
	_, ps := decodeBytes([]byte("version: 2\nlanding_policy: in-job\n"))
	if len(ps) != 1 || ps[0].Line != 2 || !strings.Contains(ps[0].Message, "settings set landing_policy") {
		t.Errorf("problems = %v", ps)
	}
}
