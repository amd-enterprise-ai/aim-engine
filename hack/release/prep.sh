#!/usr/bin/env bash
# Generates release context and creates a release branch for changelog preparation.
#
# Usage:
#   ./hack/release/prep.sh <version> [base-ref]
#
# Example:
#   ./hack/release/prep.sh v0.2.0
#   ./hack/release/prep.sh v0.2.0 v0.1.0   # explicit base
#
# Creates branch release/<version>, generates .tmp/release-context/ with:
#   release-context.md  - summary (commit log, diffstat, file references)
#   api-types.diff      - API type changes (api/v1alpha1/*_types.go)
#   internal.diff       - Controller and domain logic changes (internal/)
#   crds.diff           - CRD schema changes (config/crd/)
#   helm.diff           - Helm values/template changes (config/helm/)
#   workflows.diff      - CI workflow changes (.github/workflows/)
#   docs.diff           - Documentation changes (docs/) - diffstat only
#   tests.diff          - Test changes (tests/) - diffstat only
#   downloader-lock.diff - Artifact-downloader lock changes (images/artifact-downloader/requirements.txt)
#
# Stops before creating the branch if the artifact-downloader lock fails
# make downloader-lock-check. It never changes the lock: a release ships the
# lock main built and tested. Warns when a lock refresh pull request is open
# (checked with gh, if it's installed and logged in).
#
# base-ref defaults to the most recent release tag reachable from HEAD,
# skipping release candidates and *int-test tags.
set -euo pipefail

VERSION="${1:?Usage: $0 <version> [base-ref]}"
shift

BASE="${1:-$(git describe --tags --abbrev=0 --exclude '*-rc*' --exclude '*int-test*' 2>/dev/null || echo "")}"
BRANCH="release/${VERSION}"

OUT_DIR=".tmp/release-context"

# --- Validation ---

