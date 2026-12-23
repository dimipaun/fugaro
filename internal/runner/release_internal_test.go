package runner

import (
	"slices"
	"testing"
	"time"
)

func TestReleaseBumpFencedAndCapped(t *testing.T) {
	IsolationOff = false
	defer func() { IsolationOff = true }()
	r := &run{}
	c := r.releasedCmd("/d", "true", nil, nil)
	if len(c.Fence) == 0 || !slices.Equal(c.Fence, r.childFence()) {
		t.Errorf("released runs under %v, want childFence %v", c.Fence, r.childFence())
	}
	if releaseCap != 2*time.Minute {
		t.Errorf("releaseCap = %s, want 2m", releaseCap)
	}
}
