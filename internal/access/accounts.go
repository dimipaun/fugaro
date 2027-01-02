package access

import (
	"context"
	"fmt"

	"github.com/dimipaun/fugaro/internal/followup"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// PathAccounts is where a person's git accounts are kept. It sits beside
// PathNode for the same fence, and is its own node because Decode refuses a
// roster with a field it does not know.
const PathAccounts = "config/admin/git_accounts"

// Account is one person's accounts on the git hosts, by the IDs followup.trusted
// takes; an empty ID is no account there. It gives nothing without a grant.
type Account struct {
	User      string `json:"user"` // Member's "user:<address>" form
	GitHub    string `json:"github"`
	Bitbucket string `json:"bitbucket"`
}

// Accounts is one read of the map, with the ETag a write must carry.
type Accounts struct {
	List []Account
	ETag string
}

// accountsDoc is the node's wire shape.
type accountsDoc struct {
	Accounts []Account `json:"accounts"`
}

// ReadAccounts reads the map. An absent node is an empty map; one that cannot
// be read, or holds a bad value, is an error and never an empty map.
func ReadAccounts(ctx context.Context, db *rtdb.Client) (Accounts, error) {
	// Lenient about unknown fields: a newer CLI may have written the node.
	var doc accountsDoc
	etag, _, err := db.GetETag(ctx, PathAccounts, &doc)
	if err != nil {
		return Accounts{}, fmt.Errorf("reading %s: %w", PathAccounts, err)
	}
	if err := checkAccounts(doc.Accounts); err != nil {
		return Accounts{}, fmt.Errorf("reading %s, %w", PathAccounts, err)
	}
	return Accounts{List: doc.Accounts, ETag: etag}, nil
}

// checkAccounts is the one rule the reader and the writer share.
func checkAccounts(list []Account) error {
	for i, a := range list {
		if _, err := canonicalMember(a.User); err != nil {
			return fmt.Errorf("account %d: %w", i+1, err)
		}
		for _, provider := range gitprov.Kinds {
			if id := a.id(provider); id != "" && len(followup.ForProvider([]string{id}, provider)) == 0 {
				return fmt.Errorf("account %d: %q is not a %s account ID", i+1, id, provider)
			}
		}
	}
	return nil
}

// Holder returns the one person linked to an account. An ID two people hold has
// no holder: either could be the wrong one.
func (a Accounts) Holder(provider, id string) (user string, ok bool) {
	if id == "" {
		return "", false
	}
	for _, acc := range a.List {
		if acc.id(provider) != id {
			continue
		}
		if user != "" && !SameAddress(user, acc.User) {
			return "", false
		}
		if user == "" {
			user = acc.User
		}
	}
	return user, user != ""
}

func (a Account) id(provider string) string {
	switch provider {
	case gitprov.KindGitHub:
		return a.GitHub
	case gitprov.KindBitbucket:
		return a.Bitbucket
	}
	return ""
}
