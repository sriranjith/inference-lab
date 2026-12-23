package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/engine"
	"inference.local/lab/internal/preparer"
)

const (
	preparingInterval = 5 * time.Second
	jobCreatedDelay   = 3 * time.Second
	cleanupInterval   = 10 * time.Second
	cleanupJobTTL     = 300

	maxArtifactMessage = 500
	nonRootGroup       = int64(65532)
)

// ModelArtifactReconciler prepares model weights with a Job running the
// preparer image and removes them, through a finalizer, on deletion.
type ModelArtifactReconciler struct {
	client.Client

	// PreparerImage is the image that downloads and validates artifacts.
	PreparerImage string
	// PreparerPullPolicy is the pull policy of preparer Jobs.
	PreparerPullPolicy corev1.PullPolicy
}

// +kubebuilder:rbac:groups=inference.local,resources=modelartifacts,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=inference.local,resources=modelartifacts/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=inference.local,resources=modelartifacts/finalizers,verbs=update
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;update;patch

// Reconcile implements reconcile.Reconciler.
func (r *ModelArtifactReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	a := &v1alpha1.ModelArtifact{}
	if err := r.Get(ctx, req.NamespacedName, a); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if a.DeletionTimestamp != nil {
		return r.finalize(ctx, a)
	}
	if controllerutil.AddFinalizer(a, v1alpha1.ArtifactFinalizer) {
		if err := r.Update(ctx, a); err != nil {
			return ctrl.Result{}, fmt.Errorf("add finalizer: %w", err)
		}
		// The update event triggers the next reconciliation.
		return ctrl.Result{}, nil
	}

	name := fmt.Sprintf("%s-a%d", a.Name, a.Spec.AttemptOrDefault())
	job := &batchv1.Job{}
	err := r.Get(ctx, types.NamespacedName{Namespace: a.Namespace, Name: name}, job)
	if apierrors.IsNotFound(err) {
		job = r.prepareJob(a, name)
		if err = controllerutil.SetControllerReference(a, job, r.Scheme()); err != nil {
			return ctrl.Result{}, err
		}
		if err = r.Create(ctx, job); err != nil {
			return ctrl.Result{}, client.IgnoreAlreadyExists(err)
		}
		logf.FromContext(ctx).Info("created preparation job", "job", name)
		return ctrl.Result{RequeueAfter: jobCreatedDelay}, nil
	}
	if err != nil {
		return ctrl.Result{}, err
	}

	status, err := r.jobStatus(ctx, a, job)
	if err != nil {
		return ctrl.Result{}, err
	}
	if a.Status != status {
		a.Status = status
		if err = r.Status().Update(ctx, a); err != nil {
			return ctrl.Result{}, fmt.Errorf("update ModelArtifact status: %w", err)
		}
	}
	if status.Phase == v1alpha1.ArtifactPreparing {
		return ctrl.Result{RequeueAfter: preparingInterval}, nil
	}
	return ctrl.Result{}, nil
}

// jobStatus derives the artifact status from its preparation Job and Pods.
func (r *ModelArtifactReconciler) jobStatus(ctx context.Context, a *v1alpha1.ModelArtifact, job *batchv1.Job) (v1alpha1.ModelArtifactStatus, error) {
	status := v1alpha1.ModelArtifactStatus{
		Phase:              v1alpha1.ArtifactPreparing,
		ObservedGeneration: a.Generation,
		Job:                job.Name,
		Message:            "Downloading and validating model",
	}
	if job.Status.Succeeded > 0 || job.Status.Failed > 0 {
		pods := &corev1.PodList{}
		if err := r.List(ctx, pods, client.InNamespace(job.Namespace), client.MatchingLabels{batchv1.JobNameLabel: job.Name}); err != nil {
			return status, fmt.Errorf("list preparation pods: %w", err)
		}
		for _, p := range pods.Items {
			for _, c := range p.Status.ContainerStatuses {
				if c.State.Terminated != nil {
					applyTermination(&status, c.State.Terminated)
				}
			}
		}
		if status.Phase == v1alpha1.ArtifactPreparing && job.Status.Failed > 0 {
			status.Phase = v1alpha1.ArtifactFailed
			status.Message = "Preparation job failed"
		}
	}
	if job.Status.StartTime != nil {
		status.StartedAt = job.Status.StartTime.UTC().Format(time.RFC3339)
		if job.Status.CompletionTime != nil {
			status.DurationSeconds = int64(job.Status.CompletionTime.Sub(job.Status.StartTime.Time).Seconds())
		}
	}
	return status, nil
}

