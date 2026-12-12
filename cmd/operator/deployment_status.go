package main

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
)

func deploymentFailure(pods []corev1.Pod, fallback, message string) (string, string) {
	var runningUnready bool
	for _, p := range pods {
		if p.DeletionTimestamp != nil {
			continue
		}
		for _, cs := range p.Status.ContainerStatuses {
			if cs.Name == "server" && cs.State.Running != nil && cs.Started != nil && *cs.Started && !cs.Ready {
				runningUnready = true
			}
			if t := cs.LastTerminationState.Terminated; t != nil && t.Reason == "OOMKilled" {
				return "OOMKilled", "Model exceeded its memory limit; increase memory and retry"
			}
			if w := cs.State.Waiting; w != nil {
				switch w.Reason {
				case "ImagePullBackOff", "ErrImagePull", "CrashLoopBackOff", "CreateContainerConfigError", "InvalidImageName":
					text := w.Message
					if text == "" {
						text = w.Reason
					}
					if len(text) > 300 {
						text = text[:300]
					}
					return w.Reason, strings.TrimSpace(text)
				}
			}
			if t := cs.State.Terminated; t != nil && t.ExitCode != 0 {
				return "RuntimeFailed", fmt.Sprintf("Runtime exited with code %d (%s)", t.ExitCode, t.Reason)
			}
		}
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse && c.Reason == "Unschedulable" {
				return "Unschedulable", c.Message
			}
		}
	}
	if runningUnready {
		return "ReadinessProbeFailed", message
	}
	return fallback, message
}
func (r *reconciler) waiting(ctx context.Context, m *unstructured.Unstructured, reason, message string) (ctrl.Result, error) {
	if err := r.updateReadyCondition(ctx, m, "False", reason, message); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
}

func (r *reconciler) updateReadyCondition(ctx context.Context, model *unstructured.Unstructured, status, reason, message string) error {
	previous, _, _ := unstructured.NestedMap(model.Object, "status")
	lastTransition := time.Now().UTC().Format(time.RFC3339)
	old, _, _ := unstructured.NestedSlice(model.Object, "status", "conditions")
	if len(old) > 0 {
		if condition, ok := old[0].(map[string]any); ok && condition["status"] == status {
			if timestamp, ok := condition["lastTransitionTime"].(string); ok {
				lastTransition = timestamp
			}
		}
	}
	generation := model.GetGeneration()
	conditions := []any{map[string]any{
		"type":               "Ready",
		"status":             status,
		"reason":             reason,
		"message":            message,
		"observedGeneration": generation,
		"lastTransitionTime": lastTransition,
	}}
	_ = unstructured.SetNestedField(model.Object, generation, "status", "observedGeneration")
	_ = unstructured.SetNestedSlice(model.Object, conditions, "status", "conditions")
	next, _, _ := unstructured.NestedMap(model.Object, "status")
	if reflect.DeepEqual(previous, next) {
		return nil
	}
	return r.Status().Update(ctx, model)
}
