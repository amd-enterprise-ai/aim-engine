# Air-gapped bundle samples

These sample bundles exercise `aimctl bundle`, which prepares model weights on a
machine with network access and loads them into a cluster without it. The
[air-gapped model weights guide](../../../docs/docs/guides/air-gapped-model-weights.md)
explains the commands; this README walks through testing them.

`aimctl` is only on the `feature/air-gapped-model-weights` branch: it is in no
release, so build it from that branch first.

| Directory | What it shows | Weights to fetch |
| --- | --- | --- |
| `smollm2/` | Quick start. An image model with a CPU profile and a service for it, so the whole flow runs on kind. | 260 MiB |
| `qwen3-32b/` | A production AIM image. Its profiles need two model sources; the service needs only the FP8 one. Needs an AMD Instinct GPU to serve. | 32 GiB (of 93 GiB) |
| `catalog/` | An `AIMClusterModelSource` whose filter selects three image tags, which share one model source. | 260 MiB |
| `unresolved/` | How `resolve` reports the resources whose model sources it cannot bundle. | none needed |

## Build aimctl

You need Git and [mise](https://mise.jdx.dev), which installs the Go version and
tools the repository pins.

```bash
git clone https://github.com/amd-enterprise-ai/aim-engine.git
cd aim-engine
git checkout feature/air-gapped-model-weights
git fetch --tags
mise install
mise exec -- make build-aimctl
export PATH="$PWD/bin:$PATH"
aimctl version
```

`aimctl version` prints the newest release tag and the artifact downloader
image that `aimctl bundle load` runs its upload pod with:

```text
aimctl v0.2.8
default artifact downloader image docker.io/amdenterpriseai/aim-artifact-downloader:v0.2.8
```

The build names that image after the newest Git tag, which is why the
instructions fetch the tags. If it says `none`, or names a tag that is not
published, build with the image set:

```bash
mise exec -- make build-aimctl ARTIFACT_DOWNLOADER_IMG=docker.io/amdenterpriseai/aim-artifact-downloader:v0.2.8
```

To run `aimctl` on another machine, such as the air-gapped side, build for its
platform and copy `bin/aimctl` there, for example
`GOOS=linux GOARCH=amd64 mise exec -- make build-aimctl`.

## The operator

`aimctl bundle load` creates `AIMArtifact` resources that the AIM Engine
operator adopts instead of downloading. This branch does not change how the
operator handles artifacts, so a released operator from v0.2.8 on should work;
`aimctl` has been tested against an operator built from this branch.

To try the samples on a local kind cluster, run the operator from this branch:

```bash
mise exec -- make kind-create   # once: kind cluster with AIM Engine's dependencies
mise exec -- make watch         # in its own terminal: the operator, rebuilt on changes
```

For a GPU cluster, install a released AIM Engine as the
[installation guide](../../../docs/docs/getting-started/installation.md)
describes, or build the operator from this branch and install it with its chart:

```bash
IMG=<your-registry>/aim-engine:air-gapped
mise exec -- make docker-build docker-push IMG="$IMG"
mise exec -- make crds helm IMG="$IMG"
kubectl apply --server-side -f dist/crds.yaml
helm upgrade --install aim-engine ./dist/chart --namespace aim-system --create-namespace
git checkout config/manager   # make helm writes the image into the kustomization
```

## Work on a copy

`resolve` writes `aim-bundle.lock.yaml` into the bundle directory, and `fetch`
writes the weights into its `.aimctl/` cache. Copy an example out of the
repository so those stay out of your checkout:

```bash
mkdir -p ~/bundles
cp -r config/samples/air-gapped/{smollm2,qwen3-32b,catalog,unresolved} ~/bundles/
```

The bundle commands work on the bundle in the current directory; `-C DIR`
selects another one.

## 1. Quick start: SmolLM2

### Prepare the bundle

```bash
cd ~/bundles/smollm2
aimctl bundle resolve
aimctl bundle fetch
aimctl bundle status
```

- `resolve` reads the profiles inside the `aim-dummy` image from Docker Hub
  (one layer of 1.5 KiB), and pins one model source:
  `HuggingFaceTB/SmolLM2-135M`, 10 files, 259.8 MiB. The lock file lists the
  image's seven profiles that use it, under `images`.
- Run `aimctl bundle resolve` again: it reports `all from the cache` and
  contacts neither Docker Hub nor Hugging Face. `--update` looks the tag and
  the branch up again.
- `fetch` downloads the files into `.aimctl/hub/`, in the layout of the
  Hugging Face hub cache. If your own Hugging Face cache already has
  SmolLM2-135M, `fetch` says so and takes the files from there instead.
- `status` reports the source as complete.

### Load it into the cluster

Use a namespace for the samples:

```bash
kubectl create namespace aim-models
aimctl bundle verify
aimctl bundle load -n aim-models
aimctl bundle apply -n aim-models
```

- `verify` checks every file against the checksums in the lock file.
- `load` creates an `AIMArtifact` for the model source, copies the files into
  its PVC through an upload pod, and marks it `Ready`.
- `apply` creates the `AIMClusterModel` and the `AIMService`.

Here `load` runs before `apply`. A kind cluster has internet access, so a
service applied first would start a download before the weights are loaded;
in an air-gapped cluster that download fails, and the service uses the loaded
artifact once it is there.

### Check the result

```bash
kubectl get aimservice smollm2-chat -n aim-models
kubectl get aimartifacts -n aim-models \
  -o custom-columns='NAME:.metadata.name,STATUS:.status.status,SIDELOADED-BY:.metadata.annotations.aim\.eai\.amd\.com/sideloaded-by'
kubectl get jobs -n aim-models
```

The service reaches `Running` with a CPU profile. The artifact is `Ready` and
sideloaded by `aimctl`, and there is no download Job: the service's profile
cache adopted the loaded weights.

`aimctl bundle ui -n aim-models` shows the same in one place: the Model
sources tab lists the source as complete on disk and served in `aim-models`,
and the Cluster tab lists the artifact. You can also run the whole load from there:
`V` verifies, `L` opens a form for the namespaces to load into, and `A` one for
the namespace to apply the resources in.

## 2. Qwen3-32B on an AMD Instinct GPU

This example needs a cluster with AMD Instinct GPUs, 32 GiB of free disk on
each side, and a storage class that can provision a PVC of that size. The
service asks for one MI300X; edit `acceleratorModel` in `service.yaml` for
MI325X, MI350X or MI355X.

### Prepare the bundle

```bash
cd ~/bundles/qwen3-32b
aimctl bundle resolve
```

The image's profiles need two model sources:

```text
  MODEL SOURCE        REVISION  FILES  SIZE      FILES SELECTED BY
  Qwen/Qwen3-32B      9216db5   27     61.0 GiB  exclude [*/*]
  Qwen/Qwen3-32B-FP8  aa55da1   17     32.0 GiB  exclude [*/*]
```

The `requiredBy` entries in `aim-bundle.lock.yaml`, or the details of each
source in `aimctl bundle ui`, list the profiles that use each one: the BF16
profiles use `Qwen/Qwen3-32B`, the FP8 profiles `Qwen/Qwen3-32B-FP8`. The
service selects an FP8 profile, so fetch only that source:

```bash
aimctl bundle fetch Qwen/Qwen3-32B-FP8
aimctl bundle status
```

`status` shows `Qwen/Qwen3-32B-FP8` complete and `Qwen/Qwen3-32B` missing,
which is expected. An interrupted `fetch` resumes where it stopped when you run
it again.

To do the same in the interactive interface, run `aimctl bundle ui` in the
bundle directory. It takes keys only, not mouse clicks, and capital letters are
Shift and the letter:

1. The interface opens on the Resources tab, which lists `AIMClusterModel
   qwen3-32b` and `AIMService qwen3-32b-chat`. If you have not run `aimctl
   bundle resolve` yet, the model shows `not resolved yet: R`: the interface
   reads the bundle without network access when it starts. Press `R`
   (Shift+R) to resolve it.
2. Press `2` for the Model sources tab, which lists both model sources. Move
   to `Qwen/Qwen3-32B-FP8` with `↓`; the details pane lists the FP8 profiles
   under **Required by**.
3. Press `space` to select it. The status line reads
   `1 selected: F, V and L act on them`.
4. Press `F` (Shift+F). The activity pane shows the download; `esc` cancels
   it, and `F` continues it.

To try choosing resources, copy several examples into one directory from the
repository root, with
`mkdir -p ~/bundles/two && cp -r config/samples/air-gapped/{qwen3-32b,smollm2} ~/bundles/two/`,
and run `aimctl bundle ui -C ~/bundles/two`. The Resources tab shows each
example as a directory: `space` on `smollm2/` leaves its
resources out, and the Model sources tab then lists only the Qwen sources.
`A` applies only the included resources.

The [guide](../../../docs/docs/guides/air-gapped-model-weights.md#the-interactive-interface)
shows the screen and every key.

### Load it into the cluster

The cluster must be able to pull the `aim-qwen-qwen3-32b:0.13.0` image. In an
air-gapped cluster, mirror it to your registry and add
`--rewrite-registry docker.io=<your-registry>` to `apply`.

```bash
kubectl create namespace aim-models --dry-run=client -o yaml | kubectl apply -f -
aimctl bundle verify Qwen/Qwen3-32B-FP8
aimctl bundle load Qwen/Qwen3-32B-FP8 -n aim-models
aimctl bundle apply -n aim-models
```

Naming the source makes `verify` and `load` skip the BF16 source you did not
fetch.

### Check the result

```bash
kubectl get aimservice qwen3-32b-chat -n aim-models
kubectl get jobs -n aim-models
```

The `PROFILE` column shows an FP8 profile for your GPU, such as
`vllm-mi300x-fp8-tp1-latency`, and there is no download Job. Loading the
model into the GPU takes several minutes before the service is `Running`.

## 3. A model catalog

```bash
cd ~/bundles/catalog
aimctl bundle resolve
aimctl bundle fetch --hf-cache ~/bundles/smollm2/.aimctl/hub
```

- `resolve` lists the tags of `amdenterpriseai/aim-dummy` the way the
  controller does, keeps those the filter `>=0.2.1 <0.4.0` selects (0.2.1,
  0.2.2 and 0.3.0), and reads the profiles of each. All three serve the same
  model source, so the bundle has one. The lock file records the tags under
  `imageLists`; `--update` lists them again.
- `--hf-cache` points `fetch` at the cache of the SmolLM2 bundle, which is also
  a Hugging Face hub cache. It reports `Took 10 files, 259.8 MiB` and downloads
  nothing. On the same file system the files are hard links, so they take no
  extra space. Without the flag, `fetch` uses your own Hugging Face cache, and
  `--no-hf-cache` downloads every file.

## 4. What resolve cannot bundle

```bash
cd ~/bundles/unresolved
aimctl bundle resolve
```

`resolve` pins the one model it can, and lists each of the others with the
reason:

| Resource | Reason |
| --- | --- |
| `AIMModel missing-tag` | The registry has no tag `9.9.9`, so the image cannot be read. |
| `AIMModel no-discovery` | `spec.discovery.extractMetadata` is false, so the controller makes no profiles from the image. |
| `AIMModel runtime-base` | A base image: its profiles name no model, and the models derived from it name the weights. |
| `AIMProfileSet mi325x-variants` | It copies the model sources of profiles that are not in the bundle; set `spec.overrides.modelSources`, or add those profiles. |
| `AIMModel custom-from-s3` | The weights are in S3; only `hf://` sources can be bundled. Use `aimctl artifact sideload` for them. |

## Use the cache with Hugging Face tools

The `.aimctl/hub` directory is a Hugging Face hub cache, so Hugging Face tools
read the fetched weights without network access:

```bash
HF_HUB_CACHE=~/bundles/smollm2/.aimctl/hub HF_HUB_OFFLINE=1 \
  python -c "from huggingface_hub import snapshot_download; print(snapshot_download('HuggingFaceTB/SmolLM2-135M'))"
```

## Clean up

```bash
kubectl delete namespace aim-models
kubectl delete aimclustermodel smollm2-135m qwen3-32b --ignore-not-found
rm -rf ~/bundles
```

`apply` creates the `AIMClusterModel` resources cluster-wide, so deleting the
namespace leaves them.
