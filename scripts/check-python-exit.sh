#!/bin/sh
set -eu

cd "$(git rev-parse --show-toplevel)"
command -v rg >/dev/null || { echo 'ripgrep is required for the Python exit check' >&2; exit 2; }

enforce=false
if [ "${1:-}" = "--enforce" ]; then
  enforce=true
fi

# Use the index as well as non-ignored new files so hidden or binary files
# remain visible even when a text search would skip them.
count_files() {
  paths=$(git ls-files --cached --others --exclude-standard -- "$@") || return $?
  printf '%s' "$paths" | awk 'END {print NR}'
}
matching_lines() {
  rg --no-filename "$@" || { status=$?; [ "$status" = 1 ] || return "$status"; }
}
count_lines() { printf '%s' "$1" | awk 'END {print NR}'; }
python_files=$(count_files '*.py' '*.pyw')
python_artifacts=$(count_files '*.pyd' '*.cpython-*.so' '*.abi3.so' '*.pyc' '*.pyo' '*.pyz' '*.whl' '*.egg')
calls=$(matching_lines -g '*.go' -g '!*_test.go' 'postLegacy\(' backend)
legacy_calls=$(count_lines "$calls")
legacy=$(matching_lines -g '!*.md' -g '!*_test.go' 'legacyProxy|LegacyBackendURL|NASTOOL_LEGACY_' backend docker Makefile)
legacy_proxy_refs=$(count_lines "$legacy")
build_lines=$(matching_lines -i -g Makefile -g '*Dockerfile*' -g '*.yml' -g '*.yaml' \
  -g '*.sh' -g '!smoke-*.sh' 'python|pip|requirements\.txt|run\.py|svc-nastools|pyinstaller' \
  docker package .github/workflows Makefile)
# Count packaging and startup instructions, including Windows builds. Remove
# only interpreter absence assertions and references to this audit itself.
python_runtime_refs=$(printf '%s\n' "$build_lines" | awk '{
  line = tolower($0)
  gsub(/![[:space:]]+command[[:space:]]+-v[[:space:]]+(python[23]?|pip[23]?)([[:space:]]|$)/, " ", line)
  gsub(/check-python-exit\.sh|python-exit-status|python-exit-enforce/, "", line)
  if (line ~ /python|(^|[^[:alnum:]_])pip[23]?([^[:alnum:]_]|$)|requirements\.txt|run\.py|svc-nastools([^[:alnum:]-]|$)|pyinstaller/) count++
} END {print count+0}')

printf 'Python source files: %s\n' "$python_files"
printf 'Python extension, bytecode and package files: %s\n' "$python_artifacts"
printf 'Go legacy endpoint calls: %s\n' "$legacy_calls"
printf 'Legacy proxy/runtime references: %s\n' "$legacy_proxy_refs"
printf 'Python build or startup references: %s\n' "$python_runtime_refs"

remaining=$((python_files + python_artifacts + legacy_calls + legacy_proxy_refs + python_runtime_refs))
if [ "$enforce" = true ] && [ "$remaining" -ne 0 ]; then
  printf 'Python exit gate: FAILED\n' >&2
  exit 1
fi

if [ "$remaining" -eq 0 ]; then
  printf 'Python exit gate: PASSED\n'
else
  printf 'Python exit gate: migration in progress\n'
fi
