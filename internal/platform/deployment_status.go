package platform

import (
	"context"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func (s *server) modelStatus(ctx context.Context, m model, cfg openAIConfig) (string, *unstructured.Unstructured, error) {
	if m.OpenAIModel == "" {
		return s.status(ctx, m.ID)
	}
	if cfg.apiKey == "" {
		return "NOT_READY", nil, nil
	}
	return "READY", nil, nil
}

func (s *server) status(ctx context.Context, id string) (string, *unstructured.Unstructured, error) {
	d, err := s.deployments.Get(ctx, id, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "NOT_DEPLOYED", nil, nil
	}
	if err != nil {
		return "UNKNOWN", nil, err
	}
	if d.GetDeletionTimestamp() != nil {
		return "STOPPING", d, nil
	}
	if replicas, found, _ := unstructured.NestedInt64(d.Object, "spec", "replicas"); found && replicas == 0 && dynamicEnabled(d) {
		return "SUSPENDED", d, nil
	}
	generation, _, _ := unstructured.NestedInt64(d.Object, "status", "observedGeneration")
	if generation != d.GetGeneration() {
		return "DEPLOYING", d, nil
	}
	ready := readyCondition(d)
	switch ready["status"] {
	case "True":
		return "READY", d, nil
	case "False":
		switch ready["reason"] {
		case "ReadinessProbeFailed":
			return "NOT_READY", d, nil
		case "OOMKilled", "ImagePullBackOff", "ErrImagePull", "CrashLoopBackOff", "CreateContainerConfigError", "InvalidImageName", "RuntimeFailed", "Unschedulable", "ArtifactNotFound":
			return "FAILED", d, nil
		}
	}
	return "DEPLOYING", d, nil
}

func readyCondition(deployment *unstructured.Unstructured) map[string]any {
	conditions, _, _ := unstructured.NestedSlice(deployment.Object, "status", "conditions")
	for _, item := range conditions {
		if condition, ok := item.(map[string]any); ok && condition["type"] == "Ready" {
			return condition
		}
	}
	return nil
}
