package cli

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/spf13/cobra"
	billing "google.golang.org/api/cloudbilling/v1"
	crm "google.golang.org/api/cloudresourcemanager/v1"
	iam "google.golang.org/api/iam/v1"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/preflight"
	"github.com/dimipaun/fugaro/internal/versionstamp"
)

// doctorShared is what several checks read from the same list, read once.
type doctorShared struct {
	projSM      *gcp.Secrets
	projSecrets []gcp.SecretInfo
	projOK      bool
	// workflowSecrets are the fugaro_p_<name> containers, each labelled with its
	// logical name as projSecrets are; workflowOK is whether they were listed.
	workflowSecrets []gcp.SecretInfo
	workflowOK      bool
	repoSecrets     []secretEntry
}

type doctorStage struct {
	id, group string
	run       func(context.Context) doctorStageOut
}

type doctorStageOut struct {
	checks []doctorCheck
	notes  []config.Problem
}

var doctorStageTimeout = 20 * time.Second

const doctorParallel = 8

// doctorBudget is how long one read may take: the stage timeout, or what the
// caller's deadline leaves less the second doctor needs to print.
func doctorBudget(ctx context.Context) time.Duration {
	d := doctorStageTimeout
	if dl, ok := ctx.Deadline(); ok {
		if r := time.Until(dl) - time.Second; r < d {
			d = r
		}
	}
	return d
}

// boundedCall runs fn on its own goroutine and gives up on it at the budget:
// a cloud client that ignores its context must not hang the command. The
// channel holds the one answer, so an abandoned call leaks nothing but itself.
func boundedCall[T any](ctx context.Context, fn func(context.Context) T) (T, bool) {
	cctx, cancel := context.WithTimeout(ctx, doctorBudget(ctx))
	defer cancel()
	ch := make(chan T, 1)
	go func() { ch <- fn(cctx) }()
	select {
	case v := <-ch:
		return v, true
	case <-cctx.Done():
		select {
		case v := <-ch:
			return v, true
		default:
			var zero T
			return zero, false
		}
	}
}

// runDoctorPhases reads the shared lists first, then runs the stages at most
// doctorParallel at once. The outputs are in the stages' order, whatever order
// they finish in.
func runDoctorPhases(ctx context.Context, readShared func(context.Context) doctorShared, stages func(doctorShared) []doctorStage, prog *doctorProgress) ([]doctorStageOut, doctorShared) {
	sh, _ := boundedCall(ctx, readShared)
	ss := stages(sh)
	groups := make([]string, len(ss))
	for i, s := range ss {
		groups[i] = s.group
	}
	prog.begin(groups)
	outs := make([]doctorStageOut, len(ss))
	sem := make(chan struct{}, doctorParallel)
	var wg sync.WaitGroup
	for i, s := range ss {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			out, ok := boundedCall(ctx, s.run)
			if !ok {
				out = doctorStageOut{checks: []doctorCheck{{ID: "timeout-" + s.id, Skipped: true, Severity: "info", unread: true,
					Problem: s.group + ": a check timed out"}}}
			}
			outs[i] = out
			prog.finish(i)
		}()
	}
	wg.Wait()
	prog.clear()
	return outs, sh
}

type doctorStageInputs struct {
	lc                                     *localcfg.Config
	sel                                    localcfg.Selection
	crmSvc                                 *crm.Service
	billingSvc                             *billing.APIService
	iamSvc                                 *iam.Service
	shared                                 doctorShared
	co                                     *localcfg.Checkout
	fyCheck                                *doctorCheck
	fy                                     *doctorFugaroYAML
	rf                                     *resolvedFile
	requiredStamp                          versionstamp.Result
	checkApp, checkBitbucketToken, offline bool
	sameProjectFirebase                    bool
}

