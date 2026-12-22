package cli

import (
	"context"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// localBackend is what a local placement launches on.
type localBackend interface {
	backend.Backend
	backend.LocalCapacity
}

// openLocal opens no local backend, so every launch stays in the cloud until
// local placement is wired in.
func openLocal(context.Context, *localcfg.Config) (localBackend, error) { return nil, nil }
