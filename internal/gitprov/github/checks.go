package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
)

// checksPage is what one page of the check-runs listing holds. GitHub's own
// ceiling is 100, and asking for it keeps a commit with a normal number of
// checks to one request.
const checksPage = 100

// checksMaxPages bounds the listing: this many pages, 1000 check runs at a
// commit, is far past any real one, and a host that keeps answering with a
// next link stops being followed there. The read then fails, which is the
// direction this call fails in — an unbounded listing would be a hang, and a
// truncated one read as the whole set could read a commit as greener than it
// is (a failure on page 3 is not a commit whose checks all passed).
const checksMaxPages = 10

// The vocabulary the two reports share with ChecksState. A commit status
// spells its states differently from a check run, and this adapter translates
// rather than passes them through, so the green rule stays in one place.
const (
	checkCompleted = "completed"
	checkSuccess   = "success"
	checkFailure   = "failure"
)

// Checks implements gitprov.Provider: everything GitHub reports about commit
// sha, its check runs first and its commit statuses after. The caller decides
// the state with ChecksState; this read reports what the host said and nothing
// more, and a commit nothing reports on comes back as an empty slice and no
// error (F25: Fugaro's own repository reports nothing on a pull request, and
// reading that as "nothing failed" is the mistake ChecksState exists to
// prevent).
//
// Both reports are read because this host has two and either can fail a
// commit (see commitStatuses): a commit whose Action passed and whose Codecov
// status failed is not a commit that passed.
//
// The read needs no write credential and is made with the provider's own
// installation token (E8): the checks are the host's own report about a
// commit, and reading them changes nothing.
//
// It does need a READ permission a run's installation token does not ask for.
// GitHub requires the App's "Checks: read" for the check runs and "Commit
// statuses: read" for the statuses, and tokenPermissions names neither, so on
// an installation that has not granted both this call gets the 403 whose body
// names the missing integration — which checksErr reports as
// ErrChecksPermission rather than as a bare refusal, and which is the only 403
// it reports that way (a rate limit's 403 is a rate limit). The
// grant is the owner's (Check 231 of docs/gcp-live-checklist.md, still NOT
// RUN), and the widening it waits on is unwritten: B2 of
// docs/forge-authorship-images/implementation-plan.md planned it and was closed
// as superseded by E8 on 2026-11-21, and E8's plan says "config: none", so
// tokenPermissions and RequiredPermissions gain the two together by the next
// task that touches them; until then this call fails closed and the ladder's
// gate waits for a person.
func (p *Provider) Checks(ctx context.Context, number int, sha string) ([]gitprov.CheckRun, error) {
	if number <= 0 {
		return nil, fmt.Errorf("reading the checks of pull request #%d: not a pull request number", number)
	}
	if !isCommit(sha) {
		// A value that is not a commit cannot be read at all, and asking
		// GitHub for one would be a request whose 422 says less than this
		// does. The SHA reaches here from a run record and a ledger, so its
		// shape is checked before it is put in a path rather than after.
		return nil, fmt.Errorf("reading the checks of pull request #%d: %q is not a commit", number, sha)
	}
	runs, err := p.checkRuns(ctx, number, sha)
	if err != nil {
		return nil, checksErr(err)
	}
	statuses, err := p.commitStatuses(ctx, number, sha)
	if err != nil {
		// Half a set is not a smaller set: a caller that took the check runs
		// and dropped this error would read a commit whose commit statuses
		// were never read as one whose checks all passed.
		return nil, checksErr(err)
	}
	return append(runs, statuses...), nil
}

// checksErr is the refusal a checks read reports, with the one failure this
// host explains: a 403 whose body says the App is missing a permission, which
// is what both of these endpoints answer without "Checks: read" and "Commit
// statuses: read" (tokenPermissions asks for neither). The read is already
// wrapped with the pull request and the commit by the caller, so this only adds
// the sentinel and the grant it names; every other failure is reported as it
// came.
func checksErr(err error) error {
	var se *httpjson.StatusError
	if errors.As(err, &se) && se.Status == http.StatusForbidden && refusedForWantOfPermission(se.Body) {
		return fmt.Errorf("%w: %w; the App must be granted Checks: read and Commit statuses: read, and each installation must accept them",
			gitprov.ErrChecksPermission, err)
	}
	return err
}

// refusedForWantOfPermission reports whether a 403's body is GitHub refusing
// the CREDENTIAL rather than the request.
//
// 403 is this host's answer to more than one thing, and only one of them is a
// grant an operator can make. A missing App permission reads "Resource not
// accessible by integration"; a primary rate limit reads "API rate limit
// exceeded for installation ID …" and a secondary one "You have exceeded a
// secondary rate limit". Reading the status alone would tell an operator to
// grant a permission the App already holds: a rate-limited checks read would be
// answered with a trip to the App's settings page instead of its cause, and the
// operator would find the grant already there. The body is what tells them
// apart; every 403 still fails the read, so a rate limit is reported as the
// failure it is and never as a state.
func refusedForWantOfPermission(body string) bool {
	return strings.Contains(strings.ToLower(body), "not accessible by integration")
}

