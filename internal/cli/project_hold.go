package cli

import (
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

type projectHoldOptions struct {
	cloud  cloudOptions
	repo   string
	reason string
	length time.Duration
	lift   bool
}

func newProjectHoldCmd() *cobra.Command {
	var o projectHoldOptions
	cmd := &cobra.Command{
		Use:   "hold [--repo [owner/name]] [--reason TEXT] [--for 2h] | --lift [--repo [owner/name]]",
		Short: "Stop new runs from starting; runs in progress finish (budget admins)",
		Long: "Put a hold on new runs, of the project or of one repository (--repo\n" +
			"[owner/name]; with no value, this checkout's). Runs in progress finish. It\n" +
			"lasts until --lift, or for --for. Holding again replaces the reason and the\n" +
			"end.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// A hold comes before an upgrade, so before the config's new key names.
			defer config.ReadOldNames()()
			return runProjectHold(cmd, &o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.repo, "repo", "", "one repository, given as owner/name or a path inside its checkout (no value: this checkout's origin)")
	f.StringVar(&o.reason, "reason", "", "why (recorded, shown to whoever is refused)")
	f.DurationVar(&o.length, "for", 0, "how long, such as 2h (default: until lifted)")
	f.BoolVar(&o.lift, "lift", false, "let new runs start again")
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

// holdLiftCommand is the command that lifts the hold of repo, or the project's
// when repo is empty.
func holdLiftCommand(repo string) string {
	c := "fugaro project hold --lift"
	if repo != "" {
		c += " --repo " + repo
	}
	return c
}

// holdWriteErr is budgetKillWriteErr in a hold's words.
func holdWriteErr(lc *localcfg.Config, err error) error {
	var ke *budget.KillError
	switch {
	case errors.As(err, &ke):
		if ke.Write && errors.Is(err, rtdb.ErrPermission) {
			return userErr("only a GCP owner, editor or budget admin of project %s may set or lift a hold", lc.Name)
		}
		return dbErr(lc, err, ke.Write)
	case errors.Is(err, budget.ErrKillContention):
		return remote(fmt.Errorf("the hold kept changing under the write (%d attempts); run it again", setAttempts))
	}
	return err
}

func runProjectHold(cmd *cobra.Command, o *projectHoldOptions) error {
	ctx := cmd.Context()
	flags := cmd.Flags()
	switch {
	case o.lift && (flags.Changed("reason") || flags.Changed("for")):
		return userErr("--lift takes no --reason and no --for")
	case flags.Changed("for") && o.length <= 0:
		return userErr("--for must be above zero")
	case o.reason == updateHoldReason:
		return userErr("the reason %q is an update's own, which the next update lifts; give another --reason", updateHoldReason)
	case utf8.RuneCountInString(o.reason) > maxKillReason:
		return userErr("--reason is %d characters; keep it to %d", utf8.RuneCountInString(o.reason), maxKillReason)
	}
	lc, db, err := openBudget(ctx, o.cloud)
	if err != nil {
		return err
	}
	rep, sink := reporterFor(cmd, "project-hold", nil)
	if sink != nil {
		defer func() { _ = sink.Close() }()
	}
	defer rep.Summary()
	declined := "nothing was held"
	if o.lift {
		declined = "nothing was lifted"
	}
	if err := requireOwnBudgetDB(ctx, lc, db, declined); err != nil {
		return err
	}
	me, err := lc.Me(ctx)
	if err != nil {
		return userErr("%v", err)
	}
	path, what, repo := budget.PathHoldGlobal, "project "+lc.Name, ""
	if flags.Changed("repo") {
		if repo, err = namedRepo(ctx, o.cloud, o.repo); err != nil {
			return err
		}
		slug, err := repoSlugOf(ctx, lc, repo)
		if err != nil {
			return err
		}
		path, what = budget.PathHoldRepo(slug), "repository "+repo
		doing := "holding this repository's new runs"
		if o.lift {
			doing = "lifting this repository's hold"
		}
		if err := accessGateRepo(ctx, lc, db, repo, declined, doing); err != nil {
			return err
		}
	} else {
		doing := "holding the project's new runs"
		if o.lift {
			doing = "lifting the project's hold"
		}
		if err := accessGateProject(ctx, lc, db, declined, doing); err != nil {
			return err
		}
	}
	now := budgetNow()
	if o.lift {
		_, lifted, err := budget.LiftHold(ctx, db, path, me, now)
		if err != nil {
			return holdWriteErr(lc, err)
		}
		if lifted {
			rep.Step(what).Done(fmt.Sprintf("new runs can start (hold lifted by %s)", budget.Hold{By: me}.Setter()))
		}
		h, err := budget.ReadGlobalHold(ctx, db)
		if err != nil {
			return dbErr(lc, err, false)
		}
		held := h.Global != nil && h.Global.InForce(now)
		// A value written by hand above the hold's nodes reads as a hold that no
		// lift reaches; it has no time, as every real hold does.
		if held && h.Global.At == 0 {
			return userErr("still on hold: the database value at config/hold cannot be read; delete it in the Firebase console")
		}
		if !lifted {
			rep.Step(what).Skipped("is not on hold; nothing changed")
		}
		if held && repo != "" {
			fmt.Fprintf(sayThrough(rep, cmd.OutOrStdout()), "the project is still on hold: %s\n", holdLiftCommand(""))
		}
		return nil
	}
	h := budget.Hold{On: true, By: me, At: now.UnixMilli(), Reason: o.reason}
	end := "until lifted"
	if o.length > 0 {
		h.Until = now.Add(o.length).UnixMilli()
		end = "until " + budget.Clock(h.Until, now)
	}
	if _, err := budget.SetHold(ctx, db, path, h); err != nil {
		return holdWriteErr(lc, err)
	}
	rep.Step(what).Done(fmt.Sprintf("new runs are on hold (by %s, %s); runs in progress finish", h.Setter(), end))
	fmt.Fprintf(sayThrough(rep, cmd.OutOrStdout()), "lift it: %s\n", holdLiftCommand(repo))
	return nil
}
