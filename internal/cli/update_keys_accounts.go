package cli

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// update_keys_accounts.go is the Claude-account half of the credentials copy
// (A1, D4150): the token of every account a run of this installation draws on
// reaches the credentials service's bundle, which is the only place a profile
// job is served a model credential from.
//
// **It is a copy if absent, and that is the whole of what makes it different
// from the model-key half** (update_keys.go). An account's entry is a plain
// scalar under the account's own name, so it carries no marker (D3015) and this
// half never follows a newer container version (D3014 is about an entry the
// copy wrote): an entry the bundle already holds is a person's `fugaro creds
// set` or an earlier update's own write, and it is never replaced. A copy that
// writes only an absent entry needs no marker to tell its own value from a
// person's, which is the whole of what D3015's narrowing was read as forbidding
// (F1).
//
// **One home, project-wide** (R1). The token is read from the account's
// project-wide container (gcp.ProjectSecretID of the name
// config.ClaudeAccountSecret builds), and a repository-scoped
// claude-oauth-token is never read: the entry is shared by design, so writing
// one from a repository's container would widen that repository's token to
// every repository the account serves.
//
// **The accounts join the model keys' ONE document write.** They are rows of the
// same plan, written by copyPlan.document into the same root and landed by the
// same bundleAddVerified call with p.before (F11): a version holding the keys
// and not the tokens is the half-applied move the one-version rule exists to
// prevent.

// accountCopy is one Claude account whose token this run may add to the bundle:
// the account's name as the config spells it, the bundle entry its token is
// under, and the project-wide container the token lives in.
type accountCopy struct {
	// account is the claude_accounts key, or config.DefaultClaudeAccount for the
	// account the bare claude-oauth-token holds. It is the name this stage's
	// warning prints.
	account string
	// entry is the bundle entry the token belongs under, and the logical name of
	// its container: config.ClaudeAccountSecret, which is the one name an
	// account's token has (D3015).
	entry string
	// container is the project-wide Secret Manager ID the token is read from
	// (R1).
	container string
}

// key is the account in the shape the container read and its failures speak: a
// logical name, the entry it belongs under, and no repository.
func (a accountCopy) key() keyCopy {
	return keyCopy{container: a.entry, entry: a.entry, credential: a.account}
}

// copyAccountSources answers the accounts this run's copy works on: every key of
// the local config's claude_accounts, and the default account where this
// installation runs on it (R1, D4150).
//
// It is the account half's own source and not a third family of copySources
// (F3): copySources is also what update_delete_keys.go retires containers from.
//
// It is a variable for copySources' reason: the machinery the rest of this half
// is — the read, the write and the warning — can be put in front of accounts a
// test builds.
var copyAccountSources = func(lc *localcfg.Config) []accountCopy {
	var out []accountCopy
	seen := map[string]bool{}
	add := func(name string) {
		entry := config.ClaudeAccountSecret(name)
		// An account named "default" and the default account are one entry: the
		// name is a pure function of the account and both spell the bare
		// claude-oauth-token.
		if seen[entry] {
			return
		}
		seen[entry] = true
		out = append(out, accountCopy{
			account:   name,
			entry:     entry,
			container: gcp.ProjectSecretID(lc.Name, entry),
		})
	}
	for _, name := range slices.Sorted(maps.Keys(lc.ClaudeAccounts)) {
		// A key credential is in claude_accounts too, but its value is under credential-<name>-key.
		if c, ok := config.CredentialNamed(lc.Credentials, name); ok && config.KeyCredentialType(c.Type) {
			continue
		}
		add(name)
	}
	if lc.RunsOnDefaultClaudeAccount() {
		add(config.DefaultClaudeAccount)
	}
	return out
}

// copyAccountRow is one account and what this run does with its token: the token
// is added to the bundle (copyNew), the bundle already holds an entry under the
// account's name and it is left exactly as it is (copyUnchanged), or the
// container holds no version this run can read and the account is named in one
// warning (copyAbsent, warnAbsent).
type copyAccountRow struct {
	source accountCopy
	// held is the container's newest version as it was read: the version number,
	// the bytes (in memory and nowhere else) and the slot the run's redaction
	// keeps them out of any output with. It is nil for the two states that read
	// no value.
	held  *copyHold
	state copyRowState
}

