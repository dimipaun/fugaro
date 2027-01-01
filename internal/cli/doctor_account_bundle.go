package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/shellword"
)

const (
	doctorAccountInBundleID      = "account-in-bundle"
	doctorReviewSigningOrphanID  = "review-signing-orphan"
	doctorReviewSigningMissingID = "review-signing-missing"
)

// doctorAccountBundleChecks asks the bundle, by served account name (R2),
// whether it holds the token of each account `fugaro update` copies into it
// (copyAccountSources). The read is readCredentialsBundle's, with its fences:
// where it did not happen the answer is unknown, never absent.
//
// The same reading names review-signing keys a removed account left behind
// (reviewSigningOrphans): no second read of the secret.
func doctorAccountBundleChecks(ctx context.Context, lc *localcfg.Config, projSecrets []gcp.SecretInfo, projOK bool) []doctorCheck {
	if lc.CredentialsService == nil {
		return nil
	}
	accounts := copyAccountSources(lc)
	run := &initRun{w: io.Discard}
	names, read := run.readCredentialsBundle(ctx, lc)
	if !read {
		if len(accounts) == 0 {
			return nil
		}
		return []doctorCheck{{ID: doctorAccountInBundleID, Severity: "info", unread: true,
			Problem: "the credentials bundle was not read here, so whether it holds the Claude account tokens could not be checked",
			Fix:     unreadBundleFix()}}
	}
	var orphans []doctorCheck
	for _, acct := range reviewSigningOrphans(lc, "", names, run.credsReviewSigning) {
		// This machine's config may be stale: the published policy has the last
		// word on whether the key is live, and unread it earns no rm fix.
		fix := reviewSigningOrphanFix(acct)
		switch used, read := publishedPolicyUses(ctx, lc, acct); {
		case used:
			continue
		case !read:
			fix = "the published policy was not read; run " + selfCommand() + " doctor again once it reads"
		}
		orphans = append(orphans, doctorCheck{ID: doctorReviewSigningOrphanID, Severity: "warning",
			Problem: fmt.Sprintf(reviewSigningOrphanProblem, safetext.Field(acct)),
			Fix:     fix})
	}
	// An unread policy names no account, so it earns no finding.
	if account, err := reviewKeyAccount(ctx, lc); err == nil && !slices.Contains(run.credsReviewSigning, config.ReviewSigningKeySecret(account)) {
		orphans = append(orphans, doctorCheck{ID: doctorReviewSigningMissingID, Severity: "warning",
			Problem: fmt.Sprintf("no review-signing key for account %s, so fugaro review cannot sign", safetext.Field(account)),
			Fix:     selfCommand() + " update"})
	}
	if len(accounts) == 0 {
		return orphans
	}
	have := map[string]bool{}
	for _, s := range projSecrets {
		have[s.ID] = true
	}
	// Red only where a repository is on the service: its pool then lacks the
	// account (D4152). Repositories on their own mounted token are not broken.
	severity := "warning"
	for repo := range lc.Repos {
		if infra.CredentialsServiceServesChains(true, infra.ChainPlanFor(lc, repo)) {
			severity = ""
			break
		}
	}
	var out []doctorCheck
	for _, a := range accounts {
		if names[a.account] || a.account == config.DefaultClaudeAccount && !lc.NeedsDefaultClaudeToken() {
			continue
		}
		fix := selfCommand() + " creds set " + safetext.Field(a.entry)
		if !projOK || have[a.container] {
			fix = accountCopyLine(a.container, lc.GCPProject, a.entry)
		}
		out = append(out, doctorCheck{ID: doctorAccountInBundleID, Severity: severity,
			Problem: fmt.Sprintf("%s: its token is not in the credentials bundle", safetext.Field(a.account)),
			Fix:     fix})
	}
	if len(out) > 0 {
		return append(out, orphans...)
	}
	return append([]doctorCheck{{ID: doctorAccountInBundleID, OK: true, Severity: "info",
		Problem: "the credentials bundle holds every Claude account's token",
		Fix:     "nothing to run"}}, orphans...)
}

// unreadBundleFix names the cause the read was refused for: only a session that
// may not read the bundle is sent to the person's own terminal.
func unreadBundleFix() string {
	if agentMarker(os.Getenv, (&initRun{}).stdinTerminal()) != "" || managedFlagRunMarker(os.Getenv) != "" ||
		refuseHTTP2Debug(os.Getenv) != nil {
		return "run " + selfCommand() + " doctor in your own terminal"
	}
	return "the bundle could not be read: check your access and network"
}

// accountCopyLine is the one line that puts a container's token in the bundle,
// as `fugaro update` logs it and doctor prints it.
func accountCopyLine(container, project, entry string) string {
	return fmt.Sprintf("gcloud secrets versions access latest --secret %s --project %s | %s creds set %s",
		safetext.Field(container), shellword.Quote(project), selfCommand(), safetext.Field(entry))
}
