package docker

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend"
)

var _ backend.LocalCapacity = (*Backend)(nil)

// Free is Docker's memory less the running Fugaro containers' limits, and
// their count (D4528).
func (b *Backend) Free(ctx context.Context) (int64, int, error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	out, err := b.docker(ctx, nil, "info", "--format", "{{.MemTotal}}")
	if err != nil {
		return 0, 0, err
	}
	free, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil || free <= 0 {
		return 0, 0, fmt.Errorf("docker info: no MemTotal in %q", out)
	}
	running, err := b.containers(ctx, false)
	if err != nil {
		return 0, 0, err
	}
	for _, c := range running {
		free -= c.HostConfig.Memory
	}
	return free, len(running), nil
}
