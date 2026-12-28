#!/usr/bin/env bash
# Builds the operator image for the CI e2e jobs from a manager binary compiled
# on the runner, where the restored Go build cache applies (the Dockerfile's
# `go build -a` rebuilds every package). The image matches the Dockerfile's prod
# stage: the binary on gcr.io/distroless/static:nonroot.
#
#   hack/ci/operator-image.sh start   build in the background and return at once
#   hack/ci/operator-image.sh wait    block until the build ends; fail if it failed
#
# Needs OPERATOR_IMAGE (the tag to build), ARTIFACT_DOWNLOADER_IMAGE (compiled in
# as the default download image) and RUNNER_TEMP. Run from the repository root.
set -euo pipefail

out="${RUNNER_TEMP:?}/operator-image"

case "${1:-}" in
  start)
    : "${OPERATOR_IMAGE:?}" "${ARTIFACT_DOWNLOADER_IMAGE:?}"
    mkdir -p "${out}"
    rm -f "${out}/build.exit"
    cat > "${out}/Dockerfile" <<'EOF'
FROM gcr.io/distroless/static:nonroot
COPY manager /manager
USER 65532:65532
ENTRYPOINT ["/manager"]
EOF
    # The exit code goes to a file because a later step cannot `wait` on a
    # process started by this one.
    {
      set +e
      (
        set -euo pipefail
        CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
          -ldflags "-X 'github.com/amd-enterprise-ai/aim-engine/api/v1alpha1.DefaultDownloadImage=${ARTIFACT_DOWNLOADER_IMAGE}'" \
          -o "${out}/manager" ./cmd/main.go
        echo "go build finished after ${SECONDS}s"
        docker build --load -t "${OPERATOR_IMAGE}" "${out}"
        echo "image ${OPERATOR_IMAGE} built after ${SECONDS}s"
      ) > "${out}/build.log" 2>&1
      echo $? > "${out}/build.exit"
    } < /dev/null > /dev/null 2>&1 &
    ;;
  wait)
    for _ in $(seq 1 900); do
      [ -f "${out}/build.exit" ] && break
      sleep 1
    done
    echo "waited ${SECONDS}s for the build"
    cat "${out}/build.log"
    test "$(cat "${out}/build.exit" 2>/dev/null)" = 0
    ;;
  *)
    echo "usage: $0 start|wait" >&2
    exit 2
    ;;
esac
