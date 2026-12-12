package main

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
)

func TestDeploymentFailure(t *testing.T) {
	started := true
	runningUnready := corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
		Name: "server", Started: &started, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
	}}}}
	cases := []struct {
		name string
		pods []corev1.Pod
		want string
	}{
		{"waiting", []corev1.Pod{{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "pull failed"}}}}}}}, "ImagePullBackOff"},
		{"crash", []corev1.Pod{{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}}}}}}}, "CrashLoopBackOff"},
		{"scheduled", []corev1.Pod{{Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: "Insufficient cpu"}}}}}, "Unschedulable"},
		{"starting", nil, "WaitingForDeployment"},
		{"readiness lost after startup", []corev1.Pod{runningUnready}, "ReadinessProbeFailed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := deploymentFailure(tc.pods, "WaitingForDeployment", "waiting")
			if got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
}
