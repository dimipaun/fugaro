package cli

import (
	"fmt"
	"io"
)

// Reach is allow_repos now: the lists below are read by nothing, and the
// converge's tail (migrateRouting) takes them out of the file after the
// publish has derived the node's reach from them.
const credentialListsRemovedLine = "removed %d credential lists: every account, provider and chain source serves every admitted repository\n"

func reportStrippedLists(w io.Writer, n int) {
	if n > 0 {
		fmt.Fprintf(w, credentialListsRemovedLine, n)
	}
}
