package main

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"inference.local/lab/internal/inference"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

type artifactReconciler struct {
	client.Client
	preparerImage string
}

func (r *artifactReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	a := &unstructured.Unstructured{}
	a.SetGroupVersionKind(inference.ArtifactKind)
	if err := r.Get(ctx, req.NamespacedName, a); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if a.GetDeletionTimestamp() != nil {
		return r.cleanup(ctx, a)
	}
	if !controllerutil.ContainsFinalizer(a, artifactFinalizer) {
		controllerutil.AddFinalizer(a, artifactFinalizer)
		if err := r.Update(ctx, a); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{Requeue: true}, nil
	}
	attempt, _, _ := unstructured.NestedInt64(a.Object, "spec", "attempt")
	if attempt < 1 {
		attempt = 1
	}
	repo, _, _ := unstructured.NestedString(a.Object, "spec", "repository")
	revision, _, _ := unstructured.NestedString(a.Object, "spec", "revision")
	file, _, _ := unstructured.NestedString(a.Object, "spec", "filename")
	format, _, _ := unstructured.NestedString(a.Object, "spec", "format")
	if format == "" {
		format = "gguf"
	}
	name := fmt.Sprintf("%s-a%d", a.GetName(), attempt)
	job := &batchv1.Job{}
	err := r.Get(ctx, types.NamespacedName{Namespace: req.Namespace, Name: name}, job)
	if apierrors.IsNotFound(err) {
		backoff := int32(0)
		group := int64(65532)
		job = &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: req.Namespace}, Spec: batchv1.JobSpec{BackoffLimit: &backoff, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, SecurityContext: &corev1.PodSecurityContext{FSGroup: &group}, Containers: []corev1.Container{{Name: "preparer", Image: r.preparerImage, ImagePullPolicy: corev1.PullNever, Env: []corev1.EnvVar{{Name: "ARTIFACT_ID", Value: a.GetName()}, {Name: "REPOSITORY", Value: repo}, {Name: "REVISION", Value: revision}, {Name: "FILENAME", Value: file}, {Name: "FORMAT", Value: format}}, VolumeMounts: []corev1.VolumeMount{{Name: "models", MountPath: "/models"}}, TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError}}, Volumes: []corev1.Volume{{Name: "models", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "model-artifacts"}}}}}}}}
		if err = controllerutil.SetControllerReference(a, job, r.Scheme()); err != nil {
			return ctrl.Result{}, err
		}
		if err = r.Create(ctx, job); err != nil {
			return ctrl.Result{}, client.IgnoreAlreadyExists(err)
		}
		return ctrl.Result{RequeueAfter: 3 * time.Second}, nil
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	phase, message := "PREPARING", "Downloading and validating model"
	status := map[string]interface{}{"phase": phase, "observedGeneration": a.GetGeneration(), "job": name, "message": message}
	if job.Status.Succeeded > 0 || job.Status.Failed > 0 {
		pods := &corev1.PodList{}
		if err = r.List(ctx, pods, client.InNamespace(req.Namespace), client.MatchingLabels{"batch.kubernetes.io/job-name": name}); err != nil {
			return ctrl.Result{}, err
		}
		for _, p := range pods.Items {
			for _, c := range p.Status.ContainerStatuses {
				if c.State.Terminated == nil {
					continue
				}
				t := c.State.Terminated
				if t.ExitCode == 0 {
					var result map[string]interface{}
					if json.Unmarshal([]byte(t.Message), &result) != nil {
						phase = "FAILED"
						message = "Preparation completed without a valid manifest"
					} else {
						phase = "READY"
						message = "Artifact prepared"
						for k, v := range result {
							if k == "sizeBytes" {
								if f, ok := v.(float64); ok {
									v = int64(f)
								}
							}
							status[k] = v
						}
					}
				} else {
					phase = "FAILED"
					message = t.Message
					if message == "" {
						message = "Preparation job failed"
					}
					if len(message) > 500 {
						message = message[len(message)-500:]
					}
				}
			}
		}
		if phase == "PREPARING" && job.Status.Failed > 0 {
			phase = "FAILED"
			message = "Preparation job failed"
		}
	}
	if job.Status.StartTime != nil {
		status["startedAt"] = job.Status.StartTime.UTC().Format(time.RFC3339)
	}
	if job.Status.StartTime != nil && job.Status.CompletionTime != nil {
		status["durationSeconds"] = int64(job.Status.CompletionTime.Time.Sub(job.Status.StartTime.Time).Seconds())
	}
	status["phase"] = phase
	status["message"] = message
	prev, _, _ := unstructured.NestedMap(a.Object, "status")
	if !reflect.DeepEqual(prev, status) {
		if err = unstructured.SetNestedMap(a.Object, status, "status"); err != nil {
			return ctrl.Result{}, err
		}
		if err = r.Status().Update(ctx, a); err != nil {
			return ctrl.Result{}, err
		}
	}
	if phase == "PREPARING" {
		return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
	}
	return ctrl.Result{}, nil
}

const artifactFinalizer = "inference.local/artifact-cleanup"

func (r *artifactReconciler) cleanup(ctx context.Context, a *unstructured.Unstructured) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(a, artifactFinalizer) {
		return ctrl.Result{}, nil
	}
	deployments := &unstructured.UnstructuredList{}
	deployments.SetGroupVersionKind(inference.GroupVersion.WithKind("ModelDeploymentList"))
	if err := r.List(ctx, deployments, client.InNamespace(a.GetNamespace())); err != nil {
		return ctrl.Result{}, err
	}
	for _, d := range deployments.Items {
		ref, _, _ := unstructured.NestedString(d.Object, "spec", "artifactRef")
		if ref == a.GetName() {
			return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
		}
	}
	jobs := &batchv1.JobList{}
	if err := r.List(ctx, jobs, client.InNamespace(a.GetNamespace())); err != nil {
		return ctrl.Result{}, err
	}
	for _, j := range jobs.Items {
		owner := metav1.GetControllerOf(&j)
		if owner != nil && owner.UID == a.GetUID() && j.Status.Succeeded == 0 && j.Status.Failed == 0 {
			return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
		}
	}
	uid := string(a.GetUID())
	if len(uid) > 8 {
		uid = uid[:8]
	}
	name := a.GetName() + "-gc-" + uid
	job := &batchv1.Job{}
	err := r.Get(ctx, types.NamespacedName{Name: name, Namespace: a.GetNamespace()}, job)
	if apierrors.IsNotFound(err) {
		backoff := int32(1)
		group := int64(65532)
		job = &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: a.GetNamespace()}, Spec: batchv1.JobSpec{BackoffLimit: &backoff, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, SecurityContext: &corev1.PodSecurityContext{FSGroup: &group}, Containers: []corev1.Container{{Name: "cleanup", Image: r.preparerImage, ImagePullPolicy: corev1.PullNever, Env: []corev1.EnvVar{{Name: "MODE", Value: "cleanup"}, {Name: "ARTIFACT_ID", Value: a.GetName()}}, VolumeMounts: []corev1.VolumeMount{{Name: "models", MountPath: "/models"}}}}, Volumes: []corev1.Volume{{Name: "models", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "model-artifacts"}}}}}}}}
		ttl := int32(300)
		job.Spec.TTLSecondsAfterFinished = &ttl
		if err = r.Create(ctx, job); err != nil {
			return ctrl.Result{}, client.IgnoreAlreadyExists(err)
		}
		return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	if job.Status.Succeeded == 0 {
		return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
	}
	controllerutil.RemoveFinalizer(a, artifactFinalizer)
	if err = r.Update(ctx, a); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}
