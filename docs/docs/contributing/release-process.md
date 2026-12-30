# Release Process

Overview of the AIM Engine release workflow.

## Versioning

AIM Engine follows [semantic versioning](https://semver.org/). The version is derived from git tags:

```bash
git describe --tags --abbrev=0  # e.g., v0.8.5
```

## Build Artifacts

### CRDs

Generate a consolidated CRDs file:

```bash
make crds
# Output: dist/crds.yaml
```

### Helm Chart

Generate the Helm chart from kustomize output:

```bash
make helm
# Output: dist/chart/
```

Package for distribution:

```bash
make helm-package
# Output: dist/aim-engine-<version>.tgz
```

### Container Image

```bash
make docker-build IMG=docker.io/amdenterpriseai/aim-engine:v0.8.5
make docker-push IMG=docker.io/amdenterpriseai/aim-engine:v0.8.5
```

## Distribution

A release (`vX.Y.Z`) or release candidate (`vX.Y.Z-rcN`) starts in one of two
ways:

- **Run workflow** on the `compile-release` workflow's Actions page, run from
  `main`, with the version. The run tags the `main` commit it runs on, then
  builds the version and syncs the docs itself, because a tag created by a
  workflow doesn't start other workflows.
- `make release VERSION=vX.Y.Z` from an up-to-date `main`, which tags `HEAD`
  and pushes the tag.

Both reject a version in any other format, a tag that already exists, and a
final version without a `CHANGELOG.md` section
(`hack/release/check-version.sh`). Pushing a tag by hand still works, and is
how `*int-test` tags are created. If a build fails after tagging, use **Re-run
failed jobs** on that run: the tag already exists, so a new run is rejected.

The `compile-release` workflow builds every `v*` and `*int-test` tag:

- for `vX.Y.Z` and `vX.Y.Z-rcN`, first runs `make downloader-lock-check`; a
  **Run workflow** run checks before it creates the tag (see "Artifact
  Downloader Lock" below)
- regenerates CRDs, then runs `make test-rbac-contract` before packaging or
  publishing Helm/CRD artifacts
- for `vX.Y.Z` tags, attaches `install.yaml`, `crds.yaml`, the Helm chart
  tarball, and the CRDs chart tarball to a draft GitHub Release
- pushes the `aim-engine-chart` and `aim-engine-crds-chart` charts to an OCI
  registry

The RBAC contract is static: it checks that the generated operator
ClusterRole has no wildcards, cannot write CustomResourceDefinitions, and can
only read AIMRuntimeConfig and AIMClusterRuntimeConfig.

Once a release has been tested and promoted to `docker.io/amdenterpriseai`,
the `publish-release` workflow publishes it:

```bash
gh workflow run publish-release --ref main -f version=vX.Y.Z
```

The workflow:

- checks that the operator and artifact-downloader images and both charts can
  be pulled anonymously from `docker.io/amdenterpriseai`, before changing
  anything public
- replaces the draft's internal notes with the version's `CHANGELOG.md` section
  (read from `main`) and the public install instructions, then publishes the
  release
- force-pushes the released chart and CRDs to the `artifacts` branch as a
  browseable mirror

Between releases, the `publish-main` workflow snapshots `main` on every commit
(when `vars.ACTIVATE_PUBLISH_MAIN_WORKFLOW == 'true'`). It pushes a chart
versioned `0.0.0-publish-main.<sha>` to the same OCI registry under the
`aim-engine-chart` name and force-pushes the rendered chart and CRDs to the
`publish-main` branch. This is for previewing `main` against consumer
integrations between releases — it is not a release channel.

The `publish-main` chart references a private DockerHub image and bakes
`manager.imagePullSecrets = [{name: dockerhub-regcred}]` into `values.yaml`.
Consumers must provision the secret themselves (the branch README has the details).

### Pushing charts locally

```bash
make helm-push-oci
```

## Artifact Downloader Lock

The artifact downloader image installs its Python packages from a hash-pinned
lock, `images/artifact-downloader/requirements.txt`, generated from
`requirements.in` with `uv` (installed by `mise install`). The lock moves to
current versions once per release cycle, right after a final release is
published, through a pull request. `main` then builds and tests the downloader
with it for the whole cycle, and the next release ships it unchanged.

### Refresh after each release

The `refresh-downloader-lock` workflow runs `make downloader-lock-upgrade` on
`main` and opens a pull request from `chore/downloader-lock-after-vX.Y.Z`
whose description lists every version change. Its checks run as on any other
pull request, including the live Hugging Face tests. Once it's merged,
`publish-main` builds the downloader with it. The workflow runs when
`publish-release` succeeds, every day, and from **Run workflow**:

- Each run refreshes after the newest published release. Release candidates
  never get a published GitHub release, so they never start a refresh.
- If a pull request from that branch exists, whether open, closed or merged,
  the run does nothing. Each release gets one refresh, and one closed on
  purpose stays closed.
- If no version moved, or the cooldown would lower a pin, the run opens
  nothing and says why in its log. The daily run tries again.

The workflow has two jobs. `resolve` runs `uv`, which downloads packages from
PyPI, so it has read-only access and no secrets, and passes the new lock on as
an artifact. `propose` commits that lock and opens the pull request, and runs
only `git` and `gh`. It uses a token of a GitHub App: a pull request opened
with the workflow's `GITHUB_TOKEN` starts no workflows, so its checks would
never run.

The App is owned by the organization and installed only on this repository.
It needs the repository permissions Contents and Pull requests, both read and
write, and no webhook. Store its Client ID in the repository secret
`PR_APP_CLIENT_ID` and a private key in the repository secret
`PR_APP_PRIVATE_KEY`. Until both are set, `propose` fails with an error that
names them; re-run the job once they are.

A patch release cut from `main` after the refresh is merged ships the
refreshed lock with less than a cycle on `main`. While a patch release is
expected, hold the refresh pull request until the patch is tagged. If it's
already merged, revert it on `main` before tagging the patch, and reapply it
afterwards.

Don't merge a refresh pull request during a release either: the release would
ship versions `main` hasn't tested. `make release-prep` warns when one is
open. Close it once the release is published; the refresh after that release
replaces it.

### Release preparation

A release ships the lock that `main` built and tested during the cycle, so
preparing a release never changes it:

- `make release-prep` runs `make downloader-lock-check` before it creates the
  release branch. It stops if the lock is out of date with `requirements.in`,
  or pins a version that has been yanked on PyPI. Fix the lock on `main`
  through a pull request, then run `make release-prep` again.
- A version can be yanked after release preparation, so `make release` and a
  **Run workflow** run check again before they create the tag, and
  `compile-release` checks every release and release candidate before it
  builds or pushes anything. If a check fails, fix the lock on `main` through
  a pull request, then tag a new release candidate: the final release must
  ship the packages the candidates were tested with. A tag pushed by hand is
  checked only by `compile-release`; if that check fails, nothing is built
  from the tag, so delete it (`git push origin --delete vX.Y.Z`) before
  tagging that version again.
- The release context's `downloader-lock.diff` shows how the lock moved since
  the previous release, for the release notes.
- The release pull request commits only `CHANGELOG.md`. Don't merge a lock
  change between a release candidate and its final release: the final must
  ship the packages the candidates were tested with.

### Changing the lock between releases

Apart from the refresh, the lock changes only on purpose, for example to take
a security fix: edit `requirements.in` and run `make downloader-lock`, which
keeps every other pin. Such a change gets less time on `main` before it ships,
so call it out in the release notes.

`make downloader-lock-upgrade` moves every package to the newest version
`requirements.in` allows, but skips files uploaded in the last 7 days
(`DOWNLOADER_LOCK_COOLDOWN`), so a broken or compromised release has time to be
yanked before it's locked for a cycle. Under the cooldown it lowers any pin
newer than the window. It fails when an `==` pin or `>=` floor in
`requirements.in` is satisfied only by uploads newer than the window, for
example after a deliberate edit took a fresh fix: `uv` reports the package as
filtered by `exclude-newer`. The refresh then fails every day, with an error
that names this cause, until those uploads are older than the window. Nothing
needs changing; the next run after that succeeds.
`uv run --script hack/lock-changes.py OLD NEW` lists
the version changes between two locks and exits 3 when a package was lowered,
and 1 or 2 when it or `uv` fails. The workflow runs the upgrade and this
comparison through `hack/refresh-downloader-lock.sh`, which skips the refresh
on 3 rather than downgrade, and fails on any other non-zero status.
`make downloader-lock` and
`make downloader-lock-check` have no cooldown, so a deliberate edit can take a
fresh fix and the check doesn't depend on the date.

`uv` keeps a version the lock already pins even after it's yanked, so
`make downloader-lock-check` also asks PyPI about every pin. To move off a
yanked version, exclude it in `requirements.in` (`name!=1.2.3`, or change its
`==` pin) and run `make downloader-lock`.

The lock targets use the system CA store (`uv pip compile --system-certs`), so
they also work behind a TLS-intercepting proxy whose CA is installed there.
They resolve from wheels only (`--no-build`), so resolving never runs a
package's build code.

## Third-Party Licenses

Generate license information for all dependencies:

```bash
make generate-licenses
# Output: third-party-licenses/
```

## Documentation

Regenerate all documentation:

```bash
make generate-docs  # CRD API reference + Helm values reference
```

## Next Steps

- [Development Setup](development-setup.md) — Build from source
- [Changelog](../changelog.md) — Release notes
