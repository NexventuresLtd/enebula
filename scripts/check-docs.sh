#!/usr/bin/env bash
# Phase 0 report gate: docs/00..06 must exist, end with an "Unknowns and risks"
# section, and contain no unfinished-work markers. Lists every problem found.
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

required=(
  docs/00-repository-investigation.md
  docs/01-nexpay-integration-report.md
  docs/02-hardware-compatibility-report.md
  docs/03-rwanda-regulatory-report.md
  docs/04-architecture.md
  docs/05-database-architecture.md
  docs/06-roadmap.md
)

problems=0
fail() {
  echo "FAIL: $*" >&2
  problems=$((problems + 1))
}

for f in "${required[@]}"; do
  if [[ ! -f "$f" ]]; then
    fail "$f is missing"
    continue
  fi
  # The report must end with its '## Unknowns and risks' section: that has to be
  # the last level-2 heading in the file.
  last_h2=$(grep -E '^## ' "$f" | tail -n 1 || true)
  if ! grep -Eq '^## Unknowns and risks[[:space:]]*$' "$f"; then
    fail "$f lacks the '## Unknowns and risks' heading"
  elif [[ ! "$last_h2" =~ ^##\ Unknowns\ and\ risks[[:space:]]*$ ]]; then
    fail "$f has '## Unknowns and risks' but it is not the last level-2 section"
  fi
  if grep -nE 'TBD|TODO' "$f" >/dev/null; then
    while IFS= read -r hit; do
      fail "$f contains a TBD/TODO marker (line ${hit%%:*})"
    done < <(grep -nE 'TBD|TODO' "$f")
  fi
done

# Also catch stray docs/0[0-6]-*.md files that are not in the required list.
shopt -s nullglob
for f in docs/0[0-6]-*.md; do
  known=0
  for r in "${required[@]}"; do
    [[ "$f" == "$r" ]] && known=1
  done
  [[ $known -eq 1 ]] || fail "$f is not one of the seven expected report names"
done

if [[ $problems -gt 0 ]]; then
  echo "check-docs: $problems problem(s) found" >&2
  exit 1
fi
echo "check-docs: OK (${#required[@]} reports present, each with '## Unknowns and risks', no TBD/TODO)"