// applyTermination records the preparer's result. On success the termination
// message is the JSON manifest; on failure it is the tail of the error output.
func applyTermination(status *v1alpha1.ModelArtifactStatus, t *corev1.ContainerStateTerminated) {
	if t.ExitCode != 0 {
		status.Phase = v1alpha1.ArtifactFailed
		status.Message = t.Message
		if status.Message == "" {
			status.Message = "Preparation job failed"
		}
		if len(status.Message) > maxArtifactMessage {
			status.Message = status.Message[len(status.Message)-maxArtifactMessage:]
		}
		return
	}
	var result v1alpha1.PreparedArtifact
	if json.Unmarshal([]byte(t.Message), &result) != nil || result.Path == "" {
		status.Phase = v1alpha1.ArtifactFailed
		status.Message = "Preparation completed without a valid manifest"
		return
	}
	status.Phase = v1alpha1.ArtifactReady
	status.Message = "Artifact prepared"
	status.PreparedArtifact = result
}

func (r *ModelArtifactReconciler) prepareJob(a *v1alpha1.ModelArtifact, name string) *batchv1.Job {
	return r.preparerJob(name, a.Namespace, 0, corev1.Container{
		Name: "preparer",
		Env: []corev1.EnvVar{
			{Name: preparer.EnvArtifactID, Value: a.Name},
			{Name: preparer.EnvRepository, Value: a.Spec.Repository},
			{Name: preparer.EnvRevision, Value: a.Spec.Revision},
			{Name: preparer.EnvFilename, Value: a.Spec.Filename},
			{Name: preparer.EnvFormat, Value: a.Spec.FormatOrDefault()},
		},
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
	})
}

// preparerJob runs the preparer image with the artifacts volume mounted.
func (r *ModelArtifactReconciler) preparerJob(name, namespace string, backoff int32, c corev1.Container) *batchv1.Job {
	group := nonRootGroup
	c.Image = r.PreparerImage
	c.ImagePullPolicy = r.PreparerPullPolicy
	c.VolumeMounts = []corev1.VolumeMount{{Name: "models", MountPath: engine.ArtifactsMountPath}}
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: batchv1.JobSpec{
			BackoffLimit: &backoff,
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				RestartPolicy:   corev1.RestartPolicyNever,
				SecurityContext: &corev1.PodSecurityContext{FSGroup: &group},
				Containers:      []corev1.Container{c},
				Volumes: []corev1.Volume{{Name: "models", VolumeSource: corev1.VolumeSource{
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: engine.ArtifactsClaim},
				}}},
			}},
		},
	}
}

// finalize removes the artifact files once no deployment references them
// and no preparation Job is running, then releases the finalizer.
func (r *ModelArtifactReconciler) finalize(ctx context.Context, a *v1alpha1.ModelArtifact) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(a, v1alpha1.ArtifactFinalizer) {
		return ctrl.Result{}, nil
	}
	deployments := &v1alpha1.ModelDeploymentList{}
	if err := r.List(ctx, deployments, client.InNamespace(a.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	for _, d := range deployments.Items {
		if d.Spec.ArtifactRef == a.Name {
			return ctrl.Result{RequeueAfter: cleanupInterval}, nil
		}
	}
	jobs := &batchv1.JobList{}
	if err := r.List(ctx, jobs, client.InNamespace(a.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	for i := range jobs.Items {
		j := &jobs.Items[i]
		if owner := metav1.GetControllerOf(j); owner != nil && owner.UID == a.UID && j.Status.Succeeded == 0 && j.Status.Failed == 0 {
			return ctrl.Result{RequeueAfter: cleanupInterval}, nil
		}
	}

	uid := string(a.UID)
	if len(uid) > 8 {
		uid = uid[:8]
	}
	name := a.Name + "-gc-" + uid
	job := &batchv1.Job{}
	err := r.Get(ctx, types.NamespacedName{Name: name, Namespace: a.Namespace}, job)
	if apierrors.IsNotFound(err) {
		job = r.preparerJob(name, a.Namespace, 1, corev1.Container{Name: "cleanup", Env: []corev1.EnvVar{
			{Name: preparer.EnvMode, Value: preparer.ModeCleanup},
			{Name: preparer.EnvArtifactID, Value: a.Name},
		}})
		ttl := int32(cleanupJobTTL)
		job.Spec.TTLSecondsAfterFinished = &ttl
		if err = r.Create(ctx, job); err != nil {
			return ctrl.Result{}, client.IgnoreAlreadyExists(err)
		}
		logf.FromContext(ctx).Info("created cleanup job", "job", name)
		return ctrl.Result{RequeueAfter: preparingInterval}, nil
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	if job.Status.Succeeded == 0 {
		return ctrl.Result{RequeueAfter: cleanupInterval}, nil
	}
	controllerutil.RemoveFinalizer(a, v1alpha1.ArtifactFinalizer)
	if err = r.Update(ctx, a); err != nil {
		return ctrl.Result{}, fmt.Errorf("remove finalizer: %w", err)
	}
	return ctrl.Result{}, nil
}

// SetupWithManager registers the controller and its watches.
func (r *ModelArtifactReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&v1alpha1.ModelArtifact{}).
		Owns(&batchv1.Job{}).
		Named("modelartifact").
		Complete(r)
}
