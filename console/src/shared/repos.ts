// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See console/LICENSE.md for the terms.
// A run's repositories as one cell: the repository it writes first, then its
// read-only context repositories, shortened (D3705, C-REPOS of
// docs/console-fixes-dec/implementation-plan.md).
//
// It is the rule the CLI's `watch.ShortRepos` answers too
// (internal/watch/repos.go); the two are held value for value, case by case,
// so a run's REPOS cell reads the same in Live and in `fugaro watch`
// (docs/console-fixes-dec/contract-repos.md).
//
// **Nothing here is document-shaped.** The names reach the console as
// untrusted text, but this module never draws: it answers a string a renderer
// hands to its own text path, so there is no `literal` and no sanitizer here.

/** segmentOf is a repository name's owner-less half: the text after the last
 * slash, or the whole name when it has none. */
function segmentOf(repo: string): string {
  const i = repo.lastIndexOf('/')
  return i >= 0 ? repo.slice(i + 1) : repo
}

/** orderedRepos is repo then context, without duplicates and without empty
 * names. */
function orderedRepos(repo: string, context: readonly string[]): string[] {
  const out: string[] = []
  const seen = new Set<string>()
  for (const name of [repo, ...context]) {
    if (name === '' || seen.has(name)) continue
    seen.add(name)
    out.push(name)
  }
  return out
}

/**
 * shortRepos is a run's repositories as one cell: the repository it writes
 * first, then its read-only context repositories, each shortened to the name
 * without its owner, and " +N" when more than `max` are left out. A name keeps
 * its owner only where another name of the same run shares its last segment,
 * so two repositories never read as one.
 *
 * `max` is how many names are written before the count; `max <= 0` writes them
 * all. The collision rule reads every name of the run, not only the ones
 * written, so a name is spelled the same way at any cut. A run with no
 * repositories is `''`.
 */
export function shortRepos(repo: string, context: readonly string[], max: number): string {
  const names = orderedRepos(repo, context)
  if (names.length === 0) return ''
  const segments = new Map<string, number>()
  for (const name of names) {
    const seg = segmentOf(name)
    segments.set(seg, (segments.get(seg) ?? 0) + 1)
  }
  const shown = max > 0 && max < names.length ? max : names.length
  const parts = names
    .slice(0, shown)
    .map((name) => ((segments.get(segmentOf(name)) ?? 0) > 1 ? name : segmentOf(name)))
  const out = parts.join(', ')
  return shown < names.length ? `${out} +${names.length - shown}` : out
}
