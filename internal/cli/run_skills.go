package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/skillset"
	"github.com/dimipaun/fugaro/internal/task"
)

// pinProjectSkills writes the project's published skill set into spec (R4)
// when spec carries none: a retry or resume reuses its stored pin, and a
// follow-up builds a new spec, so it takes the latest set (D4544). No
// manifest, or an empty one, writes no field. A manifest that cannot be read
// refuses the launch: a run that silently lacked the project's skills would
// break the promise a publish makes.
func pinProjectSkills(ctx context.Context, env *cloudEnv, spec *task.Spec, warn io.Writer) error {
	if spec.Skills != nil || env == nil || env.bucket == nil {
		return nil
	}
	data, _, err := env.bucket.ReadMaxStrict(ctx, skillset.ManifestKey, manifestReadCap)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return nil
	case err != nil:
		return remote(fmt.Errorf("no run was launched: reading the project's skills (%s): %w", skillset.ManifestKey, err))
	}
	m, err := skillset.ParseManifest(data)
	if err != nil {
		return userErr("no run was launched: the project's skills manifest is invalid: %s; publish again with fugaro skills publish", pluginwire.Printable(oneLineCLI(err.Error())))
	}
	if m.Version != skillset.ManifestVersion {
		fmt.Fprintf(warn, "warning: skills manifest version %d is newer than this CLI; pinning the fields it knows\n", m.Version)
	}
	spec.Skills = skillset.PinOf(data, m)
	return nil
}
