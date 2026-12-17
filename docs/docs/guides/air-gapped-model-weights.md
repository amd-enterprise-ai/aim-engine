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

`aimctl bundle ui` opens a full-screen interface over the same commands, on either side of the air gap. It takes the same flags as the other bundle commands:

```bash
aimctl bundle ui -C ./my-bundle                            # with network access
aimctl bundle ui -C ./my-bundle --context air-gapped -n team-a   # in the air-gapped environment
```

It needs an interactive terminal; in scripts, use the commands themselves.

### The screen

The interface follows the order of the work: choose the resources to deploy, see the model sources they need, then act on those. This is a bundle directory holding the `qwen3-32b` and `smollm2` samples, on the machine with network access, after resolving it and leaving `smollm2/` out:

```text
aimctl bundle two  ·  3 model sources · 93.3 GiB · 0/3 on disk
● huggingface.co · anonymous    ○ No cluster: load kubeconfig: …
 1 Resources (2 of 4)   2 Model sources (2)   3 Cluster (…)
     RESOURCE                                    NAMESPACE  MODEL SOURCES
  ●  qwen3-32b/                                             2 model sources
  ●    AIMClusterModel qwen3-32b  model.yaml     —          2
  ●    AIMService qwen3-32b-chat  service.yaml   —          —
  ○  smollm2/                                               left out
› ○    AIMClusterModel smollm2-135m  model.yaml  —          left out
  ○    AIMService smollm2-chat  service.yaml     —          left out
── Details ────────────────────────────────────────────── tab shows the activity
  AIMClusterModel smollm2-135m
  File           smollm2/model.yaml
  Left out       the Model sources tab and A skip it · space includes it
  Images         docker.io/amdenterpriseai/aim-dummy:0.3.0 · sha256:4a78dd85efb5 · 7 profiles
  Model sources  hf://HuggingFaceTB/SmolLM2-135M · the default download filter
2 of 4 resources included: A applies them, the Model sources tab lists what they need · a includes all
space include │ with Shift: R resolve · A apply │ ←/→ tabs · tab details/activity · …
```

The Model sources tab then lists only what `qwen3-32b` needs. Here the FP8 source is selected:

```text
 1 Resources (2 of 4)   2 Model sources (2)   3 Cluster (…)
     MODEL SOURCE        REVISION  FILES  SIZE      ON DISK    IN CLUSTER
  ○  Qwen/Qwen3-32B      9216db5   0/27   61.0 GiB  ○ missing  —
› ●  Qwen/Qwen3-32B-FP8  aa55da1   0/17   32.0 GiB  ○ missing  —
── Details ────────────────────────────────────────────── tab shows the activity
  Qwen/Qwen3-32B-FP8
  Source URI     hf://Qwen/Qwen3-32B-FP8
  Revision       aa55da1ecc13d006e8b8e4f54579b1ea8c3db2df
  Files          17 files, 32.0 GiB: exclude */*, the default download filter
  On disk        ○ missing: F fetches it
  Required by    AIMClusterModel qwen3-32b (profiles vllm-mi300x-fp8-tp1-latency, …)
1 selected: F, V and L act on them · a clears the selection
space select │ with Shift: R resolve · F fetch · V verify · L load │ ←/→ tabs · …
```

From the top:

- The header names the bundle and how much of it is on disk. Its second line shows whether the Hugging Face Hub (or `HF_ENDPOINT`) answers, and with which credentials, and which cluster context and namespace the interface is connected to, so you can tell which side of the air gap you are on.
- The tabs switch with `←`/`→` or `1`-`3`:
  - **Resources** shows the AIM resources in the bundle's YAML files as a tree of directories, files and resources, with the model sources each needs, or why `aimctl` cannot determine them. `●` marks an included resource, `○` one left out, and `◐` a directory or file partly included. `space` includes or leaves out the row under the cursor, with everything nested under it; `a` includes all or none.
  - **Model sources** lists the Hugging Face repositories the included resources need: the pinned revision, how many files are on disk, and the namespaces where an `AIMArtifact` already serves each one. `●` marks a selected model source: `space` selects one, `a` all or none.
  - **Cluster** lists the `AIMArtifact` resources in every namespace you may list, with their status, size, who created them and whether they serve a model source of the bundle.
- `›` marks the row under the cursor; move with `↑`/`↓` or `j`/`k`.
- The pane below shows the details of the row under the cursor. For a model source, **Required by** lists the resources and image profiles that use it, which tells you which sources the services you deploy need. `tab` switches the pane to the activity: the output of the running or last action.
- The last two lines say what the actions act on, and the keys of the current tab. Capital letters are Shift and the letter: `R` is Shift+R.

Leaving resources out only changes what the interface acts on; the YAML files and the lock file keep every resource. `R` always resolves the whole bundle.

### Prepare a bundle

Open the interface in the bundle directory on the machine with network access:

1. When the interface starts, it reads the bundle without network access, so resources that run an AIM image show `not resolved yet: R` until the bundle is resolved. Press `R` (Shift+R) to resolve: the activity pane shows the output of `aimctl bundle resolve`, and the tabs refresh when it ends. `U` resolves at the latest revisions, after asking.
2. In the Resources tab, leave out the resources you do not deploy with `space`: a whole directory at once, or single resources.
3. In the Model sources tab, select the model sources you need with `space`, using **Required by** to decide. Without a selection, the actions act on every model source the tab lists.
4. Press `F` to fetch them. The activity pane shows the transfer. `esc` asks to cancel it; pressing `F` again continues where it stopped.

Quit with `q`, and copy the bundle directory to the air-gapped side.

### Load a bundle

Open the interface on the air-gapped side with the context and namespace of the cluster, and leave out the resources you do not deploy, as on the other side:

1. Press `V` to verify the selected or listed model sources against the lock file.
2. Press `L` to load them. A form opens with the namespaces to load into (the current one by default, more separated by commas), the upload pod image (empty for the artifact downloader image), and whether to delete files an interrupted load left behind. `L` refuses model sources that are not complete on disk.
3. Press `A` to apply the included resources. The form asks for the namespace of namespaced resources, registry rewrites such as `docker.io=registry.internal:5000`, and whether to only validate with a dry run.
4. The **In cluster** column of the Model sources tab, and the Cluster tab, show the loaded artifacts. `r` reads the cluster again.

In a form, `tab` and `shift+tab` (or `↓` and `↑`) move between fields, `space` toggles a checkbox, `enter` runs the action and `esc` closes the form without running it. A form with an invalid value stays open and shows the error.

One action runs at a time. Quitting while it runs asks first, and cancels it.

### Keys

Capital letters are Shift and the letter: `R` is Shift+R.

| Key | Action |
|---|---|
| `↑`/`↓`, `j`/`k` | Move the cursor |
| `g`/`G` | First or last row |
| `←`/`→`, `1`-`3` | Switch tabs |
| `tab` | Show the details or the activity |
| `pgup`/`pgdn` | Scroll the activity |
| `space` | Include or leave out a resource or directory; select or unselect a model source |
| `a` | Include all resources, or none; select all model sources, or none |
| `R` | Resolve: pin the model sources of every resource in the lock file |
| `U` | Resolve at the latest revisions |
| `F` | Fetch the files of the selected or listed model sources |
| `V` | Verify the files against the lock file |
| `A` | Apply the included resources to the cluster |
| `L` | Load the selected or listed model sources into namespaces |
| `r` | Read the bundle, the cluster and the Hub again |
| `esc` | Cancel the running action, or close a form or the key list |
| `?` | List every key |
| `q` | Quit |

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
