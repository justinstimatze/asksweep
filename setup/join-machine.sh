#!/usr/bin/env bash
# Join this machine to an asks workspace that another machine set up.
#   setup/join-machine.sh <machine>        e.g. setup/join-machine.sh laptop
# Makes this machine its own agent, asks-<machine>@<person>. Two machines
# writing as one agent fork its lane, so never copy asks.key between machines.
# No person key is needed or wanted here: it prints the grant to sign on the
# machine that has it. Safe to re-run. `asks sweep` stays on the first machine.
#
#   ASKS_REMOTE   git URL of the workspace (required)
#   PERSON        your person id (required)
#   ROOTS_LINE    the line of the first machine's roots file (required; public)
#   ASKS_CLONE, ASKS_KEYS, TAFEREEL, ASKS_ROOT, ASKS_GROUPS, ASKS_CONFIG as for asks
set -euo pipefail
for v in $(compgen -e | grep '^TAFEREEL_' || true); do unset "$v"; done
M=${1:?usage: join-machine.sh <machine>}
[[ $M =~ ^[a-z0-9][a-z0-9-]{0,40}$ ]] || { echo "join-machine: $M is not a valid name" >&2; exit 1; }
: "${ASKS_REMOTE:?}" "${PERSON:?}" "${ROOTS_LINE:?}"
[[ $ROOTS_LINE == "$PERSON "ssh-* ]] || { echo "join-machine: ROOTS_LINE is not '$PERSON <public key>'" >&2; exit 1; }
TAFEREEL=${TAFEREEL:-tafereel}
ASKS_CLONE=${ASKS_CLONE:-$HOME/.local/share/tafereel/asks}
ASKS_KEYS=${ASKS_KEYS:-$HOME/.config/tafereel/asks}
ASKS_CONFIG=${ASKS_CONFIG:-$HOME/.config/asks/config}
A=asks-$M
command -v "$TAFEREEL" >/dev/null || { echo "join-machine: no tafereel binary ($TAFEREEL)" >&2; exit 1; }

mkdir -p "$ASKS_KEYS" "$(dirname "$ASKS_CLONE")" "$(dirname "$ASKS_CONFIG")"; chmod 700 "$ASKS_KEYS"
[ -e "$ASKS_KEYS/roots" ] || (umask 077; printf '%s\n' "$ROOTS_LINE" > "$ASKS_KEYS/roots")
if [ ! -s "$ASKS_KEYS/$A.key" ]; then
  (umask 077; "$TAFEREEL" keygen -as "$A@$PERSON" -key "$ASKS_KEYS/$A.key" | cut -d' ' -f2- > "$ASKS_KEYS/$A.pub")
  chmod 600 "$ASKS_KEYS/$A.key"
fi
[ -d "$ASKS_CLONE/.git" ] || git clone -q "$ASKS_REMOTE" "$ASKS_CLONE"
if [ ! -e "$ASKS_CONFIG" ]; then
  { echo "# Settings for asks. This machine writes as its own agent: never copy another machine's asks.key here."
    echo "ASKS_PERSON=$PERSON"; echo "ASKS_AGENT=$A"; echo "ASKS_CLONE=$ASKS_CLONE"; echo "ASKS_KEYS=$ASKS_KEYS"
    echo "ASKS_TAFEREEL=$(command -v "$TAFEREEL")"
    [ -z "${ASKS_ROOT:-}" ] || echo "ASKS_ROOT=$ASKS_ROOT"; [ -z "${ASKS_GROUPS:-}" ] || echo "ASKS_GROUPS=$ASKS_GROUPS"; } > "$ASKS_CONFIG"
fi
echo "Ready, once $PERSON grants it. On the machine with $PERSON's key, in the asks clone:"
echo "  tafereel grant -repo . -roots <roots> -as $PERSON -key <person key> -agent $A@$PERSON -agent-key \"$(cat "$ASKS_KEYS/$A.pub")\" -roles worker,gardener"
