#!/usr/bin/env bash
# One-time setup of the private tafereel workspace that asks writes to.
# Run it as yourself: it signs two grants and one objective with your person
# key, making that key first if you have none. Safe to re-run: steps 1-4 skip
# what already exists, and steps 5-6 sign the grants and the objective again.
#
# Overrides (all optional):
#   ASKS_REMOTE   git URL of the workspace (default: a local bare repository,
#                 ~/.local/share/tafereel/asks-remote.git; use a private remote
#                 to share one workspace between machines)
#   ASKS_CLONE    the one clone             (default: ~/.local/share/tafereel/asks)
#   ASKS_KEYS     agent keys + roots        (default: ~/.config/tafereel/asks)
#   PERSON        your person id            (default: $ASKS_PERSON, else your login name, lower case)
#   PERSON_KEY    your person key           (default: ~/.config/tafereel/$PERSON.key, made if missing)
#   PERSON_ROOTS  roots file naming it      (default: ~/.config/tafereel/roots, made if missing)
#   TAFEREEL      the tafereel binary       (default: tafereel on PATH)
set -euo pipefail

# A tafereel session's own settings would point these commands at its workspace.
for v in $(compgen -e | grep '^TAFEREEL_' || true); do unset "$v"; done

PERSON=${PERSON:-${ASKS_PERSON:-$(id -un | tr '[:upper:]' '[:lower:]')}}
TAFEREEL=${TAFEREEL:-tafereel}
ASKS_CLONE=${ASKS_CLONE:-$HOME/.local/share/tafereel/asks}
ASKS_KEYS=${ASKS_KEYS:-$HOME/.config/tafereel/asks}
PERSON_KEY=${PERSON_KEY:-$HOME/.config/tafereel/$PERSON.key}
PERSON_ROOTS=${PERSON_ROOTS:-$HOME/.config/tafereel/roots}

say() { printf '\n== %s\n' "$*"; }
die() { printf 'setup-workspace: %s\n' "$*" >&2; exit 1; }

command -v "$TAFEREEL" >/dev/null || die "no tafereel binary ($TAFEREEL); go install github.com/justinstimatze/tafereel/cmd/tafereel@latest"
[[ $PERSON =~ ^[a-z0-9][a-z0-9._-]{0,63}$ ]] || die "PERSON=$PERSON is not a valid id; set PERSON to lower case letters, digits, . _ -"

say "1/6 your person key"
if [ -s "$PERSON_KEY" ]; then
  echo "exists: $PERSON_KEY"
else
  mkdir -p "$(dirname "$PERSON_KEY")"; chmod 700 "$(dirname "$PERSON_KEY")"
  pub=$("$TAFEREEL" keygen -as "$PERSON" -key "$PERSON_KEY" | cut -d' ' -f2-)
  chmod 600 "$PERSON_KEY"
  echo "made: $PERSON_KEY"
  if [ ! -s "$PERSON_ROOTS" ]; then
    printf '%s %s\n' "$PERSON" "$pub" > "$PERSON_ROOTS"; chmod 600 "$PERSON_ROOTS"
    echo "made: $PERSON_ROOTS"
  fi
fi
[ -r "$PERSON_ROOTS" ] || die "no roots file at $PERSON_ROOTS naming $PERSON's public key"

say "2/6 workspace repository"
if [ -z "${ASKS_REMOTE:-}" ]; then
  ASKS_REMOTE=$HOME/.local/share/tafereel/asks-remote.git
  if [ -d "$ASKS_REMOTE" ]; then
    echo "exists"
  else
    mkdir -p "$(dirname "$ASKS_REMOTE")"
    git init -q --bare -b main "$ASKS_REMOTE"
  fi
fi
echo "remote: $ASKS_REMOTE"

say "3/6 the one clone at $ASKS_CLONE"
if [ -d "$ASKS_CLONE/.git" ] || [ -f "$ASKS_CLONE/HEAD" ]; then
  echo "exists"
else
  mkdir -p "$(dirname "$ASKS_CLONE")"
  git clone -q "$ASKS_REMOTE" "$ASKS_CLONE" 2>&1 | grep -v 'empty repository' || true
fi

say "4/6 agent keys in $ASKS_KEYS (mode 600)"
mkdir -p "$ASKS_KEYS"; chmod 700 "$ASKS_KEYS"
[ -e "$ASKS_KEYS/roots" ] || cp "$PERSON_ROOTS" "$ASKS_KEYS/roots"
chmod 600 "$ASKS_KEYS/roots"
for a in asks sweep; do
  if [ -s "$ASKS_KEYS/$a.key" ]; then
    echo "exists: $a@$PERSON"
  else
    "$TAFEREEL" keygen -as "$a@$PERSON" -key "$ASKS_KEYS/$a.key" | cut -d' ' -f2- > "$ASKS_KEYS/$a.pub"
    chmod 600 "$ASKS_KEYS/$a.key" "$ASKS_KEYS/$a.pub"
    echo "made: $a@$PERSON"
  fi
done

tf() { "$TAFEREEL" "$1" -repo "$ASKS_CLONE" -roots "$ASKS_KEYS/roots" "${@:2}"; }
say "5/6 grants, signed as $PERSON"
tf grant -as "$PERSON" -key "$PERSON_KEY" \
  -agent "asks@$PERSON" -agent-key "$(cat "$ASKS_KEYS/asks.pub")" -roles worker,gardener
tf grant -as "$PERSON" -key "$PERSON_KEY" \
  -agent "sweep@$PERSON" -agent-key "$(cat "$ASKS_KEYS/sweep.pub")" -roles gardener

say "6/6 catch-all objective"
tf objective -as "$PERSON" -key "$PERSON_KEY" -objective unsorted \
  -title "unsorted" -text "Items from projects that have no objective yet. Move them once the project has one."

cat <<DONE

Done. Back these up somewhere off this disk; a lost key can't be redacted away,
only retired and re-granted:
  $PERSON_KEY
  $ASKS_KEYS/asks.key
  $ASKS_KEYS/sweep.key
Optional: ./setup/setup-objectives.sh <project>...   (one tafereel objective per project)
DONE
