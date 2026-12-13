#!/usr/bin/env bash
set -u -o pipefail

WORKSPACE="${INPUT_PATH:-${GITHUB_WORKSPACE:-$PWD}}"
FORMAT="${INPUT_FORMAT:-markdown}"
FAIL_ON="${INPUT_FAIL_ON:-high}"
SCANNERS="${INPUT_SCANNERS:-}"
BASE="${INPUT_BASE:-${EVENT_BASE_SHA:-}}"
HEAD="${INPUT_HEAD:-${EVENT_HEAD_SHA:-HEAD}}"
FULL_SCAN="${INPUT_FULL_SCAN:-false}"
PUBLISH="${INPUT_PUBLISH:-true}"
ANNOTATIONS="${INPUT_ANNOTATIONS:-}"
SARIF_UPLOAD="${INPUT_SARIF_UPLOAD:-}"
CHECK_NAME="${INPUT_CHECK_NAME:-}"
BASELINE="${INPUT_BASELINE:-}"
UPDATE_BASELINE="${INPUT_UPDATE_BASELINE:-false}"
BASELINE_REF="${INPUT_BASELINE_REF:-}"
FAIL_ON_SCOPE="${INPUT_FAIL_ON_SCOPE:-}"
RE_TRIAGE="${INPUT_RE_TRIAGE:-false}"
TEMP_DIR="${RUNNER_TEMP:-/tmp}"

case "$FORMAT" in
  json) REPORT_PATH="${TEMP_DIR}/codetective-report.json" ;;
  sarif) REPORT_PATH="${TEMP_DIR}/codetective-report.sarif" ;;
  *) REPORT_PATH="${TEMP_DIR}/codetective-report.md" ;;
esac
SARIF_PATH="${TEMP_DIR}/codetective.sarif"
LOG_PATH="${TEMP_DIR}/codetective-scan.log"

if [ ! -d "$WORKSPACE" ]; then
  echo "codetective action: scan path does not exist: $WORKSPACE" >&2
  exit 2
fi
cd "$WORKSPACE" || exit 2

ARGS=(scan "$WORKSPACE" --format "$FORMAT" --output "$REPORT_PATH" --sarif-output "$SARIF_PATH" --fail-on "$FAIL_ON")
if [ -n "$SCANNERS" ]; then
  ARGS+=(--scanners "$SCANNERS")
fi
if [ -n "$SARIF_UPLOAD" ]; then
  case "$(printf '%s' "$SARIF_UPLOAD" | tr '[:upper:]' '[:lower:]')" in
    auto|never|always) ARGS+=(--upload-sarif "$SARIF_UPLOAD") ;;
    *) echo "codetective action: sarif_upload must be auto, never, or always, got: $SARIF_UPLOAD" >&2; exit 2 ;;
  esac
fi
if [ -n "$ANNOTATIONS" ]; then
  case "$(printf '%s' "$ANNOTATIONS" | tr '[:upper:]' '[:lower:]')" in
    true|1|yes) ARGS+=(--annotations=true) ;;
    false|0|no) ARGS+=(--annotations=false) ;;
    *) echo "codetective action: annotations must be true or false, got: $ANNOTATIONS" >&2; exit 2 ;;
  esac
fi
if [ -n "$CHECK_NAME" ]; then
  ARGS+=(--check-name "$CHECK_NAME")
fi
case "$(printf '%s' "$FULL_SCAN" | tr '[:upper:]' '[:lower:]')" in
  true|1|yes)
    ARGS+=(--full-scan)
    ;;
  *)
    if [ -n "$BASE" ]; then
      ARGS+=(--base "$BASE" --head "$HEAD")
    fi
    ;;
esac

if [ -n "$BASELINE_REF" ]; then
  ARGS+=(--baseline-ref "$BASELINE_REF")
elif [ -n "$BASELINE" ]; then
  ARGS+=(--baseline "$BASELINE")
fi
if [ -n "$BASELINE" ] || [ -n "$BASELINE_REF" ]; then
  case "$(printf '%s' "$UPDATE_BASELINE" | tr '[:upper:]' '[:lower:]')" in
    true|1|yes) ARGS+=(--update-baseline) ;;
  esac
  case "$(printf '%s' "$RE_TRIAGE" | tr '[:upper:]' '[:lower:]')" in
    true|1|yes) ARGS+=(--re-triage) ;;
  esac
  if [ -n "$FAIL_ON_SCOPE" ]; then
    case "$(printf '%s' "$FAIL_ON_SCOPE" | tr '[:upper:]' '[:lower:]')" in
      new|all) ARGS+=(--fail-on-scope "$FAIL_ON_SCOPE") ;;
      *) echo "codetective action: fail_on_scope must be new or all, got: $FAIL_ON_SCOPE" >&2; exit 2 ;;
    esac
  fi
fi

case "$(printf '%s' "$PUBLISH" | tr '[:upper:]' '[:lower:]')" in
  true|1|yes)
    case "${GITHUB_EVENT_NAME:-}" in
      pull_request|pull_request_target)
        ARGS+=(--publish github)
        ;;
    esac
    ;;
  false|0|no)
    # Explicit off — --publish auto-detects in CI when the flag is absent.
    ARGS+=(--publish none)
    ;;
  *)
    echo "codetective action: publish must be true or false, got: $PUBLISH" >&2
    exit 2
    ;;
esac

printf '▸ running codetective scan (format=%s fail_on=%s)\n' "$FORMAT" "$FAIL_ON"
codetective "${ARGS[@]}" 2>&1 | tee "$LOG_PATH"
STATUS=${PIPESTATUS[0]}

FINDINGS_COUNT=0
if [ -f "$SARIF_PATH" ] && command -v python3 >/dev/null 2>&1; then
  FINDINGS_COUNT="$(python3 - "$SARIF_PATH" <<'PY'
import json
import sys

try:
    with open(sys.argv[1], encoding="utf-8") as f:
        doc = json.load(f)
    print(sum(len(run.get("results") or []) for run in doc.get("runs", [])))
except Exception:
    print(0)
PY
)"
fi

{
  echo "findings_count=${FINDINGS_COUNT}"
  echo "sarif_path=${SARIF_PATH}"
  echo "exit_code=${STATUS}"
  echo "report_path=${REPORT_PATH}"
} >> "$GITHUB_OUTPUT"

if [ "$FORMAT" = markdown ] && [ -f "$REPORT_PATH" ] && [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
  cat "$REPORT_PATH" >> "$GITHUB_STEP_SUMMARY"
fi

printf '▸ codetective exit_code=%s findings_count=%s sarif=%s\n' "$STATUS" "$FINDINGS_COUNT" "$SARIF_PATH"
exit "$STATUS"
