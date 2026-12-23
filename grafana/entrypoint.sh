#!/bin/sh
set -eu

DEFAULT_ADMIN_URL="http://127.0.0.1:4000"
DIST_DIR="/etc/grafana/dashboards-dist"
LIVE_DIR="/etc/grafana/dashboards"

RAW_URL="${MIMATE_ADMIN_URL:-$DEFAULT_ADMIN_URL}"
# Trim leading/trailing whitespace and trailing slashes.
ADMIN_URL=$(printf '%s' "$RAW_URL" | sed 's/^[[:space:]]*//;s/[[:space:]]*$//;s:/*$::')

case "$ADMIN_URL" in
  http://*|https://*)
    ;;
  *)
    echo "warn: invalid MIMATE_ADMIN_URL ($RAW_URL), falling back to $DEFAULT_ADMIN_URL" >&2
    ADMIN_URL="$DEFAULT_ADMIN_URL"
    ;;
esac

if [ -d "$DIST_DIR" ] && [ -w "$LIVE_DIR" ]; then
  rm -rf "${LIVE_DIR:?}/"*
  cp -a "$DIST_DIR"/. "$LIVE_DIR"/

  if [ "$ADMIN_URL" != "$DEFAULT_ADMIN_URL" ]; then
    export TARGET_URL="$ADMIN_URL"
    export SOURCE_URL="$DEFAULT_ADMIN_URL"
    for f in "$LIVE_DIR"/*/*.json; do
      [ -f "$f" ] || continue
      tmp="${f}.tmp"
      awk '
        BEGIN {
          src = ENVIRON["SOURCE_URL"]
          dst = ENVIRON["TARGET_URL"]
          slen = length(src)
        }
        {
          out = ""
          line = $0
          while ((idx = index(line, src)) > 0) {
            out = out substr(line, 1, idx - 1) dst
            line = substr(line, idx + slen)
          }
          print out line
        }
      ' "$f" > "$tmp"
      mv "$tmp" "$f"
    done
  fi
fi

exec /run.sh "$@"
