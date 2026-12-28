package runner

import (
	"testing"

	"github.com/dimipaun/fugaro/internal/orchestrator/sensitivity"
)

func TestMergeFloorCoversEveryReplayRefusedName(t *testing.T) {
	for _, name := range append([]string{".gitmodules"}, replayRefusedNames...) {
		for _, path := range []string{name, "a/b/" + name, "a/" + name + "/x"} {
			if len(sensitivity.Match([]string{path}, sensitivity.MergeFloor())) == 0 {
				t.Errorf("%s does not need a person", path)
			}
		}
	}
}
