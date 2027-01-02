package access

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/rtdb"
)

func TestWriteAccounts(t *testing.T) {
	f, db := accessDB(t)
	ctx := context.Background()
	want := []Account{{User: alice, GitHub: "1001", Bitbucket: bitbucketID}, {User: "user:bob@example.com", Bitbucket: shortBBID}}

	if err := WriteAccounts(ctx, db, want, "null_etag"); err != nil {
		t.Fatal(err)
	}
	got, err := ReadAccounts(ctx, db)
	if err != nil || !slices.Equal(got.List, want) {
		t.Fatalf("read back %+v, %v; want %+v", got.List, err, want)
	}
	if err := WriteAccounts(ctx, db, nil, "null_etag"); !errors.Is(err, rtdb.ErrPrecondition) {
		t.Errorf("a stale ETag wrote: %v", err)
	}

	// One bad row would stop every follow-up that asks.
	before := f.Value(PathAccounts)
	for name, bad := range map[string]Account{
		"no user":                  {GitHub: "1001"},
		"a user that is no member": {User: "alice@example.com", GitHub: "1001"},
		"a login":                  {User: alice, GitHub: "alice"},
		"the other host's ID":      {User: alice, Bitbucket: "1001"},
	} {
		if err := WriteAccounts(ctx, db, []Account{want[0], bad}, got.ETag); err == nil {
			t.Errorf("%s was written", name)
			f.Set(PathAccounts, before)
		}
	}
	if again, err := ReadAccounts(ctx, db); err != nil || again.ETag != got.ETag {
		t.Errorf("a refused write moved the node: %+v, %v", again, err)
	}

	if err := WriteAccounts(ctx, db, nil, got.ETag); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadAccounts(ctx, db); err != nil || len(got.List) != 0 {
		t.Errorf("the emptied map reads %+v, %v", got, err)
	}
}
