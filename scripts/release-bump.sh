#!/usr/bin/env bash
# Sourced by release.sh and release-gate.sh: the files the release's bump commit
# (release.sh step 2, `release: vX.Y.Z`) writes, in one place, and the rule that
# lets that commit stand on its first parent's green full `ci` run (owner's
# ruling 2026-12-07). Anything else a commit touches needs a run of its own.
bump_doc_files=(docs/project-named-oauth-tokens/spec.md docs/project-claude-accounts.md)
bump_files=(plugin/.claude-plugin/plugin.json docs/release-streams.yaml "${bump_doc_files[@]}")

# bump_path_allowed PATH succeeds for a path the bump writes: every skill file
# (the header stamps of scripts/bump-plugin-version.sh) and bump_files.
bump_path_allowed() {
  local p
  case $1 in plugin/skills/*.md) return 0 ;; esac
  for p in "${bump_files[@]}"; do [ "$1" != "$p" ] || return 0; done
  return 1
}

# bump_inherits_parent SHA TAG succeeds, and sets bump_parent, when SHA is a bump
# commit whose first parent on origin/main may vouch for it; otherwise it fails
# with bump_why set to the cause. A commit passes only if it has one parent that
# is on origin/main, its subject is `release: TAG` (a squash merge adds ` (#N)`),
# plugin.json says TAG's version, it changes only allowed paths, and in plugin/
# only the version stamps. Never for a mobile tag.
bump_inherits_parent() {
  local sha=$1 tag=$2 subject files f got
  bump_parent=""
  bump_why=""
  case $tag in mobile-*) bump_why="a mobile tag has no bump commit"; return 1 ;; esac
  set -- $(git rev-list --parents -n1 "$sha" 2>/dev/null)
  if [ $# != 2 ]; then bump_why="$sha is not a single-parent commit"; return 1; fi
  subject=$(git log -1 --format=%s "$sha")
  subject=${subject% \(#*\)}
  if [ "$subject" != "release: $tag" ]; then bump_why="its subject is not 'release: $tag'"; return 1; fi
  got=$(git show "$sha:plugin/.claude-plugin/plugin.json" 2>/dev/null | sed -n 's/^[[:space:]]*"version":[[:space:]]*"\([^"]*\)".*/\1/p' | head -n1)
  if [ "$got" != "${tag#v}" ]; then bump_why="plugin.json says '$got', not ${tag#v}"; return 1; fi
  if ! git merge-base --is-ancestor "$2" refs/remotes/origin/main 2>/dev/null; then bump_why="its parent $2 is not on origin/main"; return 1; fi
  files=$(git diff --name-only --no-renames "$2" "$sha")
  if [ -z "$files" ]; then bump_why="it changes nothing"; return 1; fi
  while IFS= read -r f; do
    bump_path_allowed "$f" || { bump_why="it changes $f, which the bump does not write"; return 1; }
  done <<<"$files"
  if git diff -U0 --no-renames "$2" "$sha" -- plugin | grep -E '^[+-]' | grep -vE '^(\+\+\+|---) ' | grep -qvE 'fugaro-version=|\(Fugaro [0-9][0-9.]*\)|"version":'; then
    bump_why="it changes more in plugin/ than the version stamps"
    return 1
  fi
  bump_parent=$2
}
