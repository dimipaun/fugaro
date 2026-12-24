package testreg

import "context"

// StubStore keeps nothing.
type StubStore struct{}

func (StubStore) Load(context.Context) (Registry, error) { return Registry{}, nil }

func (StubStore) Record(context.Context, RunResult) error { return nil }

func (StubStore) Fold(context.Context, func(*Registry)) (Registry, error) { return Registry{}, nil }
