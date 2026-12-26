package cli

import (
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/spf13/cobra"
)

// personalPoolEdit runs the refusals of one edit of the caller's own pools, makes
// the call and prints the result (docs/pool-management/contract-personal-edit.md).
// This body is the stub the commands are built against until the call is wired.
func personalPoolEdit(_ *cobra.Command, _ credsvc.PersonalPoolEditRequest) error {
	return userErr("editing your own pool is not built yet: nothing was written")
}
