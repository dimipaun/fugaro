package testreg

import "context"

// StubSelector selects nothing.
type StubSelector struct{}

func (StubSelector) Select(context.Context, Request) (Selection, error) { return Selection{}, nil }
