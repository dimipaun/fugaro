package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/skillset"
)

// The project's skill set (docs/cloud-skills-plugins, D4543): one set an owner
// publishes to fugaro/skills/, which every launch pins and every coding stage
// loads with --plugin-dir.
func newSkillsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "skills",
		Short: "Publish and list the project's skills and plugins, loaded by every cloud run",
		Long: "The project's skills live in fugaro/skills/ in the runs bucket. Each launch pins the\n" +
			"published set; coding stages load it with --plugin-dir. MCP servers never start.\n" +
			"See docs/how-to/project-skills.md.",
	}
	cmd.AddCommand(newSkillsPublishCmd(), newSkillsLsCmd())
	return cmd
}

// manifestReadCap bounds the manifest read: 2,000 file rows fit well under it.
const manifestReadCap = 4 << 20

func newSkillsPublishCmd() *cobra.Command {
	var o cloudOptions
	cmd := &cobra.Command{
		Use:   "publish DIR",
		Short: "Publish DIR's plugins, skills and commands as the project's skill set (an empty DIR empties it)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			// A published hook runs in every repository's runs, unfenced on
			// some stages (D4546), so an agent never publishes one (F17).
			if m := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())); m != "" {
				return skillsPublishAgentRefusal(m)
			}
			set, err := skillset.Collect(args[0])
			if err != nil {
				return userErr("nothing was published: %s", pluginwire.Printable(oneLineCLI(err.Error())))
			}
			env, err := openCloud(ctx, o)
			if err != nil {
				return err
			}
			defer env.Close()
			if err := settingsAccessGate(ctx, env.lc, "fugaro skills publish"); err != nil {
				return err
			}
			if fakeEndpointsOnGS(env.lc, env.lc.BucketURL()) {
				return userErr("nothing was published: the project's storage endpoint is a fake")
			}
			manifest, uploaded, err := skillset.Publish(ctx, skillStore{env.bucket}, set)
			if errors.Is(err, blobx.ErrForbidden) {
				return operatorWriteErr("gs://"+env.bucket.GCSName, skillset.ManifestKey, err)
			}
			if err != nil {
				return remote(fmt.Errorf("nothing was published: %w", err))
			}
			m, _ := skillset.ParseManifest(manifest)
			out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
			if pin := skillset.PinOf(manifest, m); pin == nil {
				fmt.Fprintln(out, "published an empty skill set: runs load no project skills")
			} else {
				fmt.Fprintf(out, "published %d files in %s (%d new), sha256 %s\n",
					len(m.Files), strings.Join(set.Plugins(), ", "), uploaded, pin.ManifestSHA256)
			}
			if len(set.MCP) > 0 {
				fmt.Fprintf(errOut, "note: MCP servers in %s will not start in runs\n", strings.Join(set.MCP, ", "))
			}
			if len(set.Skipped) > 0 {
				fmt.Fprintf(errOut, "note: not published: %s\n", pluginwire.Printable(strings.Join(set.Skipped, ", ")))
			}
			return nil
		},
	}
	addCloudFlags(cmd, &o)
	return cmd
}

// skillsPublishAgentRefusal is what an agent session reads.
func skillsPublishAgentRefusal(marker string) error {
	return userErr("nothing was published: published skills run in every repository's runs: %s", initflow.AgentRefusal(marker))
}

// skillStore is the runs bucket as a publish writes it.
type skillStore struct{ b *blobx.Bucket }

func (s skillStore) Exists(ctx context.Context, key string) (bool, error) {
	return s.b.Exists(ctx, key)
}

func (s skillStore) Create(ctx context.Context, key string, data []byte) error {
	if _, err := s.b.Create(ctx, key, data, "application/octet-stream"); err != nil && !errors.Is(err, blobx.ErrExists) {
		return err
	}
	return nil
}

func (s skillStore) PutManifest(ctx context.Context, data []byte) error {
	return s.b.Put(ctx, skillset.ManifestKey, data, "application/json")
}

func newSkillsLsCmd() *cobra.Command {
	var o cloudOptions
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List the project's published skill set",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			env, err := openCloud(ctx, o)
			if err != nil {
				return err
			}
			defer env.Close()
			data, _, err := env.bucket.ReadMaxStrict(ctx, skillset.ManifestKey, manifestReadCap)
			var pin skillset.Pin
			pin.Files = []skillset.File{}
			switch {
			case errors.Is(err, blobx.ErrNotExist):
			case err != nil:
				return remote(fmt.Errorf("reading %s: %w", skillset.ManifestKey, err))
			default:
				m, err := skillset.ParseManifest(data)
				if err != nil {
					return userErr("%s: %s", skillset.ManifestKey, pluginwire.Printable(oneLineCLI(err.Error())))
				}
				if m.Version != skillset.ManifestVersion {
					fmt.Fprintf(cmd.ErrOrStderr(), "warning: manifest version %d is newer than this CLI reads; showing the fields it knows\n", m.Version)
				}
				if p := skillset.PinOf(data, m); p != nil {
					pin = *p
				}
			}
			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(pin)
			}
			if len(pin.Files) == 0 {
				fmt.Fprintln(out, "the project publishes no skills (fugaro skills publish DIR)")
				return nil
			}
			for _, f := range pin.Files {
				fmt.Fprintf(out, "%s\t%s\t%d\t%s\n", pluginwire.Printable(f.Plugin), pluginwire.Printable(f.Path), f.Size, f.Mode)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the set as JSON")
	addCloudFlags(cmd, &o)
	return cmd
}
