#!/usr/bin/env bash
#
# Moves the artifact downloader's Python lock to the newest versions
# requirements.in allows (make downloader-lock-upgrade) and decides whether the
# refresh-downloader-lock workflow proposes it. Run from the repository root.
#
# Usage: hack/refresh-downloader-lock.sh CHANGES
#
# Writes the version changes to CHANGES as a Markdown list. When they should be
# proposed, appends changed=true to $GITHUB_OUTPUT. When no version moved, or a
# package would be lowered, prints a notice and exits 0 without it. Exits
# non-zero on any failure.

set -euo pipefail

changes=$1
lock=images/artifact-downloader/requirements.txt
before=$(mktemp)
trap 'rm -f "${before}"' EXIT

cp "${lock}" "${before}"
if ! make downloader-lock-upgrade; then
  echo "::error::make downloader-lock-upgrade failed; see the output above. If uv says a package was filtered by exclude-newer, an == pin or >= floor in requirements.in matches only uploads newer than DOWNLOADER_LOCK_COOLDOWN, and the daily run succeeds once they're older."
  exit 1
fi
status=0
uv run --quiet --script "$(dirname "$0")/lock-changes.py" "${before}" "${lock}" > "${changes}" || status=$?
cat "${changes}"
case "${status}" in
  0) ;;
  3)
    lowered=$(sed -n 's/^- \(.*\) (lowered)$/\1/p' "${changes}" | paste -sd ',' -)
    if [[ -z "${lowered}" ]]; then
      echo "::error::lock-changes.py reported a lowered package but listed none."
      exit 1
    fi
    echo "::notice::Not opening a pull request: the cooldown would lower ${lowered//,/, }. The daily run tries again."
    exit 0 ;;
  *)
    echo "::error::Comparing the locks failed with exit status ${status}; see the output above."
    exit 1 ;;
esac
if [[ ! -s "${changes}" ]]; then
  echo "::notice::Not opening a pull request: no version in the lock moved. The daily run tries again."
  exit 0
fi
echo "changed=true" >> "${GITHUB_OUTPUT}"
