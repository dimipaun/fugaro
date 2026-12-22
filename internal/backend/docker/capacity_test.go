package docker

import (
	"context"
	"testing"
)

func TestFreeSubtractsRunning(t *testing.T) {
	f := &fakeDocker{memory: 24 << 30}
	b := newBackend(f)
	if free, n, err := b.Free(context.Background()); err != nil || free != 24<<30 || n != 0 {
		t.Fatalf("idle: %d, %d, %v", free, n, err)
	}
	if _, err := b.Launch(context.Background(), launchSpec()); err != nil {
		t.Fatal(err)
	}
	if free, n, err := b.Free(context.Background()); err != nil || free != 16<<30 || n != 1 {
		t.Fatalf("one running: %d, %d, %v", free, n, err)
	}
}