if [[ ! "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[a-zA-Z0-9.]+)?$ ]]; then
    echo "ERROR: Version must be semver with 'v' prefix (e.g. v0.2.0)"
    exit 1
fi

if git rev-parse "$VERSION" >/dev/null 2>&1; then
    echo "ERROR: Tag $VERSION already exists"
    exit 1
fi

if [[ -z "$BASE" ]]; then
    echo "ERROR: No previous tag found and no base-ref provided."
    echo "For the first release, pass the base commit explicitly:"
    echo "  $0 $VERSION <commit-sha>"
    exit 1
fi

if ! git rev-parse --verify "$BASE" >/dev/null 2>&1; then
    echo "ERROR: base ref '$BASE' not found."
    exit 1
fi

CURRENT_BRANCH=$(git branch --show-current)
if [[ "$CURRENT_BRANCH" != "main" ]]; then
    echo "ERROR: Must be on main to create a release branch (currently on $CURRENT_BRANCH)"
    exit 1
fi

if [[ -n "$(git status --porcelain)" ]]; then
    echo "ERROR: Working directory is not clean. Commit or stash changes first."
    exit 1
fi

if ! command -v uv >/dev/null 2>&1; then
    echo "ERROR: uv not found; it checks the artifact-downloader lock. Run 'mise install' and use 'mise exec -- make release-prep'."
    exit 1
fi

# --- Check the artifact-downloader lock ---
# The release ships the lock main tested, so a lock that no longer resolves,
# for example because a pinned version was yanked, is fixed on main first.

DOWNLOADER_LOCK="images/artifact-downloader/requirements.txt"
echo "Checking ${DOWNLOADER_LOCK}..."
if ! make downloader-lock-check; then
    echo "ERROR: ${DOWNLOADER_LOCK} failed make downloader-lock-check (see above)."
    echo "Fix it on main through a pull request as the message above says, then rerun:"
    echo "  mise exec -- make release-prep VERSION=${VERSION}"
    echo "If PyPI couldn't be reached, just rerun."
    exit 1
fi

# --- Look for an open lock refresh pull request ---
# refresh-downloader-lock opens one from chore/downloader-lock-after-<version>
# after each release. Merged during this release, it would ship versions main
# hasn't tested. Reported at the end, so it isn't lost in the output.

REFRESH_PREFIX="chore/downloader-lock-after-"
REFRESH_NOTICE=""
if ! command -v gh >/dev/null 2>&1; then
    REFRESH_NOTICE="NOTE: gh not found, so open lock refresh pull requests weren't checked. Don't merge one (${REFRESH_PREFIX}*) before ${VERSION} is published."
elif ! refresh_prs=$(gh pr list --state open --limit 200 --json headRefName,url \
        --jq ".[] | select(.headRefName | startswith(\"${REFRESH_PREFIX}\")) | .url" </dev/null 2>/dev/null); then
    REFRESH_NOTICE="NOTE: gh couldn't list pull requests ('gh auth status' shows why), so open lock refresh pull requests weren't checked. Don't merge one (${REFRESH_PREFIX}*) before ${VERSION} is published."
elif [[ -n "$refresh_prs" ]]; then
    REFRESH_NOTICE="WARNING: a lock refresh pull request is still open: ${refresh_prs//$'\n'/ }
Don't merge it before ${VERSION} is published: ${VERSION} would ship package versions main hasn't tested.
Close it once ${VERSION} is published; the refresh after ${VERSION} replaces it."
fi

# --- Create release branch ---

rm -rf "$OUT_DIR"
mkdir -p "$OUT_DIR"

if git show-ref --verify --quiet "refs/heads/$BRANCH" 2>/dev/null; then
    echo "Branch $BRANCH already exists. Switching to it."
    git checkout "$BRANCH"
else
    echo "Creating branch $BRANCH..."
    git checkout -b "$BRANCH"
fi

# --- Generate detail diffs ---

RANGE="${BASE}..HEAD"

git diff "$RANGE" -- 'api/v1alpha1/*_types.go' > "$OUT_DIR/api-types.diff" 2>/dev/null || true
git diff "$RANGE" -- internal/                  > "$OUT_DIR/internal.diff" 2>/dev/null || true
git diff "$RANGE" -- config/crd/                > "$OUT_DIR/crds.diff" 2>/dev/null || true
git diff "$RANGE" -- config/helm/               > "$OUT_DIR/helm.diff" 2>/dev/null || true
git diff "$RANGE" -- .github/workflows/         > "$OUT_DIR/workflows.diff" 2>/dev/null || true
git diff --stat "$RANGE" -- docs/               > "$OUT_DIR/docs.diff" 2>/dev/null || true
git diff --stat "$RANGE" -- tests/              > "$OUT_DIR/tests.diff" 2>/dev/null || true
git diff "$RANGE" -- "$DOWNLOADER_LOCK"         > "$OUT_DIR/downloader-lock.diff" 2>/dev/null || true

# --- Generate summary ---

COMMIT_COUNT=$(git rev-list --count --no-merges "$RANGE")

non_empty() { [[ -s "$OUT_DIR/$1" ]] && echo "yes" || echo "no"; }

cat > "$OUT_DIR/release-context.md" <<EOF
# Release Context

Generated: $(date -u +"%Y-%m-%d %H:%M UTC")
Version: ${VERSION}
Base: ${BASE} ($(git rev-parse --short "$BASE"))
Head: $(git rev-parse --short HEAD)
Commits: ${COMMIT_COUNT} (excluding merges)

## Commit log

\`\`\`
$(git log --oneline --no-merges "$RANGE")
\`\`\`

## Diffstat

\`\`\`
$(git diff --stat "$RANGE")
\`\`\`

## Detail diffs

Read these files as needed based on the diffstat above.
Only read a file if the diffstat shows relevant changes in that area.

| File | Has changes | Content | Description |
|------|-------------|---------|-------------|
| \`api-types.diff\` | $(non_empty api-types.diff) | full diff | API type changes (api/v1alpha1/*_types.go) |
| \`internal.diff\` | $(non_empty internal.diff) | full diff | Controller and domain logic (internal/) |
| \`crds.diff\` | $(non_empty crds.diff) | full diff | CRD schema changes (config/crd/) |
| \`helm.diff\` | $(non_empty helm.diff) | full diff | Helm values and templates (config/helm/) |
| \`workflows.diff\` | $(non_empty workflows.diff) | full diff | CI workflow changes (.github/workflows/) |
| \`docs.diff\` | $(non_empty docs.diff) | diffstat | Documentation changes (docs/) |
| \`tests.diff\` | $(non_empty tests.diff) | diffstat | Test changes (tests/) |
| \`downloader-lock.diff\` | $(non_empty downloader-lock.diff) | full diff | Artifact-downloader lock changes (${DOWNLOADER_LOCK}) |

All files are in \`.tmp/release-context/\`.
EOF

echo ""
echo "Release context written to ${OUT_DIR}/"
echo "  ${COMMIT_COUNT} commits since ${BASE}"
echo "  Now on branch: ${BRANCH}"
echo ""
echo "  release-context.md  $(wc -l < "$OUT_DIR/release-context.md") lines (summary)"
for f in api-types internal crds helm workflows docs tests downloader-lock; do
    if [[ -s "$OUT_DIR/${f}.diff" ]]; then
        echo "  ${f}.diff$(printf '%*s' $((18 - ${#f})) '')$(wc -l < "$OUT_DIR/${f}.diff") lines"
    fi
done
echo ""
if [[ -n "$REFRESH_NOTICE" ]]; then
    echo "$REFRESH_NOTICE"
    echo ""
fi
echo "Next: ask any AI agent to generate release notes."
echo "  Instructions: hack/release/SKILL.md"
echo "  Context:      ${OUT_DIR}/release-context.md"
echo ""
echo "Examples:"
echo "  Cursor:     \"Generate release notes for ${VERSION}\""
echo "  Claude CLI: claude \"Follow hack/release/SKILL.md to generate release notes for ${VERSION}\""
echo ""
echo "Then: review CHANGELOG.md, commit it, push, PR ${BRANCH} → main"
echo "After merge: git checkout main && make release VERSION=${VERSION}"
