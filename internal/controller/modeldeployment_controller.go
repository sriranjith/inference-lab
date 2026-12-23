// Package controller contains the reconcilers run by the inference operator.
package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/engine"
)

const (
	// artifactRefIndex indexes ModelDeployments by spec.artifactRef.
	artifactRefIndex = ".spec.artifactRef"

	// resyncInterval bounds how long a Ready condition can be stale.
	resyncInterval = 30 * time.Second
	// waitingInterval is the retry delay while a dependency is not ready.
	waitingInterval = 5 * time.Second

	startupFailureThreshold   = 120
	readinessFailureThreshold = 3 // the API server default, set explicitly to avoid update churn
	probePeriodSeconds        = 5
)

// ModelDeploymentReconciler reconciles a ModelDeployment into an owned
// Deployment and Service and reports a Ready condition.
type ModelDeploymentReconciler struct {
	client.Client
}

// +kubebuilder:rbac:groups=inference.local,resources=modeldeployments,verbs=get;list;watch
// +kubebuilder:rbac:groups=inference.local,resources=modeldeployments/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=inference.local,resources=modelartifacts,verbs=get;list;watch
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups="",resources=services,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch

// Reconcile implements reconcile.Reconciler.
func (r *ModelDeploymentReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	md := &v1alpha1.ModelDeployment{}
	if err := r.Get(ctx, req.NamespacedName, md); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if md.DeletionTimestamp != nil {
		// Owned objects are garbage collected through owner references.
		return ctrl.Result{}, nil
	}

	runtimeName := md.Spec.RuntimeOrDefault()
	if !engine.Supported(runtimeName) {
		return r.waiting(ctx, md, v1alpha1.ReasonUnsupportedRuntime, "Unsupported runtime")
	}

	artifactPath, reason, message, err := r.resolveArtifact(ctx, md, runtimeName)
	if err != nil {
		return ctrl.Result{}, err
	}
	if reason != "" {
		return r.waiting(ctx, md, reason, message)
	}

	// The CRD pattern should prevent bad quantities; report rather than panic.
	cpu, err := resource.ParseQuantity(md.Spec.Resources.CPU)
	if err != nil {
		return r.waiting(ctx, md, v1alpha1.ReasonInvalidResources, fmt.Sprintf("invalid cpu %q", md.Spec.Resources.CPU))
	}
	memory, err := resource.ParseQuantity(md.Spec.Resources.Memory)
	if err != nil {
		return r.waiting(ctx, md, v1alpha1.ReasonInvalidResources, fmt.Sprintf("invalid memory %q", md.Spec.Resources.Memory))
	}

	params := engine.Params{
		Name:         md.Name,
		Repository:   md.Spec.Model.Repository,
		Quantization: md.Spec.Model.Quantization,
		ArtifactName: md.Spec.ArtifactRef,
		ArtifactPath: artifactPath,
	}
	if md.Spec.VLLM != nil {
		params.VLLM = *md.Spec.VLLM
	}
	rs, err := engine.Build(runtimeName, params)
	if err != nil {
		return r.waiting(ctx, md, v1alpha1.ReasonInvalidRuntimeConfiguration, err.Error())
	}

	labels := podLabels(md.Name)
	replicas := md.Spec.ReplicasOrDefault()
	resources := corev1.ResourceList{corev1.ResourceCPU: cpu, corev1.ResourceMemory: memory}

	dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: md.Name, Namespace: md.Namespace}}
	op, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		if err := controllerutil.SetControllerReference(md, dep, r.Scheme()); err != nil {
			return err
		}
		mutateDeployment(dep, md, rs, labels, replicas, resources)
		return nil
	})
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("reconcile Deployment: %w", err)
	}
	if op != controllerutil.OperationResultNone {
		log.V(1).Info("reconciled Deployment", "operation", op)
	}

	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: md.Name, Namespace: md.Namespace}}
	if _, err = controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		if err := controllerutil.SetControllerReference(md, svc, r.Scheme()); err != nil {
			return err
		}
		svc.Spec.Selector = labels
		svc.Spec.Ports = []corev1.ServicePort{{Name: "http", Port: engine.ServingPort, TargetPort: intstr.FromInt32(engine.ServingPort)}}
		return nil
	}); err != nil {
		return ctrl.Result{}, fmt.Errorf("reconcile Service: %w", err)
	}

	status, reason, message, err := r.rolloutStatus(ctx, dep, labels, replicas)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := r.setReady(ctx, md, status, reason, message); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: resyncInterval}, nil
}

