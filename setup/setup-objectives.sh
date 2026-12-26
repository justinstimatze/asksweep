#!/usr/bin/env bash
# Optional: one tafereel objective per project named on the command line, so
# each project's items group under their own objective in tafereel's views.
# Items from a project without one are filed under "unsorted" and still list
# under their project in asks. Projects that already have an objective are
# skipped, so re-running is safe.
#
#   ./setup/setup-objectives.sh myapp website dotfiles
#
# Same overrides as setup-workspace.sh.
set -euo pipefail

for v in $(compgen -e | grep '^TAFEREEL_' || true); do unset "$v"; done

PERSON=${PERSON:-${ASKS_PERSON:-$(id -un | tr '[:upper:]' '[:lower:]')}}
TAFEREEL=${TAFEREEL:-tafereel}
ASKS_CLONE=${ASKS_CLONE:-$HOME/.local/share/tafereel/asks}
ASKS_KEYS=${ASKS_KEYS:-$HOME/.config/tafereel/asks}
PERSON_KEY=${PERSON_KEY:-$HOME/.config/tafereel/$PERSON.key}

[ $# -gt 0 ] || { echo "usage: $0 <project>..." >&2; exit 2; }
command -v jq >/dev/null || { echo "setup-objectives: needs jq" >&2; exit 1; }

tf() { "$TAFEREEL" "$1" -repo "$ASKS_CLONE" -roots "$ASKS_KEYS/roots" "${@:2}"; }

have=$(tf export -as "$PERSON" -key "$PERSON_KEY" -detail summary \
  | jq -r 'select(.objective) | .objective.id' || true)

made=0 skipped=0
for p in "$@"; do
  [[ $p =~ ^[a-z0-9][a-z0-9._-]{0,63}$ ]] || { echo "skip: $p is not a project name" >&2; continue; }
  if grep -qx "$p" <<<"$have"; then skipped=$((skipped+1)); continue; fi
  tf objective -as "$PERSON" -key "$PERSON_KEY" -objective "$p" -title "$p" \
    -text "Asks and loose ends for $p." >/dev/null
  made=$((made+1))
done
echo "objectives: $made made, $skipped already there"
