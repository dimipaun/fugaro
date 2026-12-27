//go:build race

package localcfg

import "time"

// The race detector slows a linear read of the large mapping about 15x, and a loaded CI leg more (4-42s seen).
// The plain build's bound is what catches a quadratic read.
const largeMappingBound = 90 * time.Second
