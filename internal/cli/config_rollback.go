package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

func newConfigRollbackCmd() *cobra.Command {
	var only string
	var executable bool
	var merge mergeFlags
	cmd := &cobra.Command{
		Use:   "rollback GEN",
		Short: "Publish an earlier generation of the repo settings or project config again, as a new generation",
		Long: "Read generation GEN (see fugaro config history), check it, and publish its content as a new generation: " +
			"history is never rewritten. The project keys of this machine's working copy become the restored ones; " +
			"a key of this machine's own <project>.local.yaml is never touched. The default document is the project config. A coding agent's session is refused.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			gen, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil || gen < 1 {
				return userErr("nothing was published: GEN is a generation number from fugaro config history")
			}
			if ctx, err = merge.context(ctx); err != nil {
				return err
			}
			if m := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())); m != "" {
				return userErr("nothing was published: a coding agent's session (%s is set) cannot roll back; run it in your own terminal", m)
			}
			s, err := openCfgSession(ctx, only)
			if err != nil {
				return err
			}
			s.warn = cmd.ErrOrStderr()
			defer s.b.Close()
			if err := requireManaged(ctx, cmd, s.lc); err != nil {
				return err
			}
			if only == "" {
				if only = docProject; s.project == nil {
					only = docLayer
				}
			}
			ds := s.docs(only)
			if len(ds) == 0 {
				return userErr("nothing was published: this installation publishes no %s", only)
			}
			return s.rollback(ctx, cmd.OutOrStdout(), cmd.ErrOrStderr(), ds[0], gen, executable)
		},
	}
	cmd.Flags().StringVar(&only, "document", "", "layer or project (default: project)")
	cmd.Flags().BoolVar(&executable, "executable-changes", false, "allow a change to a template's commands or image steps, the project's preflight, or either's env (they run, or set what runs, in every repository they apply to)")
	cmd.Flags().StringVarP(&merge.message, "message", "m", "", "a line saying why, kept with the published generation (at most 200 characters)")
	return cmd
}

