package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/report"
)

// secretsSetTogether is `secrets set` with several names (#7528): every value is
// read and checked first, then all are stored back to back, so a login's two
// halves differ for a second or two rather than for as long as typing takes.
//
// Workflow secrets only: they are all stored one way, so what refuses one name
// is known for every name before a value is asked for.
func secretsSetTogether(cmd *cobra.Command, o secretsOptions, names []string) error {
	if err := refuseTogetherFlags(cmd); err != nil {
		return err
	}
	ctx := withOneIntakeSignIn(cmd.Context())
	env, err := openCloud(ctx, o.cloud)
	if err != nil {
		return err
	}
	defer env.Close()
	repo := ""
	if !o.projectWide {
		if repo, err = checkoutRepoOrEmpty(ctx); err != nil {
			return err
		}
	}
	for i, name := range names {
		// The word is not quoted: a value typed in a name's place must not be echoed.
		if len(env.lc.WorkflowSecrets[name].AllowDataTo) == 0 {
			return userErr("name %d is not in workflow_secrets with a repository; pass values on stdin, never as an argument", i+1)
		}
		if slices.Contains(names[:i], name) {
			return userErr("name %d is given twice; nothing was stored", i+1)
		}
		// As with one name, a checkout the entry leaves out does not write the copy others read.
		if repo != "" && !projectScopeName(env.lc, name, repo) {
			return userErr("name %d is not shared with this checkout's repository; add --project-wide to store it for the others", i+1)
		}
	}
	if err := accessGateProject(ctx, env.lc, nil, "nothing was written", "storing the project's copy of a secret"); err != nil {
		return err
	}
	if err := secretsIntakeRefusal(os.Getenv, "stored"); err != nil {
		return err
	}
	serviceURL, err := secretsIntakeServiceURL(ctx, o.cloud, "stored")
	if err != nil {
		return err
	}
	run := stepRunFor(cmd, "secrets-set", cmd.OutOrStdout())
	defer run.close()
	for _, name := range names {
		noteRepoCopies(cmd, env, name)
	}
	values, err := readValuesTogether(run, cmd, names)
	defer func() {
		for _, v := range values {
			clear(v)
		}
	}()
	if err != nil {
		return err
	}

	type storedSecret struct {
		Secret  string `json:"secret"`
		Version string `json:"version"`
	}
	stored := []storedSecret{}
	var failed error
	for i, name := range names {
		_, failed = secretsStoreStep(run, name, func(*report.Step) (string, string, error) {
			a, err := storeWorkflowSecret(ctx, serviceURL, name, values[i])
			if err == nil {
				stored = append(stored, storedSecret{a.ID, a.Version})
			}
			return a.ID, a.Version, err
		})
		if failed != nil {
			break
		}
	}
	n := len(stored)
	if n > 0 {
		intakeWriteWaitsForService(cmd, env.lc)
	}
	for i, s := range stored {
		noteWorkflowSecretStored(cmd, env, names[i], s.Secret)
	}
	if o.asJSON {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		// A failed store is what the person has to act on, so it is the error told.
		if err := enc.Encode(map[string]any{"project": env.lc.Name, "secrets": stored}); err != nil && failed == nil {
			return err
		}
	}
	if failed == nil {
		return nil
	}
	did := "none"
	if n > 0 {
		did = strings.Join(names[:n], ", ")
	}
	left := "failed: " + names[n]
	if errors.As(failed, new(*intakeUnconfirmed)) {
		left = "no answer, so maybe stored: " + names[n]
	}
	if n+1 < len(names) {
		left += "; not tried: " + strings.Join(names[n+1:], ", ")
	}
	// The cause is on the failed step's own line, just above.
	return &ExitError{Code: ExitCode(failed), Err: fmt.Errorf("stored: %s; %s; run the same command again", did, left)}
}

// togetherFlags are the command's own flags that several names take, beside the
// ones that select the project (addCloudFlags). Any other is refused, so a flag
// added to the command later is never ignored in silence.
var togetherFlags = []string{"project-wide", "json"}

func refuseTogetherFlags(cmd *cobra.Command) error {
	taken := &cobra.Command{}
	addCloudFlags(taken, &cloudOptions{})
	var err error
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if err == nil && cmd.InheritedFlags().Lookup(f.Name) == nil && taken.Flags().Lookup(f.Name) == nil && !slices.Contains(togetherFlags, f.Name) {
			err = userErr("--%s takes one NAME at most; nothing was stored", f.Name)
		}
	})
	return err
}

// readValuesTogether reads one value per name: a hidden prompt each at a
// terminal, otherwise one line of stdin each, in the order of names.
func readValuesTogether(run *stepRun, cmd *cobra.Command, names []string) ([][]byte, error) {
	var values [][]byte
	if in := cmd.InOrStdin(); stdinIsTerminal(in) {
		for _, name := range names {
			v, err := readStoreValue(run, cmd, name)
			if err != nil {
				return values, err
			}
			values = append(values, v)
		}
		return values, nil
	}
	// Room for every value at its largest, its line's "\r\n", and one byte more.
	raw, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), int64(len(names)*(maxSecretBytes+2)+1)))
	if err != nil {
		return nil, userErr("reading the values from stdin: %v", err)
	}
	run.hold(raw)
	if len(raw) > 0 {
		values = bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
	}
	// Before the count: a value past the limit is cut short by the read, and its
	// lines are then no count of anything.
	for i, v := range values[:min(len(values), len(names))] {
		if len(bytes.TrimSuffix(v, []byte("\r"))) > maxSecretBytes {
			return values, userErr("%s: %w", pluginwire.Printable(names[i]), validateSecret(v, false))
		}
	}
	if len(values) != len(names) {
		lines := "lines"
		if len(values) == 1 {
			lines = "line"
		}
		return values, userErr("stdin has %d %s for %d names: give one value per line, in order; nothing was stored", len(values), lines, len(names))
	}
	for i, v := range values {
		values[i] = bytes.TrimSuffix(v, []byte("\r"))
		run.hold(values[i])
		if err := validateSecret(values[i], false); err != nil {
			return values, userErr("%s: %w", pluginwire.Printable(names[i]), err)
		}
	}
	return values, nil
}
