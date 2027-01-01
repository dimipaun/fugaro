package access

import (
	"context"
	"slices"
	"testing"
)

const (
	bitbucketID = "557058:00000000-0000-0000-0000-000000000001"
	shortBBID   = "00000000000000000000abcd"
)

func TestReadAccounts(t *testing.T) {
	f, db := accessDB(t)
	ctx := context.Background()

	got, err := ReadAccounts(ctx, db)
	if err != nil || len(got.List) != 0 || got.ETag != "null_etag" {
		t.Fatalf("an absent node = %+v, %v; want an empty map and the null ETag", got, err)
	}

	entry := func(fields map[string]any) map[string]any {
		return map[string]any{"accounts": []any{fields}}
	}
	for name, c := range map[string]struct {
		node any
		want []Account
	}{
		"both hosts": {entry(map[string]any{"user": alice, "github": "1001", "bitbucket": bitbucketID}),
			[]Account{{User: alice, GitHub: "1001", Bitbucket: bitbucketID}}},
		"unknown fields": {map[string]any{"version": 2, "accounts": []any{map[string]any{"user": alice, "github": "1001", "gitlab": "x"}}},
			[]Account{{User: alice, GitHub: "1001"}}},
		"only a newer host's ID": {entry(map[string]any{"user": alice, "gitlab": "x"}), []Account{{User: alice}}},
		"only an unknown field":  {map[string]any{"version": 2}, nil},
	} {
		f.Set(PathAccounts, c.node)
		got, err := ReadAccounts(ctx, db)
		if err != nil || !slices.Equal(got.List, c.want) || got.ETag == "" || got.ETag == "null_etag" {
			t.Errorf("%s: %+v, %v; want %+v and the node's ETag", name, got, err, c.want)
		}
	}

	for name, node := range map[string]any{
		"not an object":              "accounts",
		"a list that is not one":     map[string]any{"accounts": "x"},
		"no user":                    entry(map[string]any{"github": "1001"}),
		"a user that is no member":   entry(map[string]any{"user": "alice@example.com", "github": "1001"}),
		"a numeric ID":               entry(map[string]any{"user": alice, "github": 1001}),
		"a login":                    entry(map[string]any{"user": alice, "github": "alice"}),
		"the other host's ID":        entry(map[string]any{"user": alice, "github": bitbucketID}),
		"an ID Bitbucket cannot use": entry(map[string]any{"user": alice, "bitbucket": "1001"}),
	} {
		f.Set(PathAccounts, node)
		if got, err := ReadAccounts(ctx, db); err == nil {
			t.Errorf("%s: read as %+v, want an error", name, got)
		}
	}
}

func TestAccountsHolder(t *testing.T) {
	a := Accounts{List: []Account{
		{User: alice, GitHub: "1001"},
		{User: bob, GitHub: "1002", Bitbucket: shortBBID},
	}}
	for _, c := range []struct {
		provider, id, want string
	}{
		{"github", "1001", alice},
		{"bitbucket", shortBBID, bob},
		{"bitbucket", "1001", ""},
		{"github", "1003", ""},
		{"bitbucket", "", ""}, // alice has no Bitbucket account
		{"gitlab", "1001", ""},
		{"", "1001", ""},
	} {
		if got, ok := a.Holder(c.provider, c.id); got != c.want || ok != (c.want != "") {
			t.Errorf("Holder(%q, %q) = %q, %v; want %q", c.provider, c.id, got, ok, c.want)
		}
	}
}

func TestTwoHoldersIsNoHolder(t *testing.T) {
	a := Accounts{List: []Account{{User: alice, GitHub: "1001"}, {User: bob, GitHub: "1001"}}}
	if got, ok := a.Holder("github", "1001"); ok || got != "" {
		t.Errorf("an ID two people hold is %q's", got)
	}
	a.List[1].User = "user:Alice@example.com"
	if got, ok := a.Holder("github", "1001"); !ok || got != alice {
		t.Errorf("one person's address in two cases = %q, %v; want %q", got, ok, alice)
	}
}
