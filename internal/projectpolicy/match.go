package projectpolicy

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/task"
)

// Canonical is the one spelling of a repository in the policy and in the
// allow-list: "<provider>/<owner>/<name>", lower-cased, without a trailing
// ".git" ("github/acme/app"). It calls task's own CanonicalRepo and validates
// the provider kind with task's own check, so the allow-list and task.Slug
// agree by construction (P5): the repository whose slug is
// task.Slug(provider, repo) is exactly the one MatchRepo matches with this
// string.
func Canonical(provider, repo string) (string, error) {
	if !task.ValidProvider(provider) {
		return "", fmt.Errorf("git provider %q is not a provider kind", provider)
	}
	c, err := task.CanonicalRepo(repo)
	if err != nil {
		return "", err
	}
	return provider + "/" + c, nil
}

// RepoName is a canonical name's repository half: "github/acme/app" becomes
// "acme/app". It is Canonical's inverse — Canonical is the provider's kind, one
// slash, and that name — and it is spelled here, beside it, because the two are
// one derivation read in two directions.
//
// It exists for the one comparison the installation makes in the other
// spelling: a routing table's `admit` list names repositories the way the
// installation writes them (routing.Repo.Name, a `fugaro.yaml`'s `repos:` key,
// config.ClaudeAccount.AllowDataTo, and the list MG1's migration writes), while
// a call's repository reaches the service canonically (Repos, D1066). A reader
// that holds one spelling and must compare it with the other asks here, so no
// second place decides where the provider's segment ends.
//
// A name that is already the repository half is returned unchanged, so the
// answer is the same however many times it is asked: this is not a validator,
// and a caller that holds a canonical name has one because Repos answered it.
func RepoName(canonical string) string {
	if _, name, ok := strings.Cut(canonical, "/"); ok {
		return name
	}
	return canonical
}

// MatchRepo reports whether a canonical "<provider>/<owner>/<name>" is
// admitted by an allow-list pattern. One implementation, used by the runner
// and the CLI.
//
// "*" alone admits every repository (the design's explicit ["*"] choice); any
// other pattern is provider-qualified and matches segment against segment, so
// "github/acme/*" admits github/acme/app and not github/acme/a/b, and
// "*/acme/*" is legal while a bare "acme/*" (which could not name a provider)
// is not. Within a segment "*" is a wildcard that never crosses a "/".
//
// A project pattern (isProjectShape) never matches here: a name does not say
// its project (MatchProjectPattern), so a caller that cannot ask refuses.
func MatchRepo(pattern, canonical string) bool {
	if pattern == "" || canonical == "" {
		return false
	}
	if pattern == "*" {
		return true
	}
	ps, cs := strings.Split(pattern, "/"), strings.Split(canonical, "/")
	if len(ps) != len(cs) || isProjectShape(ps) {
		return false
	}
	for i := range ps {
		if !matchSeg(ps[i], cs[i]) {
			return false
		}
	}
	return true
}

// AdmitRepo reports whether any entry of an allow_repos list admits a
// canonical "<provider>/<owner>/<name>". An empty list admits nothing: a
// policy that is published with an empty allow_repos is deny-all, which is a
// different thing from an installation that has published no policy at all
// (the caller decides which of the two it is holding).
func AdmitRepo(patterns []string, canonical string) bool {
	for _, p := range patterns {
		if MatchRepo(p, canonical) {
			return true
		}
	}
	return false
}

// NotAdmitted is the refusal of a repository a published policy does not
// admit, worded once for both of its readers: the run's admission check
// (internal/runner, before any git credential exists) and the launcher's
// advisory twin (internal/cli, before any execution exists, plan task 1.5
// step 4). "The same message" is a property worth an implementation rather
// than a copied string: the two refusals must not drift apart, since an
// operator who sees the launcher's refusal and a run's is reading about one
// policy. What differs between the two — what stops, and when — is each
// caller's own sentence, appended to this one.
//
// allow is the policy's own allow_repos, and an empty list is the deny-all
// case the text says out loud: a policy that is published with no repository
// on its list admits nothing, which is not the same as an installation that
// has published no policy at all (the caller decides which of the two it
// holds, and only this one refuses).
func NotAdmitted(allow []string, canonical string) string {
	what := fmt.Sprintf("%q", allow)
	if len(allow) == 0 {
		what = "empty, and a published policy with an empty allow-list admits no repository at all"
	}
	return fmt.Sprintf("the project's policy does not admit %s: allow_repos is %s. The project's owner adds the repository with 'fugaro project repos add %s'", canonical, what, canonical)
}