// doctorStages lists the independent checks in the order the screen prints
// them. Each reads only what the inputs hold and returns its own checks, so
// they can run side by side.
func doctorStages(cmd *cobra.Command, in doctorStageInputs) []doctorStage {
	lc, sel, crmSvc, sh := in.lc, in.sel, in.crmSvc, in.shared
	checks := func(id, group string, f func(ctx context.Context) []doctorCheck) doctorStage {
		return doctorStage{id: id, group: group, run: func(ctx context.Context) doctorStageOut {
			return doctorStageOut{checks: f(ctx)}
		}}
	}
	one := func(c *doctorCheck) []doctorCheck {
		if c == nil {
			return nil
		}
		return []doctorCheck{*c}
	}
	s := []doctorStage{
		checks("billing", "Installation", func(ctx context.Context) []doctorCheck {
			var out []doctorCheck
			for _, c := range preflight.Billing(ctx, in.billingSvc, lc.GCPProject) {
				out = append(out, fromPreflight(c))
			}
			return out
		}),
		checks("iam-policy", "Installation", func(ctx context.Context) []doctorCheck {
			var out []doctorCheck
			for _, c := range preflight.IAMPolicy(ctx, crmSvc, lc.GCPProject, in.sameProjectFirebase) {
				out = append(out, fromPreflight(c))
			}
			return out
		}),
		checks("runs-bucket", "Installation", func(ctx context.Context) []doctorCheck {
			return append(doctorRunsBucketIAM(ctx, lc, crmSvc), one(doctorManagedAudit(ctx, lc, crmSvc))...)
		}),
		checks("launcher", "Credentials", func(ctx context.Context) []doctorCheck { return doctorLaunchRoute(ctx, lc) }),
		checks("repo-jobs", "Jobs & images", func(context.Context) []doctorCheck { return doctorRepoBoundJobs(sel, lc) }),
		checks("image-env", "Jobs & images", func(ctx context.Context) []doctorCheck { return doctorImageEnvChecks(ctx, lc) }),
		checks("job-mounts", "Jobs & images", func(ctx context.Context) []doctorCheck { return doctorJobMountChecks(ctx, lc) }),
		checks("orphan-accounts", "Credentials", func(ctx context.Context) []doctorCheck { return doctorOrphanProjectAccounts(ctx, lc) }),
		checks("creds-service", "Credentials", func(ctx context.Context) []doctorCheck { return doctorCredentialsServiceDeployed(ctx, lc) }),
		checks("batch", "Jobs & images", func(ctx context.Context) []doctorCheck { return doctorBatchChecks(ctx, sel, lc, crmSvc) }),
		checks("policy", "Installation", func(ctx context.Context) []doctorCheck {
			// A retired profile allow_repos is read off the file: the struct drops it.
			localSrc, _ := localcfg.ReadConfigFile(sel.Path)
			return doctorPolicyChecks(ctx, lc, retiredJobShapeAllowRepos(localSrc), doctorRoutingLayerOf(ctx, in.rf))
		}),
		checks("orchestrator-state", "Orchestrator", func(ctx context.Context) []doctorCheck {
			out := doctorOrchestratorBreaker(ctx, lc)
			out = append(out, doctorBudgetStopsChecks(ctx, sel, lc)...)
			return append(out, doctorPauseChecks(ctx, lc)...)
		}),
		checks(holdCheckID, "Installation", func(ctx context.Context) []doctorCheck { return doctorHoldChecks(ctx, lc) }),
		checks("repo-notices", "This repository", func(ctx context.Context) []doctorCheck {
			// One read of every enrolled repository answers both.
			views, _ := enrolledRepos(theUpdateLeavesTheRemoval(ctx), enrolledIn{LC: lc, ExtraPaths: repoNoticeExtra, PublishedLayer: true})
			out := doctorRepoNoticeChecks(views)
			return append(out, doctorConfigVersionChecks(views, in.requiredStamp)...)
		}),
		checks("pools", "Credentials", func(ctx context.Context) []doctorCheck { return doctorLegacyOpenPoolChecks(ctx, lc) }),
		checks("routing", "Credentials", func(ctx context.Context) []doctorCheck {
			return doctorRoutingTableChecks(ctx, cmd, lc, in.checkBitbucketToken)
		}),
		checks("workspace", "Installation", func(ctx context.Context) []doctorCheck { return doctorWorkspaceChecks(ctx, lc) }),
		checks("firebase-people", "Installation", func(ctx context.Context) []doctorCheck { return doctorFirebasePeople(ctx, lc, crmSvc) }),
		checks("run-index", "Installation", func(ctx context.Context) []doctorCheck { return doctorRunIndexChecks(ctx, lc) }),
	}
	if in.iamSvc != nil {
		s = append(s, checks("token-signers", "Security", func(ctx context.Context) []doctorCheck {
			return doctorTokenSigners(ctx, lc, crmSvc, in.iamSvc)
		}))
	}
	if in.checkApp {
		s = append(s, checks("github-apps", "Credentials", func(ctx context.Context) []doctorCheck { return doctorGitHubApps(ctx, lc) }))
	}
	s = append(s,
		checks("images", "Jobs & images", func(ctx context.Context) []doctorCheck {
			out := []doctorCheck{doctorBaseImage(lc), doctorCosign(lc)}
			out = append(out, one(doctorSharedImageCap(ctx, lc))...)
			return append(out, doctorSharedImageDigests(ctx, lc)...)
		}),
		checks("orchestrator-unit", "Orchestrator", func(ctx context.Context) []doctorCheck {
			return append([]doctorCheck{doctorOrchestratorUnit(ctx)}, doctorOrchestratorIdentity(ctx, lc, crmSvc)...)
		}),
		checks("secrets", "Credentials", func(ctx context.Context) []doctorCheck {
			out := doctorProjectSecretAccessorChecks(ctx, lc, sh.projSM, sh.projSecrets)
			out = append(out, doctorSecretManagerChecks(ctx, lc, sh.projSM, crmSvc)...)
			out = append(out, doctorSecretRotationAge(ctx, lc, sh.projSecrets, sh.projOK, sh.repoSecrets, doctorManagedSecrets(ctx, lc))...)
			// The typed Bitbucket tokens' own dates are this machine's file: no credential read.
			out = append(out, doctorBitbucketTokenExpiry(lc)...)
			if in.checkBitbucketToken {
				out = append(out, doctorBundleChecks(ctx, lc)...)
			}
			// Read by default, outside an agent session, a run and http2debug: readCredentialsBundle refuses those itself.
			return append(out, doctorAccountBundleChecks(ctx, lc, sh.projSecrets, sh.projOK)...)
		}),
	)
	if in.co != nil {
		s = append(s, doctorStage{id: "checkout", group: "This repository", run: func(ctx context.Context) doctorStageOut {
			return doctorCheckoutStage(ctx, in)
		}})
	}
	return s
}

