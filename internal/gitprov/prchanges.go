package gitprov

import "context"

// PRChange is one file a pull request changes. PreviousPath is the path a
// rename or copy came from, so that a file moved out of a guarded folder is
// still seen there; Patch is the host's diff of it, "" when it gave none.
type PRChange struct {
	Path, PreviousPath, Patch string
}

// PRChanges is a pull request's changed files at one head. Truncated means
// there may be files the host did not list; PatchTruncated, that some file's
// change is not in its Patch. A gate reads either as unreadable.
type PRChanges struct {
	Files                     []PRChange
	Truncated, PatchTruncated bool
}

// PRChangesReader is implemented by a provider that can list a pull request's
// changed files. It answers ErrHeadMoved unless the head is expectedHeadSHA.
// It is not part of Provider: Bitbucket does not implement it.
type PRChangesReader interface {
	PRChanges(ctx context.Context, number int, expectedHeadSHA string) (PRChanges, error)
}