// rollback publishes generation gen of d as a new generation. It replaces the
// object whole, conditional on the generation listed here: a rollback is the
// restore of one document, so a three-way merge with the keys it undoes would
// keep them.
func (s *cfgSession) rollback(ctx context.Context, out, errOut io.Writer, d *cfgDoc, gen int64, executable bool) error {
	vs, err := s.b.ListVersions(ctx, d.key)
	switch {
	case errors.Is(err, blobx.ErrNoGenerations):
		return userErr("nothing was published: the runs bucket keeps no object generations, so there is nothing to roll back to")
	case err != nil:
		return bucketErr("gs://"+s.anchor.Bucket, "listing "+d.key, err)
	case len(vs) == 0:
		return userErr("nothing was published: the %s is not published yet", d.name)
	}
	old, err := cfgReadGeneration(ctx, s.b, d.key, gen)
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return userErr("nothing was published: the bucket holds no generation %d of the %s (fugaro config history)", gen, d.name)
	case err != nil:
		return bucketErr("gs://"+s.anchor.Bucket, "reading "+d.key+" at generation "+strconv.FormatInt(gen, 10), err)
	}
	if d.name == docProject {
		// A generation a release behind wrote may hold the retired grades: no
		// publish carries them.
		if old, _, err = withoutTopLevel(old, retiredProjectKey); err != nil {
			return userErr("nothing was published: %v", err)
		}
	}
	if err := s.restorable(d, old); err != nil {
		if errors.Is(err, errBeforeRename) {
			// The published one has the old name too: there is no later one to choose.
			if now, _, rerr := s.b.ReadMaxStrict(ctx, d.key, d.limit); rerr == nil && errors.Is(s.restorable(d, now), errBeforeRename) {
				err = errors.New("is from before the rename: run fugaro update")
			}
		}
		return userErr("nothing was published: generation %d %s", gen, err)
	}
	if err := settingsAccessGate(ctx, s.lc, "fugaro config rollback"); err != nil {
		return err
	}
	cur := vs[0].Generation
	if cur == gen {
		fmt.Fprintf(out, "generation %d is already the published %s: nothing to do\n", gen, d.name)
		return nil
	}
	now, g, rerr := s.b.ReadMaxStrict(ctx, d.key, d.limit)
	if rerr == nil && g == cur && bytes.Equal(now, old) {
		fmt.Fprintf(out, "the published %s already holds generation %d's content: nothing to do\n", d.name, gen)
		return nil
	}
	if d.name == docProject {
		if err := checkRecordedAddress(ctx, s.lc, old, s.anchor, s.warnLine, nil); err != nil {
			return fmt.Errorf("nothing was published: %w", err)
		}
	}
	ctx = publishContext(ctx, s.lc)
	var newGen int64
	if d.name == docLayer {
		l, _ := projectLayerProblems(old, s.lc)
		// Conditioned on the generation listed above, so a publisher landing
		// since is refused as the project path refuses it.
		var at *layerAt
		if rerr == nil {
			if g != cur {
				return userErr("nothing was published: another publisher changed the %s while this ran; look at it (fugaro config history) and run this again", d.name)
			}
			at = &layerAt{old: now, gen: cur, exists: true}
		}
		if newGen, err = publishRepos(ctx, errOut, s.b, l, executable, at, layerRecord{}, nil); err != nil {
			return err
		}
		if failed := fanOutLayer(ctx, nil, out, &cloudEnv{lc: s.lc, bucket: s.b}, l, newGen); failed > 0 {
			return remote(fmt.Errorf("the repo settings is published, but %d repository copy(ies) failed (listed above); run this again", failed))
		}
	} else {
		projectPublishRace(ctx, s.b)
		switch newGen, err = s.b.ReplaceIfType(ctx, d.key, old, "application/yaml", cur, nil); {
		case errors.Is(err, blobx.ErrConflict), errors.Is(err, blobx.ErrExists):
			return userErr("nothing was published: another publisher changed the %s while this ran; look at it (fugaro config history) and run this again", d.name)
		case errors.Is(err, blobx.ErrForbidden):
			return operatorWriteErr(s.lc.BucketURL(), d.key, err)
		case err != nil:
			return remote(fmt.Errorf("nothing was published: writing %s: %w", d.key, err))
		}
	}
	fmt.Fprintf(out, "published generation %d of the %s again as generation %d\n", gen, d.name, newGen)
	if d.name == docProject {
		ours, err := projectOurs(s.lc, "", old)
		if err != nil {
			return err
		}
		if err := recordProjectConfig(s.lc, ours, old, newGen, out); err != nil {
			return fmt.Errorf("the %s was published, and this step failed after it: %w", d.name, err)
		}
		return nil
	}
	d.gen = newGen
	if err := s.applyPull(&pullPlan{d: d, ours: d.ours, merged: old}, out); err != nil {
		return fmt.Errorf("the %s was published, and this step failed after it: %w", d.name, err)
	}
	return nil
}

// errBeforeRename refuses a generation that holds an old key name: published
// again, every reader of the project would refuse it.
var errBeforeRename = errors.New("is from before the rename: choose a later one")

// restorable says why this release would not publish data again, without
// quoting it: what the bucket holds is unvalidated text.
func (s *cfgSession) restorable(d *cfgDoc, data []byte) error {
	if len(data) > d.limit {
		return errors.New("is over the size limit")
	}
	if d.name == docProject {
		if err := checkProjectDocument(data, s.anchor); err != nil {
			if errors.Is(err, errProjectNewer) {
				return err
			}
			if errors.Is(err, localcfg.ErrOldJobShapes) {
				return errBeforeRename
			}
			return errors.New("is not a valid project config")
		}
		return nil
	}
	if _, ps := projectLayerProblems(data, s.lc); config.RefusesRenamedKeys(ps) {
		return errBeforeRename
	} else if len(ps) > 0 {
		return errors.New("is not a valid repo settings")
	}
	return nil
}
