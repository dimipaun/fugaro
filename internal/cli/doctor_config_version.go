package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/updatecheck"
	"github.com/dimipaun/fugaro/internal/versionstamp"
)

// doctor_config_version.go is CV2 of docs/ground-rules (D3423): the notice a
// repository's fugaro.yaml earns while the version it is written at is inside
// its deprecation window.
//
// config.SupportedVersions records, per version, the release that began that
// window (CV1, D3422). Through the whole window the file still reads — the
// loader lifts it in memory — so this is a notice on all three surfaces and
// never a refusal: nothing is written, nothing is stopped, and the version line
// is the repository's own edit, which spec §1 lets an agent PR bump
// opportunistically. What the notice heads off is the release after the window,
// which may refuse the version by its own ruling (D3423).
//
// It reads the views C1's reader handed the run, as the notices beside it do
// (repo_notices.go for U6a's two dead values, claude_gate.go for KS20's
// finding), and it keeps their shape: one line per repository, and the same
// sentence from `doctor`, from `fugaro update` and from `validate`, so a person
// who reads the one and then runs another meets it twice.
//
// The line waits for the installation (R7): it prints only once the required-CLI
// stamp has reached the release that opened the window, because the readers that
// must understand version 2 — the credentials service, the Cloud Build render —
// are at that release only after `fugaro update` of it has run. A version-1
// file reads either way, so waiting costs nothing.

// repoYAMLVersionCheckID is doctor's row, and repoYAMLVersionStep the name the
// update's notice is reported under (claude_gate.go's own naming).
const (
	repoYAMLVersionCheckID = "repo-yaml-version"
	repoYAMLVersionStep    = repoYAMLVersionCheckID
)

// deprecatedVersion is the row the table records for v, when v is inside its
// deprecation window, and whether it is: a version the table carries no
// deprecation release for is the one this release reads, and earns no notice.
func deprecatedVersion(v int) (config.Version, bool) {
	for _, s := range config.SupportedVersions {
		if s.Number == v {
			return s, s.DeprecatedIn != ""
		}
	}
	return config.Version{}, false
}

// noticeTargetVersion is the version the notice tells a repository to move to:
// the newest one the table records, which is the version this release reads and
// writes (CV1 keeps that equal to CurrentVersion, TestV1ReadsUnchanged). It is
// read from the table rather than from the constant so that the notice and the
// window it announces are one fact, and so a test can drive both with a table
// of its own — the version a file is lifted to and the version it is told to
// write are then the same answer, which is what a release that opens a window
// has.
func noticeTargetVersion() int {
	return config.SupportedVersions[len(config.SupportedVersions)-1].Number
}

// configVersionNotice is the one line all three surfaces print for one
// repository: the file, the version as the branch wrote it, and the edit that
// takes the file out of its window — the shape version 2 wants, where a
// workflow's command is a list.
func configVersionNotice(v config.Version) string {
	return fmt.Sprintf("%s is version %d: write version: %d, commands as lists (build: [make])",
		repoNoticeYAMLFile, v.Number, noticeTargetVersion())
}

// noticeWindowOpen is R7's gate: whether the installation's required CLI has
// reached the release that opened v's window. The notice urges a repository
// onto the version this release reads, and the readers that must understand
// that version are at this release only once `fugaro update` of it has run,
// which is exactly the fact the required-CLI stamp records. A stamp that is not
// there, or that stands below the window's release, keeps the notice quiet: a
// version-1 file reads either way, so nothing is lost by waiting.
func noticeWindowOpen(v config.Version, res versionstamp.Result) bool {
	return res.Found && !updatecheck.Newer(v.DeprecatedIn, res.Stamp.Min)
}

// noticeStamp reads the installation's required-CLI stamp through the fence's
// own seam and reader (newStampSource, stampOpen), so the notice and the fence
// agree on the release the installation requires. Every failure — no local
// config, no database, an unreachable or undecodable node — is the zero Result,
// which leaves the notice quiet: R7 makes it wait, and the notice is advisory,
// so it never refuses a command and reports no read of its own.
//
// The read is Fresh, and that is what makes `update`'s own notice possible: the
// door guard read the stamp Fresh before the run raised it
// (refuseUpdateBelowTheStamp), which put the pre-raise value in the cache, and
// the stamp stage's write refreshes nothing. A cached answer here would be the
// value from before this very run opened the window, so `update` would name no
// repository in the run that raised the stamp — the one line the release note
// promises. Fresh reads the node and caches what it finds, which is also the
// value the next `doctor` or `validate` reads.
//
// offline builds the reader with no client, as the fence does under --offline
// (cliBelowRequiredCheck): the answer comes from this machine's stamp cache and
// from nowhere else, Fresh or not, because there is no database to read.
func noticeStamp(ctx context.Context, lc *localcfg.Config, offline bool) versionstamp.Result {
	if !cliHasDatabase(lc) {
		return versionstamp.Result{}
	}
	opts := versionstamp.Options{Open: stampOpen, Getenv: os.Getenv}
	if offline {
		opts = versionstamp.Options{Getenv: os.Getenv}
	}
	res, err := newStampSource(opts).Required(ctx, versionstamp.Query{
		URL: lc.Budget.RTDBURL, NoAuth: lc.Endpoints.NoAuth, Fresh: true, Now: budgetNow()})
	if err != nil {
		return versionstamp.Result{}
	}
	return res
}

