package cli

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/task"
)

// The GitHub App pre-check (live Check 27): a run or an image build fails
// only when it first asks GitHub for a token, long after init, if the App is
// not installed on the repository or the installation lacks a permission
// Fugaro's tokens ask for. The credentials service signs as the App and
// answers a verdict (internal/credsvc/personcheck.go, D3902): this machine
// reads and holds no key, and what comes back holds no value.
// Without the flag, the check is "not made", never "fine".

// githubAPIURL is the GitHub REST root the pre-check asks; tests replace it.
// The launch's own read of a ref's fugaro.yaml asks it too, for the same
// reason: it is the root the installation's token is spent at, and nothing on
// that path reads a host out of the environment (project_job.go).
var githubAPIURL = github.DefaultBaseURL

// githubAPIClient is the HTTP client of the pre-check and of that read (nil:
// the default one, with a timeout). Tests replace it — including the launch's
// read, which is given it so that one fixture can stand for the forge and the
// credentials service at once.
var githubAPIClient *http.Client

// readSecretValue reads one secret's value with the person's own credentials:
// the Bitbucket access token a catalog build opens its provider with
// (catalogProviderEnv). One read, so the two cannot come to differ about which
// project's Secret Manager they reach or how they fail; each caller decides
// what it may do with the bytes. Tests replace it.
var readSecretValue = func(ctx context.Context, lc *localcfg.Config, secretID string) ([]byte, error) {
	sm, err := gcp.NewSecrets(ctx, gcpOptions(lc))
	if err != nil {
		return nil, err
	}
	return sm.Access(ctx, secretID)
}

// checkGitHubAppFlag is the flag that allows the key's Secret Manager read.
const checkGitHubAppFlag = "--check-github-app"

// refuseAppKeyReadInAgent refuses an App check under a coding agent's
// environment before anything is asked; who is the flag that allows it.
func refuseAppKeyReadInAgent(getenv func(string) string, who string) error {
	if agentMarker(getenv, processTerminal()) != "" {
		return userErr("%s asks the credentials service as you, so it is refused in a coding agent's session: run it in your own terminal window", who)
	}
	return nil
}

// refuseKeyReadInAgent is that refusal for any value a command may read behind
// its own flag or as part of what it does: flag names the flag or command that
// would allow it and what names the value, so a command refuses with its own
// name rather than borrowing one the operator cannot pass here. It is also the
// way the credentials service's bundle is refused (doctor_brokering.go), which
// is not the App's key.
func refuseKeyReadInAgent(getenv func(string) string, flag, what string) error {
	return refuseKeyReadAt(getenv, processTerminal(), flag, what)
}

// refuseKeyReadAt is refuseKeyReadInAgent with the terminal fact passed in
// rather than read from the process: a caller that holds its own command's
// stdin -- the catalog build, where the confirmation was typed -- already
// asked whether a person is at it, and asking the process again could answer
// differently (a command's stdin is not always the process's). The marker is
// the same predicate either way (agentenv.Session), so an IDE terminal is
// refused here exactly as it is everywhere else.
func refuseKeyReadAt(getenv func(string) string, terminal bool, flag, what string) error {
	if agentMarker(getenv, terminal) != "" {
		return userErr("%s reads %s with your own credentials, so it is refused in a coding agent's session (the value must never reach an agent's process): run it in your own terminal window", flag, what)
	}
	return nil
}

// appVerdict is how the check ended.
type appVerdict int

const (
	appFine    appVerdict = iota // installed, with every permission Fugaro asks for
	appFailed                    // installed wrongly: Problem and Fix say how
	appUnknown                   // not checked: Problem says why; nothing is claimed about the App
)

// appCheck is the pre-check's result.
type appCheck struct {
	Verdict appVerdict
	// Problem is one line: what is wrong, or why the check was not made. Fix is
	// the one-line remedy (empty when there is none to give).
	Problem, Fix string
	// Warnings are about an App that works but holds more than Fugaro should
	// have (Workflows: Write above all).
	Warnings []string
	// Optional is a permission not granted that only an opt-in feature needs,
	// and OptionalFix how to grant it. It is never a warning.
	Optional, OptionalFix string
	// Landing and LandingFix are the same for the permissions landing needs, and
	// LandingGaps the permissions themselves.
	Landing, LandingFix string
	LandingGaps         []string
}

