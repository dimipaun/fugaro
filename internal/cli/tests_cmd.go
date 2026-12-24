package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/testreg"
)

// maxSelectionFile is far past any suite's list of paths; a longer file is
// refused, since a cut one would silently drop tests.
const maxSelectionFile = 8 << 20

func newTestsCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "tests", Short: "Work with a run's test selection"}
	cmd.AddCommand(newTestsFilterCmd(), newTestsReportCmd())
	return cmd
}

func newTestsFilterCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "filter [file]",
		Short: "Print the go test package and -run lines for selected test files",
		Long: "Read a list of selected test files, one path per line, relative to the\n" +
			"current directory, and print one `<package> -run '<regex>'` line to pass to\n" +
			"`go test`. A long list takes several lines; none widens to a whole package.\n\n" +
			"The file is the argument, else the one FUGARO_TEST_SELECTION names. An empty\n" +
			"selection prints nothing and exits 0, so run `go test` once per line.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := os.Getenv("FUGARO_TEST_SELECTION")
			if len(args) > 0 {
				name = args[0]
			}
			if name == "" {
				return errors.New("no selection file: pass one or set FUGARO_TEST_SELECTION")
			}
			f, err := os.Open(name)
			if err != nil {
				return err
			}
			defer f.Close()
			data, err := io.ReadAll(io.LimitReader(f, maxSelectionFile+1))
			if err != nil {
				return err
			}
			if len(data) > maxSelectionFile {
				return fmt.Errorf("%s is over %d MiB: not a selection file", name, maxSelectionFile>>20)
			}
			var files []string
			for line := range strings.Lines(string(data)) {
				if line = strings.TrimRight(line, "\r\n"); line != "" {
					files = append(files, line)
				}
			}
			lines, skipped, err := testreg.Filter(".", files)
			if err != nil {
				return err
			}
			for _, line := range lines {
				fmt.Fprintln(cmd.OutOrStdout(), line)
			}
			switch {
			case len(lines) == 0 && skipped == 0:
				fmt.Fprintln(cmd.ErrOrStderr(), "no tests selected")
			case len(lines) == 0:
				fmt.Fprintf(cmd.ErrOrStderr(), "no tests selected: none of the %d selected files has a Go test here\n", skipped)
			case skipped > 0:
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: skipped %d selected files with no Go test here\n", skipped)
			}
			return nil
		},
	}
}
