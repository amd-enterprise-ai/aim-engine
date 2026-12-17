<!--
Copyright © Advanced Micro Devices, Inc., or its affiliates.

SPDX-License-Identifier: MIT
-->

# Guides

Task-oriented walkthroughs for common workflows.

- [Deploying Services](deploying-services.md) — Resolution shapes, scaling, routing, caching
- [Model Catalog](model-catalog.md) — Browse, apply, and auto-discover models
- [Fine-Tuned Models](fine-tuned-models.md) — Derive deployable profiles from a published AIM model
- [Custom Models](custom-models.md) — Derive deployable profiles from a base image + custom weights
- [Scaling and Autoscaling](scaling-and-autoscaling.md) — Replicas, KEDA, custom metrics
- [Model Caching](model-caching.md) — Cache modes and download protocols
- [Air-Gapped Model Weights](air-gapped-model-weights.md) — Prepare model weights with network access and load them into an air-gapped cluster with `aimctl`
- [LoRA Adapters](lora-adapters.md) — Serve LoRA adapters on top of a base model
- [Routing and Ingress](routing-and-ingress.md) — Gateway API patterns and path templates
- [Private Registries](private-registries.md) — Authentication for HuggingFace, S3, and OCI
- [Multi-Tenancy](multi-tenancy.md) — Namespace isolation patterns
- [Restricted Pod Security](restricted-pod-security.md): Run inference pods as non-root under Pod Security `restricted`
- [Bring Your Own KServe](bring-your-own-kserve.md) — Reference AIM-projected runtimes from your own InferenceService
