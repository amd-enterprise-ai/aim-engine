<!--
Copyright © Advanced Micro Devices, Inc., or its affiliates.

SPDX-License-Identifier: MIT
-->

# Air-Gapped Model Weights

In a cluster without internet access, an `AIMArtifact` cannot download model weights from Hugging Face. The `aimctl` command-line tool prepares the weights on a machine with network access, and then loads them into the air-gapped cluster as `AIMArtifact` resources the controller treats as already downloaded. `AIMProfileCache` resources use these artifacts instead of starting a download Job.

This guide covers model weights only. Mirror the container images (the operator, the artifact downloader and the inference images) to a registry the cluster can reach, as described in [Private Registries](private-registries.md).

## Install aimctl

Build `aimctl` from a checkout of the AIM Engine repository:

```bash
make build-aimctl
./bin/aimctl version
```

`aimctl` reads your kubeconfig like `kubectl` does, and accepts the same `--kubeconfig`, `--context` and `-n/--namespace` flags.

## Bundles

A bundle is a directory of the AIM resource YAMLs you deploy, plus a cache with the weights their model sources need:

```text
my-bundle/
├── models.yaml                 # your AIM resources, in any layout
├── team-a/profiles.yaml
├── aim-bundle.lock.yaml        # written by "aimctl bundle resolve"
└── .aimctl/                    # the cache
    ├── hub/                    # weights, written by "aimctl bundle fetch"
    │   └── models--<org>--<repo>/
    │       ├── blobs/<checksum>
    │       ├── snapshots/<revision>/<file> -> ../../blobs/<checksum>
    │       └── refs/main
    └── metadata/               # what the Hub and registries answered
```

The bundle commands work on the bundle in the current directory, like `docker build` works on its context. Pass `-C DIR` (`--dir`) to use another one. The cache defaults to `.aimctl` inside the bundle directory; `--cache DIR` or the `AIMCTL_CACHE` environment variable puts it elsewhere, for example on a larger disk or shared by several bundles.

`aimctl` reads every `.yaml` and `.yml` file in the directory and its subdirectories, including multi-document files and `kind: List` documents. It skips hidden directories, the cache and the lock file.

### The cache

`hub/` has the layout of the Hugging Face hub cache: each file is stored once under its checksum in `blobs/`, and appears under its name in `snapshots/<revision>/` as a relative link. Hugging Face tools read it with `HF_HUB_CACHE=my-bundle/.aimctl/hub`. `aimctl` reads the blobs themselves, so a copy that lost its links still works for `verify` and `load`.

`metadata/` keeps the answers that are slow to get: the files of each Hugging Face commit, and the profiles of each image digest. They never change, so `resolve` reads each one once. It also keeps which commit each branch, and which digest each image tag, pointed to; `resolve` looks those up again only with `--update`.

### Which model sources a bundle needs

`aimctl` derives the model sources the same way the controller does:

| Resource | Model sources |
|---|---|
| `AIMModel` / `AIMClusterModel` with `spec.modelId` | The model's effective source, `hf://<modelId>` unless `spec.modelSources` says otherwise |
| `AIMModel` / `AIMClusterModel` with `spec.image` | The model sources of the profiles inside the image, read from its registry |
| `AIMModel` / `AIMClusterModel` with `spec.profiles` | `spec.profiles.overrides.modelSources` |
| `AIMProfileSet` / `AIMClusterProfileSet` | `spec.overrides.modelSources` |
| `AIMClusterModelSource` | Each entry of `spec.models`, as the `AIMClusterModel` the controller builds from it, and each image `spec.images` and `spec.filters` select, as an image model |
| `AIMProfile` / `AIMClusterProfile` | `spec.modelSources` |

### Image models

The profiles of an image model are YAML files inside the image, under `/workspace/aim-runtime/profiles/$AIM_ID` and `/workspace/aim-runtime/profiles/general`. In a cluster the controller reads them with a discovery Job. `aimctl bundle resolve` reads the same files from the image's registry instead, and derives the same model sources from them: one per distinct model and download filter. The details of each source list the profiles that use it, for example the FP8 profiles of an image that also ships BF16 ones, so you can fetch only the sources of the profiles you deploy.

`aimctl` reads only the image layers whose build step writes the profiles directory, which are usually a few kilobytes. When the image's history names no such layer, it reads every layer, which downloads the whole image. For `AIMClusterModelSource` filters with version ranges it lists the repository's tags as the controller does. Private registries use the credentials of `docker login` or `podman login`.

