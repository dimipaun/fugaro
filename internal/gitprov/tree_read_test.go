package gitprov

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
)

// TestReadTreeFilesReservesTheByteCeiling: reads in flight together are each
// handed what the ceiling has left after the others' reservations, so they
// cannot fetch past it between them.
func TestReadTreeFilesReservesTheByteCeiling(t *testing.T) {
	items := []TreeItem{{"a", 10}, {"b", 10}, {"c", 10}}
	var mu sync.Mutex
	var got []int64
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	go func() {
		for range 3 {
			<-started
		}
		close(release)
	}()
	_, err := ReadTreeFiles(context.Background(), items, TreeLimit{MaxBytes: 35},
		func(_ context.Context, _ int, max int64) ([]byte, error) {
			mu.Lock()
			got = append(got, max)
			mu.Unlock()
			started <- struct{}{}
			<-release
			return make([]byte, 10), nil
		}, func() error { return errors.New("over") })
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if !slices.Equal(got, []int64{15, 25, 35}) {
		t.Errorf("caps = %v, want [15 25 35]", got)
	}
}

// TestReadTreeFilesRefusesAReadPastItsCap: a read that returns more than it
// was handed is over the ceiling.
func TestReadTreeFilesRefusesAReadPastItsCap(t *testing.T) {
	_, err := ReadTreeFiles(context.Background(), []TreeItem{{"a", 1}}, TreeLimit{MaxBytes: 5},
		func(context.Context, int, int64) ([]byte, error) { return make([]byte, 6), nil },
		func() error { return ErrTreeTooLarge })
	if !errors.Is(err, ErrTreeTooLarge) {
		t.Fatalf("err = %v, want %v", err, ErrTreeTooLarge)
	}
}

// TestReadTreeFilesRefusesANegativeListedSize: a negative size must not widen
// the cap of the reads after it.
func TestReadTreeFilesRefusesANegativeListedSize(t *testing.T) {
	var caps []int64
	_, err := ReadTreeFiles(context.Background(), []TreeItem{{"a", -1 << 50}, {"b", 1}}, TreeLimit{MaxBytes: 100},
		func(_ context.Context, _ int, max int64) ([]byte, error) { caps = append(caps, max); return nil, nil },
		func() error { return ErrTreeTooLarge })
	if !errors.Is(err, ErrTreeTooLarge) {
		t.Fatalf("err = %v, want %v", err, ErrTreeTooLarge)
	}
	for _, c := range caps {
		if c > 100 {
			t.Errorf("cap %d is over the ceiling", c)
		}
	}
}

// TestReadTreeFilesRefusesAReadPastItsCapWithinTheTotal: the read is over its
// own cap though the total is under the ceiling.
func TestReadTreeFilesRefusesAReadPastItsCapWithinTheTotal(t *testing.T) {
	items := []TreeItem{{"a", 90}, {"b", 1}}
	hold := make(chan struct{})
	_, err := ReadTreeFiles(context.Background(), items, TreeLimit{MaxBytes: 100},
		func(_ context.Context, i int, _ int64) ([]byte, error) {
			if i == 0 {
				<-hold
				return nil, nil
			}
			defer close(hold)
			return make([]byte, 50), nil // cap for b is 100-90 reserved by a
		}, func() error { return ErrTreeTooLarge })
	if !errors.Is(err, ErrTreeTooLarge) {
		t.Fatalf("err = %v, want %v", err, ErrTreeTooLarge)
	}
}
