# syntax=docker/dockerfile:1
# cloudpathlib 0.20.0 uses pathlib internals removed in 3.14, so pin 3.12.
# The Makefile's lock targets resolve requirements.txt for the version here.
FROM python:3.12-slim

# Keeps apt-get from prompting. An ARG applies only while building; an ENV
# would stay set in the image.
ARG DEBIAN_FRONTEND=noninteractive

# Optional build secret id=pip_ca: a CA bundle used only to let pip validate TLS
# behind an intercepting proxy. Never copied into the image; absent on clean
# networks, where pip's default bundle is used.
# requirements.txt is generated from requirements.in by `make downloader-lock`
# and pins every package with hashes, so rebuilding the same commit installs
# the same Python packages. Wheels only: building an sdist would install build
# dependencies that are not hash-checked.
RUN --mount=type=secret,id=pip_ca \
    --mount=type=bind,source=requirements.txt,target=/tmp/requirements.txt \
    apt-get update && apt-get upgrade -y \
    && apt-get install -y --no-install-recommends \
    kubectl \
    procps \
    && rm -rf /var/lib/apt/lists/* \
    && if [ -f /run/secrets/pip_ca ]; then export PIP_CERT=/run/secrets/pip_ca; fi \
    && pip install --no-cache-dir --require-hashes --only-binary=:all: -r /tmp/requirements.txt \
    # Nothing runs pip at runtime, so the image doesn't ship it.
    && pip uninstall -y pip

ENV PYTHONUNBUFFERED=1
# The hf CLI otherwise checks PyPI for newer releases on every run.
ENV HF_HUB_DISABLE_UPDATE_CHECK=1
# Also turns off hf_xet's download-summary reports to the Xet servers.
ENV HF_HUB_DISABLE_TELEMETRY=1
# The hf CLI colours error lines even when not writing to a terminal; the
# operator copies those lines into AIMArtifact condition messages.
ENV NO_COLOR=1
# Make the s3_downloader package importable via `python -m s3_downloader`.
ENV PYTHONPATH=/opt

COPY entrypoint.sh /entrypoint.sh
COPY adapter-stage.sh /adapter-stage.sh
COPY adapter-reap.sh /adapter-reap.sh
COPY adapter-subtree-sync.sh /adapter-subtree-sync.sh
COPY progress-monitor.sh /progress-monitor.sh
COPY check-size.sh /check-size.sh
COPY combine-ca.sh /combine-ca.sh
COPY hf-download.sh /hf-download.sh
COPY hf-verify.sh /hf-verify.sh
RUN mkdir -p /check-size /storage-initializer/scripts
COPY check-size/check-hf-size.py /check-size/check-hf-size.py
COPY verify-files.py /verify-files.py
COPY kserve-entrypoint.sh /storage-initializer/scripts/initializer-entrypoint
COPY s3_downloader /opt/s3_downloader

RUN chmod +x /entrypoint.sh /adapter-stage.sh /adapter-reap.sh /adapter-subtree-sync.sh /check-size.sh /combine-ca.sh /progress-monitor.sh /storage-initializer/scripts/initializer-entrypoint /hf-download.sh /hf-verify.sh


RUN mkdir -p /cache/models && chown -R 1000:1000 /cache

WORKDIR /cache/models
USER 1000

ENTRYPOINT ["/entrypoint.sh"]