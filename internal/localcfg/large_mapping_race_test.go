//go:build race

package localcfg

import "time"

// The race detector slows a linear read of the large mapping about 15x (0.3s to 4-16s on CI).
const largeMappingBound = 30 * time.Second