// appPersonCheck is the check route's client for lc's credentials service, a
// seam so a test stands a service in for it.
var appPersonCheck = func(lc *localcfg.Config) (*creds.ServicePersonCheck, error) {
	url := configuredCredentialsServiceURL(lc)
	if url == "" {
		return nil, userErr("this project has no credentials service: run `%s update`", selfCommand())
	}
	identity, _ := personMintTokens(func(ctx context.Context) (personMint, error) {
		return serviceReadIdentity(ctx, url, "checking the GitHub App")
	})
	return &creds.ServicePersonCheck{URL: url, HTTP: doctorClient(), IDToken: identity}, nil
}

// personCheckLine is err as one line without the client's package prefix.
func personCheckLine(err error) string {
	return oneLineCLI(strings.TrimPrefix(err.Error(), creds.ErrPersonCheck.Error()+": "))
}

// checkGitHubApp asks the credentials service whether the App appID is
// installed on repo (owner/name) with the permissions Fugaro's tokens ask for.
func checkGitHubApp(ctx context.Context, lc *localcfg.Config, repo, appID string) appCheck {
	_, _, ok := gitprov.SplitRepo(repo)
	if _, cerr := task.CanonicalRepo(repo); !ok || cerr != nil || appID == "" {
		return appCheck{Verdict: appUnknown, Problem: "the GitHub App's installation was not checked: no App ID or repository to check it for"}
	}
	notChecked := func(why string) appCheck {
		return appCheck{Verdict: appUnknown, Problem: "the GitHub App's installation on " + repo + " was not checked: " + why + "; run `" + selfCommand() + " doctor " + checkGitHubAppFlag + "`"}
	}
	pc, err := appPersonCheck(lc)
	if err != nil {
		return notChecked(oneLineCLI(err.Error()))
	}
	in, err := pc.Installation(ctx, appID, repo)
	if err != nil {
		return notChecked(personCheckLine(err))
	}
	if !in.Installed {
		fix := in.Fix
		if fix == "" {
			fix = "store the right App's .pem: " + selfCommand() + " creds set " + config.GitHubAppKeySecret + " < PATH-TO-THE-PEM-FILE"
		}
		return appCheck{Verdict: appFailed, Problem: in.Problem, Fix: fix}
	}
	res := appCheck{Verdict: appFine}
	for _, f := range in.Forbidden {
		res.Warnings = append(res.Warnings, fmt.Sprintf("the GitHub App %s holds %s on %s: Fugaro must never have it (a run could rewrite the repository's workflows, which run with its secrets); remove it in the App's permissions", appID, f, repo))
	}
	if len(in.Extra) > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("the GitHub App %s also holds %s on %s, which Fugaro's tokens never ask for; remove them for least privilege", appID, strings.Join(in.Extra, ", "), repo))
	}
	var other []string
	for _, p := range in.Optional {
		if github.IsLandingPermission(p) {
			res.LandingGaps = append(res.LandingGaps, p)
		} else {
			other = append(other, p)
		}
	}
	lacks := func(gaps []string, who string) (string, string) {
		g := strings.Join(gaps, ", ")
		line := func(repo string) string {
			return fmt.Sprintf("GitHub App %s on %s lacks %s, for %s", appID, repo, g, who)
		}
		problem := line(repo)
		if over := len(problem) - 140; over > 0 {
			problem = line(repo[:max(0, len(repo)-over-3)] + "...")
		}
		return problem,
			"to use it, add " + g + " to the App's permissions, then accept it on the installation"
	}
	if len(other) > 0 {
		res.Optional, res.OptionalFix = lacks(other, "test_selection only")
	}
	if len(res.LandingGaps) > 0 {
		res.Landing, res.LandingFix = lacks(res.LandingGaps, "landing")
	}
	if len(in.Missing) > 0 {
		res.Verdict = appFailed
		res.Problem = fmt.Sprintf("the installation of the GitHub App %s on %s lacks %s", appID, repo, strings.Join(in.Missing, ", "))
		res.Fix = in.Fix
	}
	return res
}
