// MIT License
//
// Copyright (c) 2025 Advanced Micro Devices, Inc.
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
	"crypto/tls"
	"flag"
	"fmt"
	"os"

	"go.uber.org/zap/zapcore"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"

	sharedcontroller "github.com/amd-enterprise-ai/aim-engine/internal/controller"
	v1alpha1controller "github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/controller"
	v1alpha2controller "github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/controller"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	kservev1alpha1 "github.com/kserve/kserve/pkg/apis/serving/v1alpha1"
	kservev1alpha2 "github.com/kserve/kserve/pkg/apis/serving/v1alpha2"
	kservev1beta1 "github.com/kserve/kserve/pkg/apis/serving/v1beta1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	gatewayapiv1 "sigs.k8s.io/gateway-api/apis/v1"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	"github.com/amd-enterprise-ai/aim-engine/internal/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimservice"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/serving"
	// +kubebuilder:scaffold:imports
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))

	utilruntime.Must(aimv1alpha1.AddToScheme(scheme))
	utilruntime.Must(aimv1alpha2.AddToScheme(scheme))

	// Register Gateway API schemes
	utilruntime.Must(gatewayapiv1.Install(scheme))

	// Register KServe schemes
	utilruntime.Must(kservev1alpha1.AddToScheme(scheme))
	utilruntime.Must(kservev1alpha2.AddToScheme(scheme))
	utilruntime.Must(kservev1beta1.AddToScheme(scheme))

	// +kubebuilder:scaffold:scheme
}

