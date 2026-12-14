package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/shellword"
)

const doctorAccountInBundleID = "account-in-bundle"

// doctorAccountBundleChecks asks the bundle, by served account name (R2),
// whether it holds the token of each account `fugaro update` copies into it
// (copyAccountSources). The read is readCredentialsBundle's, with its fences:
// where it did not happen the answer is unknown, never absent.
func doctorAccountBundleChecks(ctx context.Context, lc *localcfg.Config, projSecrets []gcp.SecretInfo, projOK bool) []doctorCheck {
	accounts := copyAccountSources(lc)
	if lc.CredentialsService == nil || len(accounts) == 0 {
		return nil
	}
	names, read := (&initRun{w: io.Discard}).readCredentialsBundle(ctx, lc)
	if !read {
		return []doctorCheck{{ID: doctorAccountInBundleID, Severity: "info", unread: true,
			Problem: "the credentials bundle was not read here, so whether it holds the Claude account tokens could not be checked",
			Fix:     "run " + selfCommand() + " doctor in your own terminal"}}
	}
	have := map[string]bool{}
	for _, s := range projSecrets {
		have[s.ID] = true
	}
	var out []doctorCheck
	for _, a := range accounts {
		if names[a.account] {
			continue
		}
		fix := selfCommand() + " creds set " + safetext.Field(a.entry)
		if !projOK || have[a.container] {
			fix = accountCopyLine(a.container, lc.GCPProject, a.entry)
		}
		out = append(out, doctorCheck{ID: doctorAccountInBundleID,
			Problem: fmt.Sprintf("%s: its token is not in the credentials bundle", safetext.Field(a.account)),
			Fix:     fix})
	}
	if len(out) > 0 {
		return out
	}
	return []doctorCheck{{ID: doctorAccountInBundleID, OK: true, Severity: "info",
		Problem: "the credentials bundle holds every Claude account's token",
		Fix:     "nothing to run"}}
}

// accountCopyLine is the one line that puts a container's token in the bundle,
// as `fugaro update` logs it and doctor prints it.
func accountCopyLine(container, project, entry string) string {
	return fmt.Sprintf("gcloud secrets versions access latest --secret %s --project %s | %s creds set %s",
		safetext.Field(container), shellword.Quote(project), selfCommand(), safetext.Field(entry))
}