The lock file records each image's digest, its `AIM_ID` and the model sources of its profiles, and the tags each filter selected, so the air-gapped side resolves image models without registry access. Rerunning `resolve` keeps them; `--update` looks the tags up again, and reads the profiles of the images whose digest changed. Mirroring the images themselves stays a separate step.

The files of each source are those its `downloadFilter` selects, or, without one, those the `AIMClusterRuntimeConfig` named `default` in the bundle selects through `spec.storage.downloadFilter`. Without either, the default for `hf://` sources applies: files at the top level of the repository only. Sources with the same URI and the same filter are fetched once.

`aimctl` reports the resources whose model sources it cannot determine from the YAML alone, and leaves them out:

- Models the controller makes no profiles for, such as image models with `spec.modelSources` or with `spec.discovery.extractMetadata: false`, and models with only `spec.modelSources`.
- Images that cannot be read from their registry, with the registry's error.
- Derivations without `overrides.modelSources`. They copy the model sources of the profiles they derive from, so add those profiles to the bundle, or set the override.
- Sources other than `hf://`, such as `s3://`. Use `aimctl artifact sideload` for those (see [Sideloading a single directory](#sideloading-a-single-directory)).

### The lock file

`aimctl bundle resolve` pins every source at a Hugging Face revision and records each file with its size and checksum in `aim-bundle.lock.yaml`:

```yaml
apiVersion: aimctl.eai.amd.com/v1alpha1
kind: BundleLock
resolvedAt: "2026-12-17T11:20:58Z"
sources:
- modelId: HuggingFaceTB/SmolLM2-135M
  sourceUri: hf://HuggingFaceTB/SmolLM2-135M
  revision: 93efa2f097d58c2a74874c7e644dbc9b0cee75a2
  fileFilter:
    exclude:
    - '*/*'
  totalBytes: 272445324
  files:
  - path: config.json
    size: 704
    gitSha1: ccf3dac2f33905d152adbdf3886b5e38a4eb7579
  - path: model.safetensors
    size: 269060552
    sha256: 80521b40281d6ce74e35c9282c22539e75aa0ac8578892b2a59955ef78d55da1
  requiredBy:
  - AIMModel smollm2-135m
```

Large files stored in Git LFS have a `sha256`; small files have the Git blob SHA-1 (`gitSha1`) Hugging Face reports. A `downloadFilter` set on the source itself is recorded as `downloadFilter`; `fileFilter` is the filter that selected the files. Rerunning `resolve` keeps the pinned revisions; pass `--update` to move every source to its latest revision.

## Prepare the bundle (with network access)

Put your AIM resource YAMLs in a directory, then resolve and fetch:

```bash
cd my-bundle
aimctl bundle resolve
aimctl bundle fetch
aimctl bundle status
```

`fetch` downloads every file of the lock file into the cache, checking each file's checksum. An interrupted download resumes where it stopped, and files already present are not downloaded again. Pass model IDs or source URIs to fetch only some sources, and `--parallel` to change how many files download at a time.

### Reusing the Hugging Face cache

Files you already downloaded with Hugging Face tools are not downloaded again. `fetch` looks for the hub cache the way those tools do: `HF_HUB_CACHE`, else `HF_HOME/hub`, else `~/.cache/huggingface/hub`. When that cache has one of the bundle's repositories, `fetch` says which cache it uses and why:

```text
  Taking the files the Hugging Face cache /home/me/.cache/huggingface/hub already has (the default location of the Hugging Face tools); --no-hf-cache downloads every file.
```

A file is taken from there only when its checksum matches the lock file. It is hard-linked when both caches are on the same file system, so it takes no extra space, and copied otherwise. Pass `--hf-cache DIR` to take files from another hub cache, such as the cache of another bundle, or `--no-hf-cache` to download every file.

For gated or private repositories, set `HF_TOKEN` (or `HUGGING_FACE_HUB_TOKEN`, or log in with `hf auth login`). `HF_ENDPOINT` points `aimctl` at a Hugging Face mirror.

Copy the whole directory, including the lock file and the `.aimctl` cache, to the air-gapped side, or the cache too when `--cache` put it elsewhere. Copy with a tool that keeps links, such as `tar` or `rsync -a`, so Hugging Face tools can still read the snapshots there.

## Load the bundle (air-gapped)

```bash
cd my-bundle
aimctl bundle verify
aimctl bundle apply -n team-a --rewrite-registry docker.io=registry.internal:5000
aimctl bundle load --namespaces team-a,team-b
```

- `verify` checks every file against the lock file. `--remove-corrupt` deletes the files that do not match, so `fetch` downloads them again.
- `apply` creates or updates the bundle's resources with server-side apply, putting namespaced resources in `--namespace`. `--rewrite-registry FROM=TO` pulls images of registry `FROM` from `TO` instead. It rewrites image references in the resources, and the registry of `AIMClusterModelSource` resources. `--dry-run` validates the resources with the API server without changing anything.
- `load` sideloads every model source into each namespace as an `AIMArtifact`. It skips a source when a `Ready` artifact already serves it in that namespace.

A sideloaded artifact has the `sourceUri` and `downloadFilter` of its model source, and no owner. An `AIMProfileCache` in `Shared` mode that needs that model source adopts it, whatever its name, and the controller starts no download Job.

### How load works

For each source and namespace, `load`:

1. Creates the `AIMArtifact` with the `aim.eai.amd.com/reconciliation-paused` annotation, so the controller does not start a download, and creates its cache PVC with the size, labels and storage class the controller would use.
2. Starts an upload pod that mounts the PVC, and copies the files into it.
3. Checks the files in the PVC, removes the upload pod, marks the artifact `Ready` and removes the pause annotation.
4. Waits until the controller has adopted the PVC.

The upload pod runs the artifact downloader image the operator uses. Pass `--image` when the cluster pulls it from elsewhere. Rerunning `load` after an interruption continues with the same artifact; `--clean` deletes files left in the PVC by the interrupted run first.

## The interactive interface

`aimctl bundle ui` opens a full-screen interface over the same steps, on either side of the air gap:

```bash
aimctl bundle ui -C ./my-bundle --context air-gapped -n team-a
```

- The **Sources** tab lists the bundle's model sources: the pinned revision, how much is on disk, and the namespaces where an `AIMArtifact` already serves each one.
- The **Resources** tab lists the AIM resources in the YAML files, with the model sources each needs, or why `aimctl` cannot determine them.
- The **Cluster** tab lists the `AIMArtifact` resources in every namespace you may list, with their status, cache PVC, conditions and whether they serve a model source of the bundle.

Select model sources with `space`. `R` resolves, `F` fetches, `V` verifies, `A` applies and `L` loads, each running the `aimctl bundle` command of the same name on the selection, or on every source when nothing is selected. Apply and load open a form for the namespaces, registry rewrites and other options first. The bottom pane shows the command's output while it runs; `esc` cancels it, and running the action again continues where it stopped. `?` lists every key.

The header shows whether the Hugging Face Hub (or `HF_ENDPOINT`) answers and which cluster the interface is connected to, so you can tell at a glance which side of the air gap you are on.

## Sideloading a single directory

`aimctl artifact sideload` loads a directory of model files without a bundle, for example weights from S3 or a fine-tuning run:

```bash
hf download Qwen/Qwen3-0.6B --local-dir ./qwen3-0-6b
aimctl artifact sideload qwen3-0-6b -n team-a \
  --source-uri hf://Qwen/Qwen3-0.6B --from ./qwen3-0-6b
```

The `--source-uri` must equal the `sourceUri` of the model source the artifact should serve. `aimctl artifact prepare`, `upload` and `finalize` run the same steps one at a time, for when the files reach the PVC another way.

## Troubleshooting

**`load` says a serving artifact is not Ready.** An earlier artifact for the same source failed, typically a download the controller tried before the bundle was loaded. `load` still creates the sideloaded artifact, which profile caches prefer because it is `Ready`. Delete the failed artifact once the services are running.

**The upload pod cannot pull its image.** Mirror the artifact downloader image (see [Private Registries](private-registries.md)) or pass `--image`.

**An `AIMModel` stays `NotAvailable` after `load`.** The weights are not the cause: check the model's `Ready` condition. A model with `spec.modelId` needs a profile-generation fallback that matches the cluster's accelerators, see [Model profile-generation fallbacks](../concepts/runtime-config.md#model-profile-generation-fallbacks).

## Next Steps

- [Model Caching](model-caching.md) — How profile caches and artifacts relate
- [Naming and Label Conventions](../reference/naming-and-labels.md) — Labels and annotations of sideloaded artifacts