const (
	// maxPatternStars is the most wildcards one allow_repos entry may carry.
	// The matcher is linear, so this is not about its cost: a pattern with a
	// dozen "*" is a typo rather than an intent, and the allow-list is what
	// decides which repositories a run may touch.
	maxPatternStars = 4
	// MaxPatternLen bounds an allow_repos entry, so a pattern cannot be used to
	// grow the policy node without limit. It is EXPORTED because it is not only
	// this package's number: `fugaro project repos add` validates its argument
	// with ValidPattern below, so it is the longest name that command accepts —
	// and a listing that prints that command as its remedy has to be held to the
	// same bound, or it advises a command the command itself refuses
	// (internal/cli's enrollableArg, and the test named for exactly that).
	MaxPatternLen = 255
)

// ValidPattern checks one allow_repos entry: "*", or a provider-qualified path
// whose segments each look like a repository segment with "*" wildcards. A
// pattern that cannot match a canonical repository is refused, so a typo fails
// at publish time (the CLI, task 1.6) instead of silently un-enrolling a
// repository; Decode applies the same check to a node it reads.
//
// The provider segment is held to config.Providers — the kinds a repository's
// git.provider may be, and so the kinds a canonical repository can carry — and
// not to task.ValidProvider, which accepts any lower-case word a slug could be
// built from ("githubb"). A pattern it accepted but no repository could match
// is precisely the silent un-enrollment the check exists to prevent, and this
// function is what `fugaro project repos add` validates the entry with
// (internal/cli's canonicalRepoArg), so a misspelt kind fails at publish time
// rather than at the next launch of a repository nobody admitted.
func ValidPattern(pattern string) error {
	if pattern == "*" {
		return nil
	}
	if pattern == "" {
		return fmt.Errorf("the pattern is empty (use \"*\" to allow every repository)")
	}
	if len(pattern) > MaxPatternLen {
		return fmt.Errorf("the pattern is %d characters; at most %d are allowed", len(pattern), MaxPatternLen)
	}
	segs := strings.Split(pattern, "/")
	if len(segs) < 3 {
		return fmt.Errorf("pattern %q must name a provider, an owner and a repository (as in \"github/acme/app\" or \"github/acme/*\")", pattern)
	}
	// There is deliberately no cap on the segment count above that floor: a
	// repository path may nest (task.CanonicalRepo admits "acme/group/app", and
	// this package's TestCanonical pins Canonical("bitbucket", "acme/group/app")
	// as valid), and MatchRepo compares segment against segment (four Bitbucket
	// segments are a project pattern, which must still decode). A cap of three
	// refused an entry that does admit one, and Decode applies this function to
	// a node the run reads: a published entry of that shape would have become
	// unreadable and halted every run of the project (the review finding on
	// this change).
	stars := 0
	for i, s := range segs {
		if s == "" {
			return fmt.Errorf("pattern %q has an empty segment", pattern)
		}
		stars += strings.Count(s, "*")
		// A "." or ".." cannot match: task.CanonicalRepo refuses such a
		// repository, so a pattern carrying one would silently enroll
		// nothing (the failure this function exists to prevent).
		if s == "." || s == ".." {
			return fmt.Errorf("pattern %q: %q is not a repository segment", pattern, s)
		}
		for j := 0; j < len(s); j++ {
			c := s[j]
			if c == '*' || c == '.' || c == '_' || c == '-' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
				continue
			}
			return fmt.Errorf("pattern %q: %q is not a repository character (names are lower-case; \"*\" is the wildcard)", pattern, string(c))
		}
		if i == 0 && s != "*" && !slices.Contains(config.Providers, s) {
			return fmt.Errorf("pattern %q: %q is not a git provider kind (%s): a canonical repository is spelled with one of those (task.CanonicalRepo takes its kind from the repository's own git.provider), so this entry would enroll nothing", pattern, s, strings.Join(config.Providers, ", "))
		}
	}
	if stars > maxPatternStars {
		return fmt.Errorf("pattern %q has %d wildcards; at most %d are allowed (a pattern with more is a typo, not an intent)", pattern, stars, maxPatternStars)
	}
	if strings.HasSuffix(segs[len(segs)-1], ".git") {
		return fmt.Errorf("pattern %q ends in .git: a canonical repository never does (task.CanonicalRepo trims it)", pattern)
	}
	return nil
}

// matchSeg matches one pattern segment against one canonical segment. It is
// config.MatchSegment, the one implementation of the wildcard matcher, which
// this package shares with the local config's project_secrets allow_data_to
// (config.ProjectSecret.AllowsData): one matcher, one behaviour, and the
// caller that must not import this package can still use it. The reasoning
// about the two-pointer cost and about the "*"-before-literal ordering lives
// there, with the code.
func matchSeg(pattern, s string) bool { return config.MatchSegment(pattern, s) }