// readAccounts reads each account's container and decides what the bundle's own
// entry makes of it (D4150). It is the model keys' read with the marker's rules
// dropped, for the reason this file's header gives.
func (p *copyPlan) readAccounts(ctx context.Context, e *initEngine, accounts []accountCopy) error {
	for _, ac := range accounts {
		row, err := p.readAccount(ctx, e, ac)
		if err != nil {
			return err
		}
		if row.state == copyAbsent && ac.account == config.DefaultClaudeAccount && !e.lc.NeedsDefaultClaudeToken() {
			continue
		}
		p.accounts = append(p.accounts, row)
	}
	return nil
}

// readAccount is one account's whole answer: the entry the bundle holds under
// the account's name decides first, and only an absent entry is read from the
// container — so an entry the bundle already holds is never replaced and its
// container is never read.
func (p *copyPlan) readAccount(ctx context.Context, e *initEngine, ac accountCopy) (copyAccountRow, error) {
	row := copyAccountRow{source: ac}
	if _, found := p.heldEntryValue(ac.entry); found {
		row.state = copyUnchanged
		return row, nil
	}
	value, version, found, err := copyContainerNewest(ctx, p.store, ac.key(), ac.container)
	if err != nil {
		return row, err
	}
	if !found {
		// A container that is not there, one whose newest version is disabled,
		// and one holding no payload are the same absence (F12): the account is
		// named in one warning and nothing is written.
		row.state = copyAbsent
		return row, nil
	}
	e.slots()
	release, err := e.hold(value)
	if err != nil {
		clear(value)
		return row, err
	}
	row.held = &copyHold{value: value, version: version, release: release}
	p.held[ac.container] = row.held
	row.state = copyNew
	return row, nil
}

// accountWrites are the accounts whose token this run adds to the bundle.
func (p *copyPlan) accountWrites() []copyAccountRow {
	var out []copyAccountRow
	for _, row := range p.accounts {
		if row.state == copyNew {
			out = append(out, row)
		}
	}
	return out
}

// accountsAbsent is whether any account this run read had no version to copy —
// a container that is not there, one whose newest version is disabled, and one
// holding no payload (F12). It is what keeps the check from answering Done over
// an account nothing was copied for: Done is the loop's reason never to call
// Apply, and Apply is where warnAbsent names the account (R4).
func (p *copyPlan) accountsAbsent() bool {
	for _, row := range p.accounts {
		if row.state == copyAbsent {
			return true
		}
	}
	return false
}

// accountsClause counts the accounts this run found already in the bundle, for
// the idle line: a run whose keys are all in place says so about the accounts it
// checked too, rather than leaving a person to wonder whether they were looked
// at. The accounts the copy would WRITE make idle false, and the ones whose
// container holds nothing are named by warnAbsent's warning.
func (p *copyPlan) accountsClause() string {
	n := 0
	for _, row := range p.accounts {
		if row.state == copyUnchanged {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(", and %d Claude account token(s) already there", n)
}

// warnAbsent is what each account still absent after this run gets (D4150): the
// account, and the one command that puts its token in the bundle, with the full
// gcloud line in the run's log where a person copies it from (R4). It is the
// owner's update that reads the accounts, so a skipped stage never reaches it
// and a session is told the one line copyAccountsNotChecked is (R6).
func (p *copyPlan) warnAbsent(r *initRun) {
	for _, row := range p.accounts {
		if row.state != copyAbsent {
			continue
		}
		fix := infra.ClaudeTokenFix(selfCommand(), row.source.entry, quoteWord)
		if row.source.account == config.DefaultClaudeAccount {
			fix = selfCommand() + " creds set " + row.source.entry
		}
		r.warn(fmt.Sprintf("Claude account %s has no stored token, so no run can use it; run `%s`",
			safetext.Field(row.source.account), fix))
		// The read names the container the token lives in — gcloud reads Secret
		// Manager, which knows the derived ID and not the logical entry — and
		// the write names the entry, which is the name `creds set` writes into
		// the bundle (R1, R4). The project is named because gcloud reads the
		// container out of the caller's own default project otherwise: on a
		// machine whose default is another project the line fails as not found,
		// and one that holds a secret of the same ID would put that project's
		// value into this bundle.
		r.detailOnly(accountCopyLine(row.source.container, p.store.project, row.source.entry))
	}
}
