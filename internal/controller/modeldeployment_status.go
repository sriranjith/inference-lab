package controller

import (
	"context"
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/engine"
)

const maxFailureMessage = 300

// Container waiting reasons that indicate a failed rollout.
var failedWaitingReasons = map[string]bool{
	"ImagePullBackOff":           true,
	"ErrImagePull":               true,
	"CrashLoopBackOff":           true,
	"CreateContainerConfigError": true,
	"InvalidImageName":           true,
}

// rolloutStatus derives the Ready condition from the owned Deployment and,
// while it is not ready, from its Pods.
func (r *ModelDeploymentReconciler) rolloutStatus(ctx context.Context, dep *appsv1.Deployment, labels map[string]string, replicas int32) (metav1.ConditionStatus, string, string, error) {
	message := fmt.Sprintf("%d/%d replicas ready", dep.Status.ReadyReplicas, replicas)
	if replicas > 0 && dep.Status.ObservedGeneration >= dep.Generation && dep.Status.ReadyReplicas == replicas {
		return metav1.ConditionTrue, v1alpha1.ReasonDeploymentReady, message, nil
	}
	pods := &corev1.PodList{}
	if err := r.List(ctx, pods, client.InNamespace(dep.Namespace), client.MatchingLabels(labels)); err != nil {
		return "", "", "", fmt.Errorf("list model server pods: %w", err)
	}
	reason, message := deploymentFailure(pods.Items, v1alpha1.ReasonWaitingForDeployment, message)
	return metav1.ConditionFalse, reason, message, nil
}

// deploymentFailure inspects Pods for a terminal or diagnosable failure and
// returns its reason and message, or the fallback when none is found.
func deploymentFailure(pods []corev1.Pod, fallback, message string) (string, string) {
	var runningUnready bool
	for _, p := range pods {
		if p.DeletionTimestamp != nil {
			continue
		}
		for _, cs := range p.Status.ContainerStatuses {
			if cs.Name == engine.ContainerName && cs.State.Running != nil && cs.Started != nil && *cs.Started && !cs.Ready {
				runningUnready = true
			}
			if t := cs.LastTerminationState.Terminated; t != nil && t.Reason == v1alpha1.ReasonOOMKilled {
				return v1alpha1.ReasonOOMKilled, "Model exceeded its memory limit; increase memory and retry"
			}
			if w := cs.State.Waiting; w != nil && failedWaitingReasons[w.Reason] {
				text := w.Message
				if text == "" {
					text = w.Reason
				}
				return w.Reason, strings.TrimSpace(truncate(text, maxFailureMessage))
			}
			if t := cs.State.Terminated; t != nil && t.ExitCode != 0 {
				return v1alpha1.ReasonRuntimeFailed, fmt.Sprintf("Runtime exited with code %d (%s)", t.ExitCode, t.Reason)
			}
		}
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && c.Reason == corev1.PodReasonUnschedulable {
				return v1alpha1.ReasonUnschedulable, c.Message
			}
		}
	}
	if runningUnready {
		return v1alpha1.ReasonReadinessProbeFailed, message
	}
	return fallback, message
}

// waiting records a not-ready condition and retries shortly.
func (r *ModelDeploymentReconciler) waiting(ctx context.Context, md *v1alpha1.ModelDeployment, reason, message string) (ctrl.Result, error) {
	if err := r.setReady(ctx, md, metav1.ConditionFalse, reason, message); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: waitingInterval}, nil
}

// setReady writes the Ready condition, preserving lastTransitionTime when the
// status is unchanged, and skips the API call when nothing changed.
func (r *ModelDeploymentReconciler) setReady(ctx context.Context, md *v1alpha1.ModelDeployment, status metav1.ConditionStatus, reason, message string) error {
	previous := md.Status.DeepCopy()
	md.Status.ObservedGeneration = md.Generation
	meta.SetStatusCondition(&md.Status.Conditions, metav1.Condition{
		Type:               v1alpha1.ConditionReady,
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: md.Generation,
	})
	if equality.Semantic.DeepEqual(*previous, md.Status) {
		return nil
	}
	if err := r.Status().Update(ctx, md); err != nil {
		return fmt.Errorf("update ModelDeployment status: %w", err)
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