// configVersionNoticeLine is the line one view earns, reading the version out
// of the default branch's own bytes: the file as the repository committed it is
// the only place the version it was written at survives the loader's lift. A
// repository the reader could not read earns none — its own unread line is
// where that is said — and neither does one whose file writes a version no
// window covers, whether because it is this release's or because it is newer (a
// newer file is the loader's one-line refusal, which speaks for it), nor one
// whose window the installation has not reached (noticeWindowOpen).
func configVersionNoticeLine(v repoView, stamp versionstamp.Result) (string, bool) {
	if !v.Read() {
		return "", false
	}
	n, ok := config.VersionOf(v.YAML)
	if !ok {
		return "", false
	}
	dep, ok := deprecatedVersion(n)
	if !ok || !noticeWindowOpen(dep, stamp) {
		return "", false
	}
	return configVersionNotice(dep), true
}

// configVersionNoticeLines is that line for every repository of the views
// inside a window, in the views' own order (C1 keeps it canonical).
func configVersionNoticeLines(views []repoView, stamp versionstamp.Result) []initflow.RepoLine {
	var out []initflow.RepoLine
	for _, v := range views {
		if line, ok := configVersionNoticeLine(v, stamp); ok {
			out = append(out, newRepoLine(v.Repo, initflow.RepoNeedsYou, line))
		}
	}
	return out
}

// configVersionWarning is validate's half: the line the one file it was handed
// earns while its window is open, as the warning validate prints for that file.
// There is no repository name — validate judges one file — and the gate is the
// same one the other two surfaces put on it (noticeWindowOpen).
func configVersionWarning(ctx context.Context, lc *localcfg.Config, data []byte, offline bool) []config.Problem {
	n, ok := config.VersionOf(data)
	if !ok {
		return nil
	}
	dep, ok := deprecatedVersion(n)
	if !ok || !noticeWindowOpen(dep, noticeStamp(ctx, lc, offline)) {
		return nil
	}
	return []config.Problem{{Message: configVersionNotice(dep)}}
}

// noticeConfigVersions is the update's half: one line per repository whose
// default branch is written at a version inside its window, reported as this
// step's notices and printed under its name.
//
// It rides noticeRepoValues' turn for the reason KS20's finding does
// (claude_gate.go): one pass over C1's list, one line per repository,
// needs-you, and the step list in init_stages.go then names neither. It never
// fails the update (CLAUDE.md's HARD RULE): nothing here is written and nothing
// is stopped, so a repository nobody could read and a version no window covers
// are both silence rather than a reason to stop an upgrade.
func (e *initEngine) noticeConfigVersions(ctx context.Context, views []repoView) {
	lines := configVersionNoticeLines(views, noticeStamp(ctx, e.lc, false))
	if len(lines) == 0 {
		return
	}
	e.reportRepos(repoYAMLVersionStep, lines)
	for _, l := range lines {
		fmt.Fprintf(e.r.w, "%s: %s: %s\n", l.Repo, l.State, l.Detail)
	}
}

// doctorConfigVersionChecks is doctor's half: one warning naming every
// repository whose default branch is inside a window, in the sentence the
// update prints for it, with the file's own edit as the fix.
//
// A warning and not a measurement, as the row beside it is: the file reads
// today and the release after the window refuses it, so this is work a person
// does rather than a fact doctor read.
//
// The stamp is the one cli-below-required already read (doctorRequiredStamp),
// not a second read of the node: doctor's exemption from the fence is that it
// reads the node once for its own answer.
func doctorConfigVersionChecks(views []repoView, stamp versionstamp.Result) []doctorCheck {
	lines := configVersionNoticeLines(views, stamp)
	if len(lines) == 0 {
		return nil
	}
	rows := make([]string, 0, len(lines))
	for _, l := range lines {
		rows = append(rows, l.Repo+": "+l.Detail)
	}
	return []doctorCheck{{
		ID:       repoYAMLVersionCheckID,
		Severity: "warning",
		Problem: fmt.Sprintf("%d %s still %s a %s version inside its deprecation window:\n%s",
			len(lines), plural(len(lines), "repository", "repositories"), plural(len(lines), "writes", "write"),
			repoNoticeYAMLFile, strings.Join(rows, "\n")),
		Fix: fmt.Sprintf("migrate each repository's %s and set its version: line to %d, before the window closes",
			repoNoticeYAMLFile, noticeTargetVersion()),
	}}
}
