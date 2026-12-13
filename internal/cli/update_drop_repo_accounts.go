package cli

// update_drop_repo_accounts.go is plan task T9 of docs/no-repo-credential-tie
// (D3806): a repository names no Claude account of its own any more, so
// `fugaro update` writes the local config without the retired claude_accounts
// key.
//
// There is no stage and no edit here: the field is gone from localcfg.Repo, so
// the ordinary local-config write (initRun.writeLocalConfig, over
// next.Marshal()) already drops the key, and a file that still carries it loads
// because the parse folds the key away before the strict decode
// (localcfg.foldRetiredRepoAccounts). What is left for this file is the one
// line the update owes the owner — a credentials change is worth one line, and
// a file that lost the key silently would not say it had.
//
// The line pairs no repository with an account (D3803): it names a count and
// the account's own rule, never which repository named which account.

import (
	"fmt"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// dropRepoAccountsLine is what a run that dropped the key says. The count is
// interpolated so a second update, over a file that no longer holds the key,
// says nothing at all (countRepoAccounts is 0).
const dropRepoAccountsLine = "claude_accounts dropped from %s: an account's reach is its own allow_data_to"

// dropRepoAccountsNote is the line the local-config write prints, or "" when
// the bytes being replaced carried the key on no repository: the count is read
// off the bytes and not off the parsed config, because the fold strips the key
// before the decode.
func dropRepoAccountsNote(old []byte) string {
	n := localcfg.CountRetiredRepoAccounts(old)
	if n == 0 {
		return ""
	}
	return fmt.Sprintf(dropRepoAccountsLine, plural(n, "1 repository", fmt.Sprintf("%d repositories", n)))
}
