package image

import "context"

// Platforms reads the "os/arch" → digest children of the index a reference
// names, nil when it names a single image.
type Platforms interface {
	Platforms(ctx context.Context, ref string) (map[string]string, error)
}

// ResolveLocal picks the image a local run takes from a catalog tag on a
// machine of arch: the arm64 child when the tag's index still holds
// x86Digest (its ARM half was built from that build), else x86Digest.
//
// digest and platform are always usable; err only says why the index could
// not be read, for the caller to report.
func ResolveLocal(ctx context.Context, r Platforms, tag, x86Digest, arch string) (digest, platform string, err error) {
	digest, platform = x86Digest, "linux/amd64"
	if arch != "arm64" {
		return digest, platform, nil
	}
	children, err := r.Platforms(ctx, tag)
	if err != nil || children["linux/amd64"] != x86Digest || children["linux/arm64"] == "" {
		return digest, platform, err
	}
	return children["linux/arm64"], "linux/arm64", nil
}