// resolveArtifact returns the prepared artifact path, or a waiting reason
// when the referenced artifact cannot be served yet.
func (r *ModelDeploymentReconciler) resolveArtifact(ctx context.Context, md *v1alpha1.ModelDeployment, runtimeName string) (path, reason, message string, err error) {
	if md.Spec.ArtifactRef == "" {
		return "", "", "", nil
	}
	artifact := &v1alpha1.ModelArtifact{}
	if err := r.Get(ctx, types.NamespacedName{Namespace: md.Namespace, Name: md.Spec.ArtifactRef}, artifact); err != nil {
		if client.IgnoreNotFound(err) != nil {
			return "", "", "", err
		}
		return "", v1alpha1.ReasonArtifactNotFound, "Referenced artifact is not available", nil
	}
	switch {
	case artifact.Spec.FormatOrDefault() != v1alpha1.ArtifactFormatFor(runtimeName):
		return "", v1alpha1.ReasonUnsupportedArtifactFormat, "Artifact format does not match runtime", nil
	case artifact.DeletionTimestamp != nil:
		return "", v1alpha1.ReasonArtifactNotReady, "Referenced artifact is being deleted", nil
	case artifact.Status.Phase == v1alpha1.ArtifactFailed:
		return "", v1alpha1.ReasonArtifactNotReady, "Referenced artifact preparation failed", nil
	case !artifact.IsReady():
		return "", v1alpha1.ReasonArtifactNotReady, "Referenced artifact is not ready", nil
	}
	return artifact.Status.Path, "", "", nil
}

func podLabels(name string) map[string]string {
	return map[string]string{v1alpha1.LabelAppName: v1alpha1.ModelServerName, v1alpha1.LabelModel: name}
}

func mutateDeployment(dep *appsv1.Deployment, md *v1alpha1.ModelDeployment, rs engine.Spec, labels map[string]string, replicas int32, resources corev1.ResourceList) {
	dep.Spec.Strategy = appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
	dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: labels}
	dep.Spec.Replicas = &replicas
	dep.Spec.Template.Labels = labels

	pod := &dep.Spec.Template.Spec
	pod.Volumes = rs.Volumes
	pod.NodeSelector, pod.Affinity = placement(md.Spec.RuntimeProfile)

	probe := func(failureThreshold int32) *corev1.Probe {
		return &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{
				Path: engine.HealthPath, Port: intstr.FromInt32(engine.ServingPort),
			}},
			FailureThreshold: failureThreshold,
			PeriodSeconds:    probePeriodSeconds,
			TimeoutSeconds:   rs.ProbeTimeoutSeconds,
		}
	}
	readiness := probe(readinessFailureThreshold)
	pod.Containers = []corev1.Container{{
		Name:            engine.ContainerName,
		Image:           md.Spec.Image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Args:            rs.Args,
		Env:             rs.Env,
		VolumeMounts:    rs.Mounts,
		Ports:           []corev1.ContainerPort{{ContainerPort: engine.ServingPort}},
		Resources:       corev1.ResourceRequirements{Requests: resources, Limits: resources.DeepCopy()},
		StartupProbe:    probe(startupFailureThreshold),
		ReadinessProbe:  readiness,
	}}
}

// placement pins model Pods to the OS and architecture(s) of the runtime profile.
func placement(profile *v1alpha1.RuntimeProfile) (map[string]string, *corev1.Affinity) {
	if profile == nil || profile.Architecture == "" || profile.OS == "" {
		return nil, nil
	}
	selector := map[string]string{corev1.LabelOSStable: profile.OS}
	architectures := strings.Split(profile.Architecture, ",")
	if len(architectures) == 1 {
		selector[corev1.LabelArchStable] = profile.Architecture
		return selector, nil
	}
	return selector, &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{
		RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
			NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchExpressions: []corev1.NodeSelectorRequirement{
				{Key: corev1.LabelArchStable, Operator: corev1.NodeSelectorOpIn, Values: architectures},
			}}},
		},
	}}
}

// SetupWithManager registers the controller and its watches.
func (r *ModelDeploymentReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &v1alpha1.ModelDeployment{}, artifactRefIndex, indexArtifactRef); err != nil {
		return err
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1alpha1.ModelDeployment{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Watches(&v1alpha1.ModelArtifact{}, handler.EnqueueRequestsFromMapFunc(r.deploymentsForArtifact)).
		Named("modeldeployment").
		Complete(r)
}

func indexArtifactRef(obj client.Object) []string {
	md, ok := obj.(*v1alpha1.ModelDeployment)
	if !ok || md.Spec.ArtifactRef == "" {
		return nil
	}
	return []string{md.Spec.ArtifactRef}
}

// deploymentsForArtifact enqueues the ModelDeployments that reference an artifact.
func (r *ModelDeploymentReconciler) deploymentsForArtifact(ctx context.Context, obj client.Object) []reconcile.Request {
	list := &v1alpha1.ModelDeploymentList{}
	if err := r.List(ctx, list, client.InNamespace(obj.GetNamespace()), client.MatchingFields{artifactRefIndex: obj.GetName()}); err != nil {
		logf.FromContext(ctx).Error(err, "list deployments for artifact", "artifact", obj.GetName())
		return nil
	}
	requests := make([]reconcile.Request, 0, len(list.Items))
	for _, md := range list.Items {
		requests = append(requests, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&md)})
	}
	return requests
}
