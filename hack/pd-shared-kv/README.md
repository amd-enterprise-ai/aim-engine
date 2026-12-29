# Prefill/decode and a shared KV cache on AMD MI325X

This folder holds the largest KV-cache setups we ran on AMD MI325X GPUs with
Kubernetes, KServe and the AIM image, and what they showed: a shared KV store,
prefill/decode, and both together. All of them move the KV cache between pods over
RDMA. We ran them in December 2026 on two MI325X nodes (fabric-9 and fabric-10),
inside a vcluster.

- Image: `amdenterpriseai/aim-base:2026.42` (vLLM 0.35.0 for ROCm), unchanged
- Model: `Qwen/Qwen3-0.6B`
- KServe v0.20.0 (`LLMInferenceService`), Envoy Gateway 1.8 with Envoy AI Gateway
  1.0, llm-d endpoint picker

## Summary

- **All three setups work with the AIM image as shipped.** The KV moves over the
  RDMA rails, and the output matches a single pod.
- **Shared store (Mooncake):** a vLLM pod can load the KV of a prompt that another
  pod computed. For a 32k-token prompt, loading takes about 300 ms (about 13 GB/s),
  and computing it takes 370 ms.
- **Prefill/decode (NIXL):** one pod computes the prompt, a second pod pulls the KV
  straight from the first pod's GPU at about 45 GB/s and writes the answer. For a
  32k prompt, the first token arrives after 573 ms, through the gateway.
- **The model is too small to show a speed-up.** For a 0.6B model, computing a
  prompt costs about as much as moving its KV. These runs prove the setups work;
  they don't measure the gain. That needs a larger model under load (a 70B model
  in bf16 fits on one MI325X).
- **Prefill/decode with the store (`pd-store.yaml`):** the prefill pod uses vLLM's
  `MultiConnector` to run two connectors at once: NIXL to hand the KV to the
  decode pod, and Mooncake to load and save KV in the store. Decode doesn't talk
  to the store. P/D runs as fast as without the store, and a replaced prefill pod
  loads earlier prompts from the store instead of computing them.
- **Not through an AIMService yet.** All of them run as hand-written
  `LLMInferenceService`s that use the AIM image. An AIMService can't express
  any of them today.
- KV cache over TCP isn't worth it: it's slower than computing the prompt again.
  Only RDMA paths are here.

## Files

| File | What it creates |
|---|---|
| `store.yaml` | Mooncake master and the store pod (32 GB pool, no GPU) |
| `store-engines.yaml` | Two vLLM engines (AIM image) that share the store |
| `store-picker.yaml` | One InferencePool over both engines, an llm-d endpoint picker, and a gateway route by model name |
| `pd.yaml` | A prefill pod and a decode pod as one `LLMInferenceService`, with KServe's P/D router |
| `pd-store.yaml` | `pd.yaml` plus its own Mooncake master and store, used by the prefill pod |

## Setup 1: shared KV store (Mooncake)

```text
                 ai-gateway  --asks-->  endpoint picker (store-picker.yaml)
                     |
          +----------+----------+
          |                     |
      engine-a              engine-b           fabric-10, one GPU each
      rail 0                rail 3
          |                     |
          +------ RDMA ---------+
                     |
              mooncake-store                   fabric-9, no GPU, 32 GB pool,
                                               one NIC on rail 0 and one on rail 3
              mooncake-master                  any node, metadata only (TCP)
```

Each engine runs vLLM with `MooncakeStoreConnector`. After it computes a prompt,
it writes the prompt's KV blocks to the store. When an engine gets a prompt whose
blocks are already in the store, it reads them over RDMA instead of computing
them. The picker sends a request to the engine that already holds the prompt in
GPU memory, and to the other engine when that one is busy.

**The second engine loads what the first one computed** (median of 3, time to
first token):

| Prompt | Compute it | Load it from the store | Load speed |
|---|---|---|---|
| 1k tokens | 14 ms | 40 ms | 2.8 GB/s |
| 8k tokens | 47 ms | 95 ms | 9.8 GB/s |
| 32k tokens | 370 ms | 302 ms | 12.4 GB/s |

- The output matched every time.
- 120 s of reads and writes from both engines at once: 2,888 requests, no errors,
  no stalls.
- When KServe replaces an engine pod, the new pod finds the old pod's KV in the
  store.
