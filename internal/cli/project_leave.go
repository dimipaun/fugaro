package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/mailbox/keychain"
	"github.com/dimipaun/fugaro/internal/personsession"
)

// newProjectLeaveCmd is `fugaro project leave`: the undo of a join or a sign-in, on
// this machine only. It ends the session it finds and never asks for one.
func newProjectLeaveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "leave NAME",
		Short: "Undo a join or a sign-in on this machine",
		Long: "Forget project NAME, joined with fugaro project join or signed in to with\n" +
			"fugaro login: the sign-in, the config it wrote, which is kept as a backup, the\n" +
			"join, the default project if it is this one, its caches and its entry among the\n" +
			"projects this machine sends your Google login to. Your role and stored token stay\n" +
			"in the project. A project set up here is refused.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			name := args[0]
			if m := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())); m != "" {
				return userErr("refusing to leave a project in an agent's session (%s is set); run it in your own terminal", m)
			}
			path, err := localcfg.ProjectPath(os.Getenv, name)
			if err != nil {
				return userErr("%w", err)
			}
			// A config `fugaro login` did not write means the project is set up here:
			// anything in its place counts, readable or not.
			signedIn := ""
			if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
				if signedIn = loginConfigOf(name); signedIn == "" {
					return userErr("refusing to leave %s: it is set up here, and leave only undoes a join or a sign-in: %s", name, path)
				}
			}
			joined, bad, err := localcfg.ReadJoined(os.Getenv)
			if err == nil {
				err = bad[name]
			}
			if err != nil {
				return userErr("%w", err)
			}
			out := cmd.OutOrStdout()
			gcp, ok := joined[name]
			if signedIn != "" {
				gcp, ok = signedIn, true
			}
			// A leave that stopped after the config went left the sign-in's records.
			if err := localcfg.ForgetGoneLogins(os.Getenv); err != nil {
				return userErr("%w", err)
			}
			if !ok {
				fmt.Fprintf(out, "%s is not joined here\n", name)
				return nil
			}
			if err := leaveSession(ctx, cmd, name, gcp); err != nil {
				return err
			}
			// Before ForgetJoin: the join, which names gcp for a retry,
			// goes last.
			if err := forgetTrust(name, gcp, joined); err != nil {
				return userErr("%w", err)
			}
			if err := localcfg.ForgetJoin(os.Getenv, name); err != nil {
				return userErr("%w", err)
			}
			if signedIn != "" {
				if err := removeLoginConfig(path, gcp); err != nil {
					return userErr("removing %s's config: %w", name, err)
				}
			}
			fmt.Fprintf(out, "left %s on this machine; your role and stored token stay in the project\n", name)
			return nil
		},
	}
}

// loginConfigOf is the GCP project of name's config where `fugaro login` wrote it, ""
// otherwise. One with the installation's people is an admin's since an update.
func loginConfigOf(name string) string {
	lc, _, err := localcfg.LoadProject(os.Getenv, name)
	if err != nil || len(lc.Terraform.Operators)+len(lc.Terraform.Admins) > 0 {
		return ""
	}
	if wrote, err := localcfg.LoginWritten(os.Getenv, lc.GCPProject); err != nil || !wrote {
		return ""
	}
	return lc.GCPProject
}

// leaveSession signs this computer out of gcp, if it ever signed in. A keychain that
// cannot be used stops no leave.
func leaveSession(ctx context.Context, cmd *cobra.Command, name, gcp string) error {
	if !signedInHere(gcp) {
		return nil
	}
	had, told, err := personsession.Logout(ctx, gcp)
	if errors.Is(err, keychain.ErrBackend) {
		fmt.Fprintf(cmd.ErrOrStderr(), "%s's sign-in could not be cleared from the keychain: %s\n", name, oneLine(err.Error()))
		fmt.Fprintf(cmd.ErrOrStderr(), "the session may remain: to end it, unlock the keychain and delete its item %s\n", personsession.SessionItem(gcp))
		return nil
	}
	if err != nil {
		return remote(fmt.Errorf("signing out of %s: %w", name, err))
	}
	if told != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "signed out on this computer, but %s was not told: %s\n", name, oneLine(told.Error()))
	} else if had {
		fmt.Fprintf(cmd.OutOrStdout(), "signed out of %s\n", name)
	}
	return nil
}

// removeLoginConfig takes away both halves of a config, keeping a backup: the
// person may have changed it since.
func removeLoginConfig(path, gcp string) error {
	if _, err := backupConfigFile(path, time.Now()); err != nil {
		return err
	}
	for _, p := range []string{localcfg.LocalHalfPath(path), path} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return localcfg.ForgetLoginWritten(os.Getenv, gcp)
}

// forgetTrust drops the record that sends a login to gcp, unless a project
// other than name, joined or set up here, is that GCP project.
func forgetTrust(name, gcp string, joined map[string]string) error {
	for other, g := range joined {
		if other != name && g == gcp {
			return nil
		}
	}
	names, err := localcfg.Projects(os.Getenv)
	if err != nil {
		return err
	}
	for _, other := range names {
		if other == name {
			continue
		}
		// A config that does not load names no GCP project to any command.
		if c, _, err := localcfg.LoadProject(os.Getenv, other); err == nil && c.GCPProject == gcp {
			return nil
		}
	}
	return localcfg.ForgetTokenProject(os.Getenv, gcp)
}
