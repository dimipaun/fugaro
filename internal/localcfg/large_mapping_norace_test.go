//go:build !race

package localcfg

import "time"

// Tight enough that a quadratic read (4s or more) fails a plain go test; a linear one takes 0.3s.
const largeMappingBound = 2 * time.Second
