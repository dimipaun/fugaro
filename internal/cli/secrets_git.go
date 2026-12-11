package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// secretsGitName is a git credential: the service holds it, not a container.
func secretsGitName(name string) bool {
	return name == config.BitbucketSecret || name == config.GitHubAppKeySecret
}

// secretsSetGit stores a git credential through creds set's own writer, which
// keeps its agent and run refusal and reads no flag of the secrets family.
func secretsSetGit(cmd *cobra.Command, o secretsOptions, name string) error {
	if err := credsSet(cmd, credsOptions{cloud: o.cloud, asJSON: o.asJSON}, name, false, &bitbucketTokenFlags{}); err != nil {
		return err
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "note: %s is stored in the credentials service's bundle, like `%s creds set`\n",
		pluginwire.Printable(name), selfCommand())
	return nil
}