// checkRuns reads every check run GitHub reports at commit sha, following the
// listing's own pages.
func (p *Provider) checkRuns(ctx context.Context, number int, sha string) ([]gitprov.CheckRun, error) {
	var runs []gitprov.CheckRun
	path := p.repoPath("/commits/" + url.PathEscape(sha) + fmt.Sprintf("/check-runs?per_page=%d", checksPage))
	for page := 0; ; page++ {
		if page >= checksMaxPages {
			return nil, fmt.Errorf("reading the checks of pull request #%d at %s: more than %d pages of check runs", number, sha, checksMaxPages)
		}
		var out struct {
			CheckRuns []struct {
				ID         int64  `json:"id"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
				Name       string `json:"name"`
				Output     struct {
					Title, Summary, Text string
				} `json:"output"`
				App struct {
					Slug string `json:"slug"`
				} `json:"app"`
			} `json:"check_runs"`
		}
		next, err := p.api.DoPage(ctx, "GET", path, nil, &out)
		if err != nil {
			return nil, fmt.Errorf("reading the checks of pull request #%d at %s: %w", number, sha, err)
		}
		if out.CheckRuns == nil {
			return nil, fmt.Errorf("reading the checks of pull request #%d at %s: the reply carries no check runs", number, sha)
		}
		for _, r := range out.CheckRuns {
			// Conclusion is null while a run has not completed; GitHub's
			// answer decodes it to "", which ChecksState holds as unknown
			// rather than as a pass.
			run := gitprov.CheckRun{Status: r.Status, Conclusion: r.Conclusion, Name: r.Name,
				Output: strings.TrimSpace(strings.Join([]string{r.Output.Title, r.Output.Summary, r.Output.Text}, "\n"))}
			if r.App.Slug == "github-actions" {
				run.Job = r.ID
			}
			runs = append(runs, run)
		}
		if next == "" {
			return runs, nil
		}
		path = next
	}
}

// commitStatuses reads the combined status at commit sha. GitHub reports CI
// twice: check runs, which Actions and apps post, and commit statuses, which
// everything else that reads a repository does — Codecov, Jenkins, Vercel, a
// CI that was set up before Actions existed. They are separate endpoints, and
// the branch-protection screen, which is the thing a person reads to answer
// "is this commit green", shows both. A read of the check runs alone would
// report a commit whose Action passed and whose Codecov status failed as
// CIGreen, and the ladder's gate would merge red CI, so both are read.
//
// The combined status is the latest status of each context rather than every
// status ever posted, but it is still a listing with the host's own page size
// (30), so it is paged and bounded exactly as the check runs above are: a
// repository where every package of a monorepo posts its own context has more
// than one page of them, and a failing context left on the second page would
// be read as a commit whose reported statuses all passed. A repository that
// uses neither report answers an empty array.
func (p *Provider) commitStatuses(ctx context.Context, number int, sha string) ([]gitprov.CheckRun, error) {
	var runs []gitprov.CheckRun
	path := p.repoPath(fmt.Sprintf("/commits/%s/status?per_page=%d", url.PathEscape(sha), checksPage))
	for page := 0; ; page++ {
		if page >= checksMaxPages {
			return nil, fmt.Errorf("reading the commit statuses of pull request #%d at %s: more than %d pages of commit statuses", number, sha, checksMaxPages)
		}
		var out struct {
			Statuses []struct {
				State       string `json:"state"`
				Context     string `json:"context"`
				Description string `json:"description"`
			} `json:"statuses"`
		}
		next, err := p.api.DoPage(ctx, "GET", path, nil, &out)
		if err != nil {
			return nil, fmt.Errorf("reading the commit statuses of pull request #%d at %s: %w", number, sha, err)
		}
		if out.Statuses == nil {
			return nil, fmt.Errorf("reading the commit statuses of pull request #%d at %s: the reply carries no statuses", number, sha)
		}
		for _, s := range out.Statuses {
			r := statusRun(s.State)
			r.Name, r.Output = s.Context, s.Description
			runs = append(runs, r)
		}
		if next == "" {
			return runs, nil
		}
		path = next
	}
}

// statusRun maps one commit status onto the CheckRun shape ChecksState reads.
// A status carries one word where a check run carries a status and a
// conclusion, so each state is translated rather than passed through. A state
// this code has not seen lands on a run that has not completed, which
// ChecksState holds as CIUnknown: a host that invents a state has not told
// this code that the commit passed.
func statusRun(state string) gitprov.CheckRun {
	switch state {
	case checkSuccess:
		return gitprov.CheckRun{Status: checkCompleted, Conclusion: checkSuccess}
	case checkFailure, "error":
		return gitprov.CheckRun{Status: checkCompleted, Conclusion: checkFailure}
	default:
		return gitprov.CheckRun{Status: state}
	}
}

// isCommit reports whether s names a commit the way this API spells one: 7 to
// 40 hex digits. An abbreviated head is a commit GitHub resolves (a
// comparison, a read), so the shorter form is accepted here and the longer
// one — the shape a run record carries — with it.
func isCommit(s string) bool {
	if len(s) < 7 || len(s) > 40 {
		return false
	}
	for _, c := range s {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
			return false
		}
	}
	return true
}