// doctorCheckoutStage is everything doctor asks about this checkout.
func doctorCheckoutStage(ctx context.Context, in doctorStageInputs) doctorStageOut {
	lc, co, rf, sh := in.lc, in.co, in.rf, in.shared
	var out doctorStageOut
	add := func(c ...doctorCheck) { out.checks = append(out.checks, c...) }
	if c := doctorReviewsCheck(co.Root, budgetNow()); c != nil {
		add(*c)
	}
	add(doctorSecurityChecks(ctx, co.Root)...)
	if in.fyCheck != nil {
		add(*in.fyCheck)
		if in.fy.Valid && rf != nil {
			add(doctorLayerChecks(ctx, lc, co.Root, *rf)...)
		}
	}
	if repo, err := originRepo(ctx); err == nil {
		if c := claudeAccountsStoredCheck(lc, repo, sh.repoSecrets, sh.projSecrets, sh.projOK); c != nil {
			add(*c)
		}
		// The per-repository project-secret checks need the resolved fugaro.yaml:
		// an invalid one already failed its own check.
		if rf != nil && rf.Cfg != nil {
			if facts, ok := doctorRepoSecretsOf(lc, rf, repo); ok {
				stored, storedOK := slices.Concat(sh.projSecrets, sh.workflowSecrets), sh.projOK && sh.workflowOK
				add(doctorProjectSecretStoredChecks(ctx, lc, facts, sh.repoSecrets, stored, storedOK)...)
				add(doctorSecretScopeChecks(facts, sh.repoSecrets, stored, storedOK)...)
				add(doctorBitbucketDirect(ctx, lc, repo, rf.Cfg.Git.Provider)...)
			}
		}
		add(doctorVisionChecks(ctx, co.Root, lc, rf, repo)...)
	} else if len(lc.ClaudeAccounts) > 0 {
		// Without an origin remote it is impossible to tell which named accounts
		// apply here; silence would fail open.
		add(doctorCheck{ID: "claude-accounts-stored", Severity: "warning",
			Problem: "could not determine this checkout's repository (no origin remote), so whether its named Claude account(s) have a stored token could not be checked",
			Fix:     "run doctor from a checkout with a parseable owner/name origin remote, or check by hand: " + selfCommand() + " secrets ls --repo OWNER/NAME"})
	}
	if rf != nil && rf.Cfg != nil {
		out.notes = append(out.notes, resolutionNotes(rf.Res)...)
		out.notes = append(out.notes, recipesCleanupNotes(ctx, co.Root, rf.Cfg, lc, in.offline)...)
	}
	return out
}