func main() {
	var metricsAddr string
	var metricsCertPath, metricsCertName, metricsCertKey string
	var webhookCertPath, webhookCertName, webhookCertKey string
	var enableLeaderElection bool
	var probeAddr string
	var secureMetrics bool
	var enableHTTP2 bool
	var runtimeProjectionModeFlag string
	var enableLLMInferenceService bool
	var kserveNamespace string
	var tlsOpts []func(*tls.Config)
	flag.StringVar(&metricsAddr, "metrics-bind-address", "0", "The address the metrics endpoint binds to. "+
		"Use :8443 for HTTPS or :8080 for HTTP, or leave as 0 to disable the metrics service.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.BoolVar(&secureMetrics, "metrics-secure", true,
		"If set, the metrics endpoint is served securely via HTTPS. Use --metrics-secure=false to use HTTP instead.")
	flag.StringVar(&webhookCertPath, "webhook-cert-path", "", "The directory that contains the webhook certificate.")
	flag.StringVar(&webhookCertName, "webhook-cert-name", "tls.crt", "The name of the webhook certificate file.")
	flag.StringVar(&webhookCertKey, "webhook-cert-key", "tls.key", "The name of the webhook key file.")
	flag.StringVar(&metricsCertPath, "metrics-cert-path", "",
		"The directory that contains the metrics server certificate.")
	flag.StringVar(&metricsCertName, "metrics-cert-name", "tls.crt", "The name of the metrics server certificate file.")
	flag.StringVar(&metricsCertKey, "metrics-cert-key", "tls.key", "The name of the metrics server key file.")
	flag.BoolVar(&enableHTTP2, "enable-http2", false,
		"If set, HTTP/2 will be enabled for the metrics and webhook servers")
	flag.StringVar(&runtimeProjectionModeFlag, "runtime-projection-mode", string(aimv1alpha2.RuntimeProjectionModeDefault),
		"Eager KServe ServingRuntime/ClusterServingRuntime projection mode driven by the profile reconcilers: "+
			"Exhaustive (one scope-appropriate ServingRuntime or ClusterServingRuntime per projectable profile, autoSelect off), "+
			"Reduced (one model-slug primary ServingRuntime or ClusterServingRuntime per model, autoSelect off), or Both. "+
			"The lazy namespaced ServingRuntime-keyed projection is always on and not governed by this knob.")
	flag.BoolVar(&enableLLMInferenceService, "enable-llm-inference-service", true,
		"Manage KServe LLMInferenceService resources when the serving.kserve.io/v1alpha2 LLMInferenceService "+
			"and LLMInferenceServiceConfig CRDs are installed: project LLMInferenceServiceConfigs from AIM profiles "+
			"and serve AIMServices that set spec.servingAPI=LLMInferenceService. Has no effect when the CRDs are absent.")
	flag.StringVar(&kserveNamespace, "kserve-namespace", "kserve-system",
		"Namespace of the KServe control plane. KServe's LLMInferenceService controller resolves spec.baseRefs there "+
			"when they are absent from the service's namespace, so AIMClusterProfiles project their "+
			"LLMInferenceServiceConfigs into it.")
	opts := zap.Options{
		Development: false,
		// Disable stack traces for errors - they're noisy for expected infrastructure errors.
		// Stack traces will still appear for panics (DPanic level and above).
		StacktraceLevel: zapcore.DPanicLevel,
	}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	// Resolve the eager KServe ServingRuntime/ClusterServingRuntime projection
	// mode once at startup so a typo fails loudly here rather than silently
	// disabling projection later.
	runtimeProjectionMode, err := aimv1alpha2.ParseRuntimeProjectionMode(runtimeProjectionModeFlag)
	if err != nil {
		setupLog.Error(err, "invalid --runtime-projection-mode")
		os.Exit(1)
	}
	setupLog.Info("KServe ServingRuntime/ClusterServingRuntime projection configured", "mode", runtimeProjectionMode)

	// Install-time override for the artifact-downloader image. The binary bakes
	// in the public docker.io/amdenterpriseai org at build time (via LDFLAGS),
	// so the released operator is self-sufficient. Private installs that
	// pull the downloader from a different registry (e.g. a private mirror)
	// set this via the chart's manager.artifactDownloaderImage value, mirroring
	// how manager.image.repository overrides the operator image itself. An
	// explicit value here always wins over the compiled-in default.
	if img := os.Getenv("AIM_ARTIFACT_DOWNLOADER_IMAGE"); img != "" {
		setupLog.Info("overriding artifact-downloader image from environment", "image", img)
		aimv1alpha1.DefaultDownloadImage = img
	}

	// Refuse to start without a versioned downloader image. The source
	// default is intentionally empty so an LDFLAGS-less build (e.g. a
	// developer running `go build` directly, or air without the
	// LDFLAGS injection in .air.toml) trips this check instead of
	// silently spawning download Jobs that pin themselves to a
	// rolling `:latest` tag on the cluster node.
	if aimv1alpha1.DefaultDownloadImage == "" {
		setupLog.Error(nil, "DefaultDownloadImage is unset; rebuild with the LDFLAGS from the Makefile (see api/v1alpha1/aimartifact_types.go)")
		os.Exit(1)
	}

	// if the enable-http2 flag is false (the default), http/2 should be disabled
	// due to its vulnerabilities. More specifically, disabling http/2 will
	// prevent from being vulnerable to the HTTP/2 Stream Cancellation and
	// Rapid Reset CVEs. For more information see:
	// - https://github.com/advisories/GHSA-qppj-fm5r-hxr3
	// - https://github.com/advisories/GHSA-4374-p667-p6c8
	disableHTTP2 := func(c *tls.Config) {
		setupLog.Info("disabling http/2")
		c.NextProtos = []string{"http/1.1"}
	}

	if !enableHTTP2 {
		tlsOpts = append(tlsOpts, disableHTTP2)
	}

	// Initial webhook TLS options
	webhookTLSOpts := tlsOpts
	webhookServerOptions := webhook.Options{
		TLSOpts: webhookTLSOpts,
	}

	if len(webhookCertPath) > 0 {
		setupLog.Info("Initializing webhook certificate watcher using provided certificates",
			"webhook-cert-path", webhookCertPath, "webhook-cert-name", webhookCertName, "webhook-cert-key", webhookCertKey)

		webhookServerOptions.CertDir = webhookCertPath
		webhookServerOptions.CertName = webhookCertName
		webhookServerOptions.KeyName = webhookCertKey
	}

	webhookServer := webhook.NewServer(webhookServerOptions)

	// Metrics endpoint is enabled in 'config/default/kustomization.yaml'. The Metrics options configure the server.
	// More info:
	// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.22.4/pkg/metrics/server
	// - https://book.kubebuilder.io/reference/metrics.html
	metricsServerOptions := metricsserver.Options{
		BindAddress:   metricsAddr,
		SecureServing: secureMetrics,
		TLSOpts:       tlsOpts,
	}

	if secureMetrics {
		// FilterProvider is used to protect the metrics endpoint with authn/authz.
		// These configurations ensure that only authorized users and service accounts
		// can access the metrics endpoint. The RBAC are configured in 'config/rbac/kustomization.yaml'. More info:
		// https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.22.4/pkg/metrics/filters#WithAuthenticationAndAuthorization
		metricsServerOptions.FilterProvider = filters.WithAuthenticationAndAuthorization
	}

	// If the certificate is not specified, controller-runtime will automatically
	// generate self-signed certificates for the metrics server. While convenient for development and testing,
	// this setup is not recommended for production.
	//
	// TODO(user): If you enable certManager, uncomment the following lines:
	// - [METRICS-WITH-CERTS] at config/default/kustomization.yaml to generate and use certificates
	// managed by cert-manager for the metrics server.
	// - [PROMETHEUS-WITH-CERTS] at config/prometheus/kustomization.yaml for TLS certification.
	if len(metricsCertPath) > 0 {
		setupLog.Info("Initializing metrics certificate watcher using provided certificates",
			"metrics-cert-path", metricsCertPath, "metrics-cert-name", metricsCertName, "metrics-cert-key", metricsCertKey)

		metricsServerOptions.CertDir = metricsCertPath
		metricsServerOptions.CertName = metricsCertName
		metricsServerOptions.KeyName = metricsCertKey
	}

	// Deduplicate API-server warning headers so each unique warning, such
	// as a deprecated API version, is logged once per process lifetime
	// instead of once per reconcile; its content doesn't change between
	// reconciles.
	//
	// Use controller-runtime's KubeAPIWarningLogger (a
	// rest.WarningHandlerWithContext) so the warning still benefits from
	// the per-reconcile structured logging context (controller / kind /
	// reconcileID / namespace / name) the first time it's emitted —
	// `rest.NewWarningWriter(os.Stderr, ...)` would dedup but lose all
	// of that. WarningHandlerWithContext takes precedence over the
	// legacy WarningHandler when both are set.
	restConfig := ctrl.GetConfigOrDie()
	restConfig.WarningHandlerWithContext = logf.NewKubeAPIWarningLogger(logf.KubeAPIWarningLoggerOptions{
		Deduplicate: true,
	})

	discoveryClient, err := discovery.NewDiscoveryClientForConfig(restConfig)
	if err != nil {
		setupLog.Error(err, "unable to create discovery client")
		os.Exit(1)
	}
	// The cache and the DRA watches need the same answer: the cache fails to
	// start with an entry for a kind the cluster does not serve.
	draAPIServed, err := utils.DRAAPIServed(discoveryClient)
	if err != nil {
		setupLog.Error(err, "unable to detect DRA support")
		os.Exit(1)
	}
	setupLog.Info("Resolved DRA API support", "groupVersion", resourcev1.SchemeGroupVersion.String(), "served", draAPIServed)

	mgr, err := ctrl.NewManager(restConfig, ctrl.Options{
		Scheme:  scheme,
		Metrics: metricsServerOptions,
		// Scope the shared ConfigMap informer to AIM-managed objects. Without
		// this the cache lists/watches every ConfigMap in the cluster — a real
		// memory / watch-traffic cost — even though the operator only ever needs
		// its own (discovery caches, projected ServingRuntime shadow ConfigMaps,
		// custom-profile and profile ConfigMaps all carry managed-by=aim-engine).
		// Reads that can legitimately target an unlabeled ConfigMap — a user
		// pre-populated AIMProfileSet sourceRef catalog, a hand-authored KServe
		// ServingRuntime's colocated ConfigMap, and an administrator CA bundle —
		// go through the uncached APIReader instead. User-managed inputs are read
		// on demand, but their edits do not create a live watch event.
		// Deployments are scoped the same way: the operator only reads predictor
		// Deployments, which KServe labels with their InferenceService's labels.
		Cache:                  cacheOptions(draAPIServed),
		WebhookServer:          webhookServer,
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "3be10d2f.eai.amd.com",
		// LeaderElectionReleaseOnCancel defines if the leader should step down voluntarily
		// when the Manager ends. This requires the binary to immediately end when the
		// Manager is stopped, otherwise, this setting is unsafe. Setting this significantly
		// speeds up voluntary leader transitions as the new leader don't have to wait
		// LeaseDuration time first.
		//
		// In the default scaffold provided, the program ends immediately after
		// the manager stops, so would be fine to enable this option. However,
		// if you are doing or is intended to do any operation such as perform cleanups
		// after the manager stops then its usage might be unsafe.
		// LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		setupLog.Error(err, "unable to start manager")
		os.Exit(1)
	}

	llmInferenceService, err := resolveLLMInferenceServiceSupport(
		discoveryClient, enableLLMInferenceService, kserveNamespace,
	)
	if err != nil {
		setupLog.Error(err, "unable to detect KServe LLMInferenceService support")
		os.Exit(1)
	}
	setupLog.Info("KServe LLMInferenceService support resolved",
		"requested", enableLLMInferenceService,
		"enabled", llmInferenceService.Enabled,
		"kserveNamespace", llmInferenceService.KServeNamespace)

	if err := setupControllers(mgr, runtimeProjectionMode, llmInferenceService, draAPIServed); err != nil {
		setupLog.Error(err, "unable to set up controllers")
		os.Exit(1)
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "unable to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "problem running manager")
		os.Exit(1)
	}
}

// setupControllers registers every AIM controller with the manager.
func setupControllers(
	mgr ctrl.Manager,
	runtimeProjectionMode aimv1alpha2.RuntimeProjectionMode,
	llmInferenceService serving.LLMInferenceServiceSupport,
	draAPIServed bool,
) error {
	// Create Kubernetes clientset for controllers that need direct API access (e.g., registry operations)
	clientset, err := kubernetes.NewForConfig(mgr.GetConfig())
	if err != nil {
		return fmt.Errorf("create Kubernetes clientset: %w", err)
	}

	if err := (&v1alpha1controller.AIMRuntimeConfigReconciler{
		Client:   mgr.GetClient(),
		Recorder: mgr.GetEventRecorderFor("aimruntimeconfig"), //nolint:staticcheck // SA1019: migrating to events.k8s.io/v1 (GetEventRecorder) requires RBAC and call-site changes.
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("AIMRuntimeConfig: %w", err)
	}

	if err := (&v1alpha1controller.AIMClusterRuntimeConfigReconciler{
		Client:   mgr.GetClient(),
		Recorder: mgr.GetEventRecorderFor("aimclusterruntimeconfig"), //nolint:staticcheck // SA1019: migrating to events.k8s.io/v1 (GetEventRecorder) requires RBAC and call-site changes.
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("AIMClusterRuntimeConfig: %w", err)
	}

	// Setup AIMClusterModelSource controller
	if err = (&v1alpha1controller.AIMClusterModelSourceReconciler{
		Client:    mgr.GetClient(),
		Scheme:    mgr.GetScheme(),
		Clientset: clientset,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("AIMClusterModelSource: %w", err)
	}

	if err := (&v1alpha1controller.AIMArtifactReconciler{
		Client:    mgr.GetClient(),
		Scheme:    mgr.GetScheme(),
		Clientset: clientset,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("AIMArtifact: %w", err)
	}

	// Autoscaled AIMServices feed KEDA through an OpenTelemetry Operator
	// collector sidecar. The API is optional: without it, the services whose
	// collector AIM Engine creates report ConfigValid=False. Installing it
	// later requires a restart.
	otelCollectorServed, err := aimservice.DetectOpenTelemetryCollectorAPI(clientset.Discovery())
	if err != nil {
		return fmt.Errorf("discover the OpenTelemetryCollector API: %w", err)
	}
	setupLog.Info("Resolved OpenTelemetryCollector API support",
		"groupVersionKind", aimservice.OpenTelemetryCollectorGVK().String(),
		"served", otelCollectorServed)

	if err := (&sharedcontroller.AIMServiceReconciler{
		DRAAPIServed:                 draAPIServed,
		Client:                       mgr.GetClient(),
		Scheme:                       mgr.GetScheme(),
		Clientset:                    clientset,
		LLMInferenceService:          llmInferenceService,
		OpenTelemetryCollectorServed: otelCollectorServed,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("AIMService: %w", err)
	}
	if err := (&v1alpha2controller.AIMProfileReconciler{
		DRAAPIServed:        draAPIServed,
		Client:              mgr.GetClient(),
		Scheme:              mgr.GetScheme(),
		Clientset:           clientset,
		ProjectionMode:      runtimeProjectionMode,
		LLMInferenceService: llmInferenceService,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("AIMProfile: %w", err)
	}
	if err := (&v1alpha2controller.AIMClusterProfileReconciler{
		DRAAPIServed:        draAPIServed,
		Client:              mgr.GetClient(),
		Scheme:              mgr.GetScheme(),
		Clientset:           clientset,
		ProjectionMode:      runtimeProjectionMode,
		LLMInferenceService: llmInferenceService,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("AIMClusterProfile: %w", err)
	}
	if err := (&v1alpha2controller.AIMProfileCacheReconciler{
		Client:    mgr.GetClient(),
		Scheme:    mgr.GetScheme(),
		Clientset: clientset,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("AIMProfileCache: %w", err)
	}
	if err := (&v1alpha2controller.AIMModelReconciler{
		DRAAPIServed: draAPIServed,
		Client:       mgr.GetClient(),
		Scheme:       mgr.GetScheme(),
		Clientset:    clientset,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("AIMModel: %w", err)
	}
	if err := (&v1alpha2controller.AIMClusterModelReconciler{
		DRAAPIServed: draAPIServed,
		Client:       mgr.GetClient(),
		Scheme:       mgr.GetScheme(),
		Clientset:    clientset,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("AIMClusterModel: %w", err)
	}
	if err := (&v1alpha2controller.AIMProfileSetReconciler{
		Client:    mgr.GetClient(),
		Scheme:    mgr.GetScheme(),
		Clientset: clientset,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("AIMProfileSet: %w", err)
	}
	if err := (&v1alpha2controller.AIMClusterProfileSetReconciler{
		Client:    mgr.GetClient(),
		Scheme:    mgr.GetScheme(),
		Clientset: clientset,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("AIMClusterProfileSet: %w", err)
	}
	if err := (&v1alpha2controller.RuntimeProjectionReconciler{
		Client:              mgr.GetClient(),
		Scheme:              mgr.GetScheme(),
		Clientset:           clientset,
		LLMInferenceService: llmInferenceService,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("RuntimeProjection: %w", err)
	}
	// +kubebuilder:scaffold:builder

	return nil
}

// resolveLLMInferenceServiceSupport combines the operator flag with API
// discovery. Support stays off when the flag disables it or the CRDs are not
// installed; a discovery failure is returned rather than read as "not
// installed" so a transient API error cannot silently disable the feature.
func resolveLLMInferenceServiceSupport(
	client discovery.DiscoveryInterface,
	requested bool,
	kserveNamespace string,
) (serving.LLMInferenceServiceSupport, error) {
	support := serving.LLMInferenceServiceSupport{KServeNamespace: kserveNamespace}
	if !requested {
		return support, nil
	}
	if kserveNamespace == "" {
		return support, fmt.Errorf("--kserve-namespace must not be empty when --enable-llm-inference-service is set")
	}
	served, err := serving.DetectLLMInferenceServiceAPI(client)
	if err != nil {
		return support, err
	}
	support.Enabled = served
	return support, nil
}

// cacheOptions scopes the manager's informers. The ResourceSlice entry is
// added only when the cluster serves resource.k8s.io/v1: the cache resolves
// every entry's kind when it starts.
func cacheOptions(draAPIServed bool) cache.Options {
	managedByAIM := labels.SelectorFromSet(labels.Set{
		constants.LabelK8sManagedBy: constants.LabelValueManagedBy,
	})
	byObject := map[client.Object]cache.ByObject{
		&corev1.ConfigMap{}:  {Label: managedByAIM},
		&appsv1.Deployment{}: {Label: managedByAIM},
	}
	if draAPIServed {
		// Node matching reads only the AMD GPU DRA driver's slices.
		byObject[&resourcev1.ResourceSlice{}] = cache.ByObject{
			Field: fields.OneTermEqualSelector(resourcev1.ResourceSliceSelectorDriver, constants.AMDGPUDRADriverName),
		}
		byObject[&resourcev1.ResourceClaimTemplate{}] = cache.ByObject{Label: managedByAIM}
	}
	return cache.Options{ByObject: byObject}
}
