package cli

import (
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// secretsGitName is a git credential: the service holds it, not a container.
func secretsGitName(name string) bool {
	return name == config.BitbucketSecret || name == config.GitHubAppKeySecret
}

// secretsClaudeRefusal: runs are served an account's token from the credentials
// bundle, which this command does not write. It runs before any value is read.
func secretsClaudeRefusal(name string) error {
	if name == config.ClaudeOAuthToken {
		return secretsGitRefusal(name)
	}
	return userErr("%s is stored with `%s`, not secrets set",
		pluginwire.Printable(name), infra.ClaudeTokenFix(selfCommand(), pluginwire.Printable(name), quoteWord))
}

// secretsGitRefusal runs before any value is read, so a piped value is never consumed.
func secretsGitRefusal(name string) error {
	n := pluginwire.Printable(name)
	return userErr("%s is stored with `%s creds set %s`, not secrets set", n, selfCommand(), n)
}
