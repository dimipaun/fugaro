package image

import (
	"context"
	"errors"
	"testing"
)

type fakePlatforms struct {
	children map[string]string
	err      error
}

func (f fakePlatforms) Platforms(context.Context, string) (map[string]string, error) {
	return f.children, f.err
}

func checkResolve(t *testing.T, r Platforms, arch, wantDigest, wantPlatform string) {
	t.Helper()
	digest, platform, err := ResolveLocal(context.Background(), r, "reg/img:latest", "x86", arch)
	if digest != wantDigest || platform != wantPlatform || !errors.Is(err, r.(fakePlatforms).err) {
		t.Errorf("ResolveLocal = %q, %q, %v; want %q, %q", digest, platform, err, wantDigest, wantPlatform)
	}
}

func TestResolveArmChild(t *testing.T) {
	checkResolve(t, fakePlatforms{children: map[string]string{"linux/amd64": "x86", "linux/arm64": "arm"}}, "arm64", "arm", "linux/arm64")
}

func TestResolveStaleIndexFallsBackToX86(t *testing.T) {
	for _, r := range []fakePlatforms{
		{children: map[string]string{"linux/amd64": "older", "linux/arm64": "arm"}},
		{children: map[string]string{"linux/amd64": "x86"}},
		{}, // a single image
		{err: errors.New("HTTP 500")},
	} {
		checkResolve(t, r, "arm64", "x86", "linux/amd64")
	}
}

func TestResolveAmd64Host(t *testing.T) {
	checkResolve(t, fakePlatforms{children: map[string]string{"linux/amd64": "x86", "linux/arm64": "arm"}}, "amd64", "x86", "linux/amd64")
}
