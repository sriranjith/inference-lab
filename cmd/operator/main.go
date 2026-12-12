package main

import (
	"fmt"
	"os"

	"inference.local/lab/internal/inference"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

func main() {
	ctrl.SetLogger(zap.New(zap.UseDevMode(true)))
	scheme := runtime.NewScheme()
	_ = appsv1.AddToScheme(scheme)
	_ = corev1.AddToScheme(scheme)
	_ = batchv1.AddToScheme(scheme)
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), manager.Options{Scheme: scheme, Metrics: server.Options{BindAddress: "0"}})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(inference.DeploymentKind)
	if err = ctrl.NewControllerManagedBy(mgr).For(obj).Owns(&appsv1.Deployment{}).Owns(&corev1.Service{}).Complete(&reconciler{mgr.GetClient(), scheme}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	artifactObj := &unstructured.Unstructured{}
	artifactObj.SetGroupVersionKind(inference.ArtifactKind)
	preparerImage := os.Getenv("PREPARER_IMAGE")
	if preparerImage == "" {
		preparerImage = "inference-preparer:local"
	}
	if err = ctrl.NewControllerManagedBy(mgr).For(artifactObj).Owns(&batchv1.Job{}).Complete(&artifactReconciler{Client: mgr.GetClient(), preparerImage: preparerImage}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err = mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