- When the store pod is replaced, no request fails (with
  `kv_load_failure_policy: recompute`), but for about 30 s some requests wait 15
  to 23 s, and the new store starts empty.

**Through the gateway and the picker:** bursts of 24 requests that share a
29k-token prefix. To imitate busy engines, each engine ran at most 4 requests at
a time (`"max-num-seqs": 4` added to `AIM_ENGINE_ARGS`).

| Picker | Requests on the other engine | Median latency | Prompt tokens computed |
|---|---|---|---|
| prefix weight 3 (KServe's default) | 0 of 24 | 1.9 s | 120k |
| prefix weight 1, no store (same attention backend) | 7 to 11 of 24 | 1.2 to 1.3 s | 237k |
| prefix weight 1, with the store | 8 to 10 of 24 | 1.3 s | 120k |

- With KServe's default weights, every request stays on the engine that holds the
  prefix, however long its queue, and the other engine sits idle.
- With prefix weight 1, the other engine takes about a third of the requests, and
  the median latency drops by about a third.
- With the store, the other engine loads the prefix instead of computing it, so
  the GPUs compute half as many tokens. For this small model that saves no time,
  because loading costs about as much as computing.

## Setup 2: prefill/decode (NIXL)

```text
  client --> ai-gateway --asks--> P/D endpoint picker (made by KServe)
                 |
                 v
        decode pod, fabric-10, rail 0
          llm-d routing sidecar :8000 --1. prompt--> prefill pod, fabric-9, rail 0
          vLLM :8001 <------------2. KV over RDMA---  (computes the prompt)
          3. writes the answer
```

The gateway asks KServe's P/D picker for a decode pod and a prefill pod. The
routing sidecar in the decode pod sends the prompt to the prefill pod, which
computes its KV. The decode pod's vLLM then pulls that KV from the prefill GPU
into its own GPU over RDMA, and writes the answer.

**Time to first token** (median of 5, client inside the cluster):

| Prompt | One pod alone | P/D, no gateway | P/D through the gateway | KV moved | Transfer time |
|---|---|---|---|---|---|
| 1k tokens | 16 ms | 23 ms | 46 ms | 117 MB | 3.6 ms |
| 8k tokens | 51 ms | 76 ms | 116 ms | 940 MB | 22 ms |
| 32k tokens | 390 ms | 471 ms | 573 ms | 3.8 GB | 84 ms |

- Every request went through the prefill pod, and the KV went GPU to GPU over
  rail 0 (UCX `rc_mlx5`), at about 45 GB/s.
- The output matched one pod (15 of 15; the only differences were at bf16 ties).
- Over TCP the same transfer takes about 7 s for a 32k prompt.
- The gateway path adds 23 to 100 ms, growing with the prompt.
- On an idle pair, P/D is slower than one pod: it adds the transfer and an extra
  hop. P/D pays off under load, when it keeps long prompts off the GPUs that write
  answers. We didn't test that.

## Setup 3: prefill/decode with the shared store

```text
  client --> ai-gateway --asks--> P/D endpoint picker (made by KServe)
                 |
                 v
        decode pod, fabric-10, rail 0
          llm-d routing sidecar :8000 --1. prompt--> prefill pod, fabric-9
          vLLM :8001 <------3. KV over RDMA, rail 0--  rail 0 (NIXL), rail 3 (store)
          4. writes the answer                              |
                                                  2. loads / saves KV, rail 3
                                                            |
                                                  mooncake-store, fabric-10, rail 3
                                                  mooncake-master, any node (TCP)
```

This is setup 2 with a store behind the prefill pod. The prefill pod runs vLLM's
`MultiConnector` with NIXL first and Mooncake second, as in llm-d's Kimi-K3.1
guide. Before computing a prompt, prefill loads whatever part of it the store
holds. It saves every prompt it computes to the store, and decode pulls the KV
over NIXL as in setup 2. The store helps when there are several prefill replicas,
or after a prefill pod restarts or runs out of GPU memory for its prefix cache.

Rails decide the layout: with one pod per rail per node and only rails 0 and 3
free, the store sits on fabric-10 on rail 3. The prefill pod takes rail 0 for
NIXL and rail 3 for the store. Decode stays on NIXL only: it can't reach the
store, and KServe's picker always sends the prompt through prefill anyway.

**P/D is as fast as in setup 2** (median of 5, through the gateway, client inside
the cluster):

| Prompt | Setup 2 | Setup 3 | KV moved | Transfer time, setup 2 / setup 3 |
|---|---|---|---|---|
| 1k tokens | 46 ms | 44 ms | 117 to 125 MB | 3.6 / 3.6 ms |
| 8k tokens | 116 ms | 120 ms | 940 MB | 22 / 25 ms |
| 32k tokens | 573 ms | 584 ms | 3.8 GB | 84 / 90 ms |

- The output matched one pod (14 of 15; the one difference was a bf16 tie).
- In one run the prefill pod wrote 72 GB to the 32 GB store, with no failures;
  the store evicts the oldest blocks when it is 90 % full.

**A new prefill pod loads earlier prompts from the store.** We sent 9 new
prompts, replaced the prefill pod, and sent them again. Then we did the same but
replaced the decode pod too, so that decode had to pull the whole prompt again.
Time to first token through the gateway, not counting each new pod's first
loads (see below):

| Prompt | Computed by prefill | New prefill pod loads it, decode kept | New prefill pod loads it, new decode pod |
|---|---|---|---|
| 8k tokens | 119 ms | 131 to 142 ms | 149 to 167 ms |
| 32k tokens | 590 ms | 397 ms | 473 ms |

- Each time, the new prefill pod loaded every full 64-token block from the store
  (14.4 GB, no failures) and computed only the last partial block.
- When decode was kept, it still held the prompts in its GPU memory, so it pulled
  only the last block over NIXL. With a new decode pod, it pulled the whole prompt
  (3.8 GB at 32k): the KV that prefill had just loaded from the store.
- The output matched the first send in 16 of 18 requests; both differences were
  the same bf16 tie.
- For this small model the store helps only for long prompts: at 32k loading
  beats computing, at 8k it's slower (as in setup 1).
- A new pod's first two or three store loads took 0.7 to 1 s. The store isn't the
  cause: each of those requests compiled a new variant of the attention kernel
  (see "Things that bite").

## How to run it

You need:

1. **GPU nodes with RDMA rails.** For each rail, a Multus
   NetworkAttachmentDefinition (host-device or ipvlan L2; macvlan doesn't work)
   and the RDMA device plugin's `rdma/railN` resource, which allows one pod per
   rail per node. Pods need only the rail annotation, `rdma/railN` and the
   `IPC_LOCK` capability, running as root (see "Things that bite"): no
   privileged mode, no host network.
2. **Envoy Gateway 1.8 and Envoy AI Gateway 1.0**, with a Gateway `ai-gateway` in
   `envoy-gateway-system` and a 50 Mi client buffer (long prompts get HTTP 413
   otherwise). `../dependencies/helmfile.yaml.gotmpl` and
   `../dependencies/ai-gateway.yaml` install this.
3. **KServe v0.20.0** with `LLMInferenceService`.

Lines marked `# cluster` in the YAML files need changing on another cluster:

| Value here | What it is |
|---|---|
| `ml-ai-ubuntu-gpu-mi325x8-2048gb-fabric-9`, `-fabric-10` | Node names |
| `rdma-bench/rdma-rail0`, `aim-wilanzen-dev/kv-rail3` | The rails' network attachments (in a vcluster, these are in the host cluster) |
| `rdma/rail0`, `rdma/rail3` | The rails' device plugin resources |
| `mlx5_0`, `mlx5_3` | Each rail's RDMA device inside the pod |
| `0000:8b:00.0` in `pd.yaml` | The prefill GPU, claimed through DRA because fabric-9 has no `amd.com/gpu`. With the AMD device plugin, use `amd.com/gpu: 1` |

All the setups use rail 0 on both nodes, and a rail takes one pod per node, so
run one at a time, or move them to other rails.

**Setup 1:**

```bash
kubectl create namespace kv-cache
kubectl apply -f store.yaml
kubectl -n kv-cache wait --for=condition=Available deploy/mooncake-master deploy/mooncake-store --timeout=5m
kubectl apply -f store-engines.yaml -f store-picker.yaml
kubectl -n kv-cache wait --for=condition=Ready llminferenceservice/engine-a llminferenceservice/engine-b --timeout=20m
```

Check that engine-b loads from the store what engine-a computed:

```bash
kubectl -n kv-cache exec deploy/engine-a-kserve -c main -- python3 -c '
import json, time, urllib.request
body = json.dumps({"model": "Qwen/Qwen3-0.6B", "prompt": "hello " * 8000, "max_tokens": 1}).encode()
for url in ["http://127.0.0.1:8000", "http://engine-b-kserve-workload-svc:8000"]:
    urllib.request.urlopen(urllib.request.Request(url + "/v1/completions", body, {"content-type": "application/json"})).read()
    time.sleep(2)
'
kubectl -n kv-cache exec deploy/engine-b-kserve -c main -- curl -s localhost:8000/metrics | grep '^vllm:external_prefix_cache_hits_total'
```

On a fresh engine-b, the counter shows the prompt's tokens up to its last full
64-token block. The pause gives engine-a time to finish writing to the store.
Through the gateway, send the model name in the body:

```bash
kubectl -n envoy-gateway-system port-forward \
  $(kubectl -n envoy-gateway-system get svc -o name -l gateway.envoyproxy.io/owning-gateway-name=ai-gateway) 8080:80 &
curl -s localhost:8080/v1/completions -H 'content-type: application/json' \
  -d '{"model": "Qwen/Qwen3-0.6B", "prompt": "Hello", "max_tokens": 16}'
```

**Setup 2:**

```bash
kubectl create namespace kv-cache
kubectl apply -f pd.yaml
kubectl -n kv-cache wait --for=condition=Ready llminferenceservice/pd --timeout=20m
# with the gateway port-forward from setup 1
curl -s localhost:8080/kv-cache/pd/v1/completions -H 'content-type: application/json' \
  -d '{"model": "Qwen/Qwen3-0.6B", "prompt": "Hello", "max_tokens": 16}'
kubectl -n kv-cache exec deploy/pd-kserve -c main -- curl -s localhost:8001/metrics \
  | grep -E '^vllm:(nixl_bytes_transferred_sum|nixl_xfer_time_seconds_sum|external_prefix_cache_hits_total)'
```

To see which transport UCX picks, add `UCX_PROTO_INFO=y` to both pods' env; the
decode pod's log then shows `rc_mlx5` lanes for the KV.

**Setup 3:**

```bash
kubectl create namespace kv-cache
kubectl apply -f pd-store.yaml
kubectl -n kv-cache wait --for=condition=Available deploy/pd-mooncake-master deploy/pd-mooncake-store --timeout=5m
kubectl -n kv-cache wait --for=condition=Ready llminferenceservice/pd-store --timeout=20m
```

Check that a new prefill pod loads a prompt from the store (with the gateway
port-forward from setup 1):

```bash
body=$(python3 -c 'import json; print(json.dumps({"model": "Qwen/Qwen3-0.6B", "prompt": "hello " * 8000, "max_tokens": 1}))')
curl -s localhost:8080/kv-cache/pd-store/v1/completions -H 'content-type: application/json' -d "$body" > /dev/null
kubectl -n kv-cache delete $(kubectl -n kv-cache get pod -l llm-d.ai/role=prefill -o name)
kubectl -n kv-cache wait --for=condition=Ready pod -l llm-d.ai/role=prefill --timeout=10m
curl -s localhost:8080/kv-cache/pd-store/v1/completions -H 'content-type: application/json' -d "$body" > /dev/null
kubectl -n kv-cache exec deploy/pd-store-kserve-prefill -- curl -s localhost:8000/metrics | grep '^vllm:external_prefix_cache_hits_total'
```

The counter shows the prompt's tokens up to its last full 64-token block.

**Remove:** `kubectl delete -f pd.yaml`, `kubectl delete -f pd-store.yaml`, or
`kubectl delete -f store-picker.yaml -f store-engines.yaml -f store.yaml`.

## Things that bite

- **Don't edit a running service that holds a rail or a GPU.** KServe v0.20.0
  starts the new pod first, and it waits forever for the rail the old pod holds.
  Delete and apply again. (KServe v0.21.0 adds `spec.rolloutStrategy`.)
- **Pods that exchange KV must use the same rail number**, because rails don't
  reach each other. The store needs a NIC on every rail its engines use.
- **Pin each rail's RDMA device** (`UCX_NET_DEVICES`, Mooncake `device_name`).
  Pods see every Mellanox device.
- **vLLM must run as root, with `IPC_LOCK`.** Pods on these RKE2 nodes get a
  memlock limit of 8 MiB, and only `IPC_LOCK` lets UCX and Mooncake register
  more. A non-root process doesn't get the capability, even when the pod adds it.
  KServe's presets run vLLM as UID 2000 since kserve#6705 (on master, not in
  v0.22.0-rc1), and `runAsNonRoot: false` leaves that in place, hence
  `runAsUser: 0` in these files. Without it, UCX repeats `ibv_reg_mr(...)
  failed: Cannot allocate memory ... (current: 8192 kbytes)` and vLLM never
  becomes ready. Raising memlock in the nodes' container runtime would allow
  non-root; we haven't tried it.
- **From KServe v0.21.0, KServe's own vLLM command turns NIXL on for P/D only
  if `import nixl` works.** ROCm images ship the module as `nixl_rocm`, so P/D
  comes up Ready with no KV transfer. With that command, set
  `--kv-transfer-config` in `VLLM_ADDITIONAL_ARGS`. These files replace the
  command, so they aren't affected.
- **All engines on one store need the same `PYTHONHASHSEED`**, or their block keys
  differ and they never hit each other's KV.
- **Set `kv_load_failure_policy: recompute`.** With vLLM's default, a failed store
  read fails the request.
- **`mooncake_client` ignores SIGTERM**, so the store pod has a 5 s grace period.
- **P/D decode needs `AIM_PORT=8001`.** KServe's routing sidecar takes port 8000.
  A `port` in `AIM_ENGINE_ARGS` is overridden by AIM.
- **P/D needs KServe's storage initializer, with a 4 Gi limit.** The picker's
  tokenizer gets the model only through it, and the 1 Gi default runs out of
  memory. AIM then downloads the model a second time.
- **KServe's default picker weights pin a popular prefix to one pod.** Use prefix
  weight 1 (`store-picker.yaml`).
- **Any KV connector changes vLLM's attention backend on ROCm** (to AITER unified
  attention, about 20 % faster on long prompts here). Compare with and without a
  connector using the same `--attention-backend`, or the KV cache looks better
  than it is.
