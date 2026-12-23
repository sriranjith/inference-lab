// Command manager runs the inference operator: the ModelDeployment and
// ModelArtifact controllers.
package main

import (
	"flag"
	"fmt"
	"os"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/controller"
	"inference.local/lab/internal/version"
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(v1alpha1.AddToScheme(scheme))
}

type options struct {
	metricsAddr        string
	probeAddr          string
	leaderElection     bool
	leaderElectionNS   string
	watchNamespace     string
	preparerImage      string
	preparerPullPolicy string
}

func main() {
	var o options
	flag.StringVar(&o.metricsAddr, "metrics-bind-address", "0", "Address the metrics endpoint binds to; \"0\" disables it.")
	flag.StringVar(&o.probeAddr, "health-probe-bind-address", ":8081", "Address the health probe endpoint binds to.")
	flag.BoolVar(&o.leaderElection, "leader-elect", false, "Enable leader election to run multiple replicas safely.")
	flag.StringVar(&o.leaderElectionNS, "leader-election-namespace", "", "Namespace of the leader election lease; defaults to the Pod namespace.")
	flag.StringVar(&o.watchNamespace, "watch-namespace", "", "Restrict the cache to one namespace; empty watches all namespaces.")
	flag.StringVar(&o.preparerImage, "preparer-image", envOr("PREPARER_IMAGE", "inference-preparer:local"), "Image used by artifact preparation Jobs.")
	flag.StringVar(&o.preparerPullPolicy, "preparer-image-pull-policy", envOr("PREPARER_IMAGE_PULL_POLICY", string(corev1.PullIfNotPresent)), "Pull policy for preparation Jobs (Always, IfNotPresent, Never).")
	zapOpts := zap.Options{}
	zapOpts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&zapOpts)))
	if err := run(o); err != nil {
		setupLog.Error(err, "manager exited")
		os.Exit(1)
	}
}

func run(o options) error {
	pullPolicy := corev1.PullPolicy(o.preparerPullPolicy)
	switch pullPolicy {
	case corev1.PullAlways, corev1.PullIfNotPresent, corev1.PullNever:
	default:
		return fmt.Errorf("invalid --preparer-image-pull-policy %q", o.preparerPullPolicy)
	}

	mgrOpts := ctrl.Options{
		Scheme:                  scheme,
		Metrics:                 metricsserver.Options{BindAddress: o.metricsAddr},
		HealthProbeBindAddress:  o.probeAddr,
		LeaderElection:          o.leaderElection,
		LeaderElectionID:        "inference-operator.inference.local",
		LeaderElectionNamespace: o.leaderElectionNS,
		// Release the lease on shutdown so a new leader starts immediately.
		LeaderElectionReleaseOnCancel: true,
	}
	if o.watchNamespace != "" {
		mgrOpts.Cache.DefaultNamespaces = map[string]cache.Config{o.watchNamespace: {}}
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), mgrOpts)
	if err != nil {
		return fmt.Errorf("create manager: %w", err)
	}
	if err = (&controller.ModelDeploymentReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up ModelDeployment controller: %w", err)
	}
	if err = (&controller.ModelArtifactReconciler{
		Client:             mgr.GetClient(),
		PreparerImage:      o.preparerImage,
		PreparerPullPolicy: pullPolicy,
	}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("set up ModelArtifact controller: %w", err)
	}
	if err = mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		return err
	}
	if err = mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		return err
	}

	setupLog.Info("starting manager", "version", version.String(), "preparerImage", o.preparerImage)
	return mgr.Start(ctrl.SetupSignalHandler())
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
