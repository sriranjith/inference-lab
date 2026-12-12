package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"inference.local/lab/internal/inference"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

type reconciler struct {
	client.Client
	scheme *runtime.Scheme
}

func (r *reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	model := &unstructured.Unstructured{}
	model.SetGroupVersionKind(inference.DeploymentKind)
	if err := r.Get(ctx, req.NamespacedName, model); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	name := model.GetName()
	labels := map[string]string{"app.kubernetes.io/name": "model-server", "inference.local/model": name}
	repo, _, _ := unstructured.NestedString(model.Object, "spec", "model", "repository")
	quant, _, _ := unstructured.NestedString(model.Object, "spec", "model", "quantization")
	image, _, _ := unstructured.NestedString(model.Object, "spec", "image")
	runtimeName, _, _ := unstructured.NestedString(model.Object, "spec", "runtime")
	if runtimeName == "" {
		runtimeName = "llama-cpp"
	}
	if runtimeName != "llama-cpp" && runtimeName != "vllm" && runtimeName != "sglang" {
		return r.waiting(ctx, model, "UnsupportedRuntime", "Unsupported runtime")
	}
	artifactName, _, _ := unstructured.NestedString(model.Object, "spec", "artifactRef")
	artifactPath := ""
	if artifactName != "" {
		artifact := &unstructured.Unstructured{}
		artifact.SetGroupVersionKind(inference.ArtifactKind)
		err := r.Get(ctx, types.NamespacedName{Namespace: req.Namespace, Name: artifactName}, artifact)
		if err != nil {
			if client.IgnoreNotFound(err) != nil {
				return ctrl.Result{}, err
			}
			return r.waiting(ctx, model, "ArtifactNotFound", "Referenced artifact is not available")
		}
		phase, _, _ := unstructured.NestedString(artifact.Object, "status", "phase")
		observed, _, _ := unstructured.NestedInt64(artifact.Object, "status", "observedGeneration")
		artifactPath, _, _ = unstructured.NestedString(artifact.Object, "status", "path")
		format, _, _ := unstructured.NestedString(artifact.Object, "spec", "format")
		if format == "" {
			format = "gguf"
		}
		if ((runtimeName == "vllm" || runtimeName == "sglang") && format != "huggingface-snapshot") || (runtimeName == "llama-cpp" && format != "gguf") {
			return r.waiting(ctx, model, "UnsupportedArtifactFormat", "Artifact format does not match runtime")
		}
		if artifact.GetDeletionTimestamp() != nil {
			return r.waiting(ctx, model, "ArtifactNotReady", "Referenced artifact is being deleted")
		}
		if phase != "READY" || observed != artifact.GetGeneration() || artifactPath == "" {
			message := "Referenced artifact is not ready"
			if phase == "FAILED" {
				message = "Referenced artifact preparation failed"
			}
			return r.waiting(ctx, model, "ArtifactNotReady", message)
		}
	}
	replicas, found, _ := unstructured.NestedInt64(model.Object, "spec", "replicas")
	if !found {
		replicas = 1
	}
	n := int32(replicas)
	cpu, _, _ := unstructured.NestedString(model.Object, "spec", "resources", "cpu")
	memory, _, _ := unstructured.NestedString(model.Object, "spec", "resources", "memory")
	dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: req.Namespace}}
	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dep, func() error {
		if err := controllerutil.SetControllerReference(model, dep, r.scheme); err != nil {
			return err
		}
		dep.Spec.Strategy = appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
		dep.Spec.Selector = &metav1.LabelSelector{MatchLabels: labels}
		dep.Spec.Replicas = &n
		dep.Spec.Template.ObjectMeta.Labels = labels
		dtype, _, _ := unstructured.NestedString(model.Object, "spec", "vllm", "dtype")
		maxLen, _, _ := unstructured.NestedInt64(model.Object, "spec", "vllm", "maxModelLen")
		maxSeq, _, _ := unstructured.NestedInt64(model.Object, "spec", "vllm", "maxNumSeqs")
		kv, _, _ := unstructured.NestedInt64(model.Object, "spec", "vllm", "kvCacheMiB")
		threads, _, _ := unstructured.NestedInt64(model.Object, "spec", "vllm", "ompThreads")
		spec, err := buildRuntimeConfigured(runtimeName, name, repo, quant, artifactName, artifactPath, vllmSettings{DType: dtype, MaxModelLen: maxLen, MaxNumSeqs: maxSeq, KVCacheMiB: kv, OMPThreads: threads})
		if err != nil {
			return err
		}
		args, mounts, volumes, env := spec.Args, spec.Mounts, spec.Volumes, spec.Env
		pullPolicy := corev1.PullIfNotPresent
		dep.Spec.Template.Spec.Volumes = volumes
		arch, _, _ := unstructured.NestedString(model.Object, "spec", "runtimeProfile", "architecture")
		osName, _, _ := unstructured.NestedString(model.Object, "spec", "runtimeProfile", "os")
		dep.Spec.Template.Spec.NodeSelector = nil
		dep.Spec.Template.Spec.Affinity = nil
		if arch != "" && osName != "" {
			dep.Spec.Template.Spec.NodeSelector = map[string]string{"kubernetes.io/os": osName}
			architectures := strings.Split(arch, ",")
			if len(architectures) == 1 {
				dep.Spec.Template.Spec.NodeSelector["kubernetes.io/arch"] = arch
			} else {
				dep.Spec.Template.Spec.Affinity = &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{
					RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
						NodeSelectorTerms: []corev1.NodeSelectorTerm{{MatchExpressions: []corev1.NodeSelectorRequirement{
							{Key: "kubernetes.io/arch", Operator: corev1.NodeSelectorOpIn, Values: architectures},
						}}},
					},
				}}
			}
		}
		probeTimeout := int32(1)
		if runtimeName == "sglang" {
			// SGLang's health check waits for a scheduler response and polls once per second.
			probeTimeout = 5
		}
		dep.Spec.Template.Spec.Containers = []corev1.Container{{Env: env, ImagePullPolicy: pullPolicy, VolumeMounts: mounts, Name: "server", Image: image, Args: args, Ports: []corev1.ContainerPort{{ContainerPort: 8080}},
			Resources:      corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(memory)}, Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(memory)}},
			StartupProbe:   &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/health", Port: intstr.FromInt32(8080)}}, FailureThreshold: 120, PeriodSeconds: 5, TimeoutSeconds: probeTimeout},
			ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/health", Port: intstr.FromInt32(8080)}}, PeriodSeconds: 5, TimeoutSeconds: probeTimeout}}}
		return nil
	})
	if err != nil {
		return ctrl.Result{}, err
	}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: req.Namespace}}
	_, err = controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		if err := controllerutil.SetControllerReference(model, svc, r.scheme); err != nil {
			return err
		}
		svc.Spec.Selector = labels
		svc.Spec.Ports = []corev1.ServicePort{{Name: "http", Port: 8080, TargetPort: intstr.FromInt32(8080)}}
		return nil
	})
	if err != nil {
		return ctrl.Result{}, err
	}
	actual := &appsv1.Deployment{}
	if err = r.Get(ctx, types.NamespacedName{Name: name, Namespace: req.Namespace}, actual); err != nil {
		return ctrl.Result{}, err
	}
	ready := actual.Status.ObservedGeneration >= actual.Generation && actual.Status.ReadyReplicas == n && n > 0
	status := "False"
	reason := "WaitingForDeployment"
	message := fmt.Sprintf("%d/%d replicas ready", actual.Status.ReadyReplicas, n)
	if ready {
		status = "True"
		reason = "DeploymentReady"
	} else {
		pods := &corev1.PodList{}
		if err = r.List(ctx, pods, client.InNamespace(req.Namespace), client.MatchingLabels(labels)); err != nil {
			return ctrl.Result{}, err
		}
		reason, message = deploymentFailure(pods.Items, reason, message)
	}
	if err := r.updateReadyCondition(ctx, model, status, reason, message); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
}
