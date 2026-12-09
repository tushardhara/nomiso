#!/usr/bin/env bash
# M0 hook probe. Saves the JSON a coding agent sends to a hook on stdin, and
# notes whether the transcript file it points to exists.
#
# Usage in a hook config:  scripts/hook-probe.sh claude-code Stop
# Output goes to m0-results/raw/ (gitignored). Always exits 0 so it never
# blocks a session.

source_name="${1:-unknown}"
event_name="${2:-unknown}"
root="$(cd "$(dirname "$0")/.." && pwd)"
out_dir="$root/m0-results/raw"
mkdir -p "$out_dir" 2>/dev/null || exit 0

stamp="$(date +%Y%m%dT%H%M%S)-$$"
payload_file="$out_dir/hook-$source_name-$event_name-$stamp.json"
cat > "$payload_file" 2>/dev/null || exit 0

transcript="$(sed -n 's/.*"transcript_path"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$payload_file" | head -n 1)"
transcript="${transcript/#\~/$HOME}"
if [ -n "$transcript" ]; then
  if [ -r "$transcript" ]; then
    status="readable $(wc -l < "$transcript" | tr -d ' ') lines"
  else
    status="MISSING"
  fi
else
  status="no transcript_path field"
fi
printf '%s\t%s\t%s\t%s\n' "$stamp" "$source_name" "$event_name" "$status" >> "$out_dir/hook-summary.tsv"
exit 0
