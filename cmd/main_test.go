// MIT License
//
// Copyright (c) 2026 Advanced Micro Devices, Inc.
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.

package main

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/discovery"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/serving"
)

// cacheSyncTimeout bounds how long each controller waits for its watches to
// sync. A watch on a kind or version the API server does not serve never syncs,
// so its controller fails within this window and the manager stops with an error.
const cacheSyncTimeout = 10 * time.Second

// TestManagerStartsWithAllControllers starts the manager with every controller
// against the generated CRDs and fails if any controller cannot start, on a
// cluster that serves resource.k8s.io/v1 and on one that does not.
func TestManagerStartsWithAllControllers(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a control plane; skipped in -short mode")
	}
	ctrl.SetLogger(zap.New())

	for _, tc := range []struct {
		name          string
		runtimeConfig string
		draAPIServed  bool
	}{
		{name: "DRA API served", draAPIServed: true},
		{name: "DRA API not served", runtimeConfig: "resource.k8s.io/v1=false", draAPIServed: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := &envtest.Environment{
				CRDDirectoryPaths: []string{
					filepath.Join("..", "config", "crd", "bases"),
					moduleCRDDir(t, "github.com/kserve/kserve", "config/crd/full"),
					moduleCRDDir(t, "github.com/kserve/kserve", "config/crd/full/llmisvc"),
					moduleCRDDir(t, "sigs.k8s.io/gateway-api", "config/crd/standard"),
				},
				ErrorIfCRDPathMissing: true,
			}
			if tc.runtimeConfig != "" {
				env.ControlPlane.GetAPIServer().Configure().Set("runtime-config", tc.runtimeConfig)
			}
			cfg, err := env.Start()
			if err != nil {
				t.Fatalf("start envtest control plane (make test sets KUBEBUILDER_ASSETS): %v", err)
			}
			t.Cleanup(func() {
				if err := env.Stop(); err != nil {
					t.Errorf("stop envtest control plane: %v", err)
				}
			})

			discoveryClient, err := discovery.NewDiscoveryClientForConfig(cfg)
			if err != nil {
				t.Fatalf("create discovery client: %v", err)
			}
			draAPIServed, err := utils.DRAAPIServed(discoveryClient)
			if err != nil {
				t.Fatalf("detect DRA API: %v", err)
			}
			if draAPIServed != tc.draAPIServed {
				t.Fatalf("DRAAPIServed() = %v, want %v", draAPIServed, tc.draAPIServed)
			}

			mgr, err := ctrl.NewManager(cfg, ctrl.Options{
				Scheme:  scheme,
				Cache:   cacheOptions(draAPIServed),
				Metrics: metricsserver.Options{BindAddress: "0"},
				// Controller names are unique per process, and each case starts a manager.
				Controller: config.Controller{CacheSyncTimeout: cacheSyncTimeout, SkipNameValidation: ptr.To(true)},
			})
			if err != nil {
				t.Fatalf("create manager: %v", err)
			}
			// KServe's full CRDs include LLMInferenceService and LLMInferenceServiceConfig,
			// so the LLMInferenceService watches are started too.
			llmInferenceService := serving.LLMInferenceServiceSupport{Enabled: true, KServeNamespace: "kserve-system"}
			if err := setupControllers(mgr, aimv1alpha2.RuntimeProjectionModeDefault, llmInferenceService, draAPIServed); err != nil {
				t.Fatalf("set up controllers: %v", err)
			}

			// Start returns nil once the context ends, or an error as soon as a
			// controller fails to start.
			ctx, cancel := context.WithTimeout(context.Background(), cacheSyncTimeout+5*time.Second)
			defer cancel()
			if err := mgr.Start(ctx); err != nil {
				t.Fatalf("manager failed to start: %v", err)
			}
		})
	}
}

// moduleCRDDir returns a CRD directory shipped in a Go module dependency, for
// the third-party kinds (KServe, Gateway API) the controllers watch.
func moduleCRDDir(t *testing.T, module, dir string) string {
	t.Helper()
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", module).Output()
	if err != nil {
		t.Fatalf("locate module %s: %v", module, err)
	}
	return filepath.Join(strings.TrimSpace(string(out)), dir)
}