- **A new pod compiles that attention kernel on first use, about 0.7 s per
  variant.** A store hit or a local prefix hit leaves a short tail over a long
  context, which needs AITER's split-KV kernel with 16 to 128 segments; each
  segment count is a separate Triton compile, and startup compiles none of them.
  Triton's cache is in `$HOME`, an `emptyDir`, so every new pod starts cold. vLLM
  reports only the first compile per kernel; add `"jit-monitor-verbose": true` to
  `AIM_ENGINE_ARGS` to see them all. Sending prompts of about 0.6k, 1.1k, 2.1k
  and 4.2k tokens twice each before traffic compiles the single-request variants
  (avoid lengths of 64n+1 tokens, whose second send takes another path). Batched
  requests need more variants, so `TRITON_CACHE_DIR` on a volume that outlives
  the pod should be the better fix; we haven't tried it.
- **On AI Gateway 1.0 the picker fails closed.** While it's down, every request
  for its model gets HTTP 500.
- **Adding or removing an AIGatewayRoute restarts ai-gateway's Envoy pod**, which
  breaks a running port-forward.

## What's missing

- **AIMService:** it can't set `IPC_LOCK`, the rail annotation or DRA claims, and
  it refuses `spec.prefill` and `spec.router`, so there's no P/D and no KServe
  picker through AIM ("planned for a future release"). LLMInferenceServiceConfigs
  in `baseRefs`, as in `store-engines.yaml`, might carry the store settings;
  that's untested through an AIMService.
- **KServe v0.20.0:** no rollout setting. One pool and picker per
  `LLMInferenceService`, and each rail needs its own service, so the shared pool
  is built by hand.
- **llm-d:** the picker doesn't know about a shared store. It counts a prefix as
  cached only on the pod that computed it, so it treats a store load like a full
  recompute.
- **The store is a single pod.** Mooncake replication across store pods is
  untested.
- **Still to test:** a larger model under load, where these setups should pay off;
  more than one replica per role; a Triton cache on a volume, so new pods skip
  the attention compiles.
