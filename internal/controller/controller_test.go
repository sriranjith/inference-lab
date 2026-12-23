package controller

import (
	"context"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1alpha1 "inference.local/lab/api/v1alpha1"
)

const ns = "inference-lab"

func newClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	s := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, v1alpha1.AddToScheme} {
		if err := add(s); err != nil {
			t.Fatal(err)
		}
	}
	return fake.NewClientBuilder().WithScheme(s).WithObjects(objs...).
		WithStatusSubresource(&v1alpha1.ModelDeployment{}, &v1alpha1.ModelArtifact{}).
		WithIndex(&v1alpha1.ModelDeployment{}, artifactRefIndex, indexArtifactRef).
		Build()
}

func sampleDeployment(name string, mutate func(*v1alpha1.ModelDeployment)) *v1alpha1.ModelDeployment {
	replicas := int32(1)
	d := &v1alpha1.ModelDeployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: v1alpha1.ModelDeploymentSpec{
			Replicas:  &replicas,
			Runtime:   v1alpha1.RuntimeLlamaCPP,
			Image:     "llama:test",
			Model:     v1alpha1.ModelSource{Repository: "org/repo", Quantization: "Q4"},
			Resources: v1alpha1.ResourceSettings{CPU: "1", Memory: "2Gi"},
		},
	}
	if mutate != nil {
		mutate(d)
	}
	return d
}

func reconcileDeployment(t *testing.T, c client.Client, name string) *v1alpha1.ModelDeployment {
	t.Helper()
	r := &ModelDeploymentReconciler{Client: c}
	key := types.NamespacedName{Namespace: ns, Name: name}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	out := &v1alpha1.ModelDeployment{}
	if err := c.Get(context.Background(), key, out); err != nil {
		t.Fatal(err)
	}
	return out
}

func readyReason(t *testing.T, d *v1alpha1.ModelDeployment) string {
	t.Helper()
	cond := meta.FindStatusCondition(d.Status.Conditions, v1alpha1.ConditionReady)
	if cond == nil {
		t.Fatalf("no Ready condition: %+v", d.Status)
	}
	return cond.Reason
}

func TestReconcileCreatesOwnedWorkloadFromReadyArtifact(t *testing.T) {
	artifact := &v1alpha1.ModelArtifact{
		ObjectMeta: metav1.ObjectMeta{Name: "qwen", Namespace: ns},
		Spec:       v1alpha1.ModelArtifactSpec{Format: v1alpha1.FormatGGUF, Repository: "org/repo", Revision: "main", Filename: "m.gguf", Attempt: 1},
		Status: v1alpha1.ModelArtifactStatus{Phase: v1alpha1.ArtifactReady,
			PreparedArtifact: v1alpha1.PreparedArtifact{Path: "artifacts/qwen/abc/m.gguf"}},
	}
	md := sampleDeployment("qwen", func(d *v1alpha1.ModelDeployment) {
		d.Spec.ArtifactRef = "qwen"
		d.Spec.RuntimeProfile = &v1alpha1.RuntimeProfile{ID: "p", Version: "1", ArtifactFormat: "gguf", OS: "linux", Architecture: "amd64,arm64", Accelerator: "cpu"}
	})
	c := newClient(t, artifact, md)

	got := reconcileDeployment(t, c, "qwen")

	dep := &appsv1.Deployment{}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: "qwen"}, dep); err != nil {
		t.Fatal(err)
	}
	if owner := metav1.GetControllerOf(dep); owner == nil || owner.Kind != "ModelDeployment" || owner.Name != "qwen" {
		t.Fatalf("deployment not owned by ModelDeployment: %+v", dep.OwnerReferences)
	}
	container := dep.Spec.Template.Spec.Containers[0]
	if args := strings.Join(container.Args, " "); !strings.Contains(args, "--model /models/artifacts/qwen/abc/m.gguf") {
		t.Fatalf("unexpected args: %s", args)
	}
	if cpu := container.Resources.Limits[corev1.ResourceCPU]; cpu.String() != "1" {
		t.Fatalf("cpu limit = %s", cpu.String())
	}
	if dep.Spec.Template.Spec.Affinity == nil || dep.Spec.Template.Spec.NodeSelector[corev1.LabelOSStable] != "linux" {
		t.Fatalf("multi-arch profile should use node affinity: %+v", dep.Spec.Template.Spec)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: "qwen"}, &corev1.Service{}); err != nil {
		t.Fatal(err)
	}
	if reason := readyReason(t, got); reason != v1alpha1.ReasonWaitingForDeployment {
		t.Fatalf("reason = %s", reason)
	}
	if got.Status.ObservedGeneration != got.Generation {
		t.Fatalf("observedGeneration %d != generation %d", got.Status.ObservedGeneration, got.Generation)
	}
}

func TestReconcileWaitingReasons(t *testing.T) {
	ggufArtifact := &v1alpha1.ModelArtifact{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: ns},
		Spec:       v1alpha1.ModelArtifactSpec{Format: v1alpha1.FormatGGUF, Repository: "org/repo", Revision: "main", Filename: "m.gguf"},
	}
	for _, tc := range []struct {
		name   string
		objs   []client.Object
		mutate func(*v1alpha1.ModelDeployment)
		want   string
	}{
		{"missing artifact", nil, func(d *v1alpha1.ModelDeployment) { d.Spec.ArtifactRef = "absent" }, v1alpha1.ReasonArtifactNotFound},
		{"format mismatch", []client.Object{ggufArtifact}, func(d *v1alpha1.ModelDeployment) {
			d.Spec.Runtime = v1alpha1.RuntimeVLLM
			d.Spec.ArtifactRef = "a"
		}, v1alpha1.ReasonUnsupportedArtifactFormat},
		{"artifact not ready", []client.Object{ggufArtifact}, func(d *v1alpha1.ModelDeployment) { d.Spec.ArtifactRef = "a" }, v1alpha1.ReasonArtifactNotReady},
		{"invalid resources", nil, func(d *v1alpha1.ModelDeployment) { d.Spec.Resources.CPU = "lots" }, v1alpha1.ReasonInvalidResources},
		{"unsupported runtime", nil, func(d *v1alpha1.ModelDeployment) { d.Spec.Runtime = "tgi" }, v1alpha1.ReasonUnsupportedRuntime},
		{"invalid runtime configuration", nil, func(d *v1alpha1.ModelDeployment) { d.Spec.Runtime = v1alpha1.RuntimeVLLM }, v1alpha1.ReasonInvalidRuntimeConfiguration},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newClient(t, append(tc.objs, sampleDeployment("m", tc.mutate))...)
			if reason := readyReason(t, reconcileDeployment(t, c, "m")); reason != tc.want {
				t.Fatalf("reason = %s, want %s", reason, tc.want)
			}
		})
	}
}

func TestReconcilePreservesTransitionTimeWhenStatusUnchanged(t *testing.T) {
	c := newClient(t, sampleDeployment("m", func(d *v1alpha1.ModelDeployment) { d.Spec.ArtifactRef = "absent" }))
	first := meta.FindStatusCondition(reconcileDeployment(t, c, "m").Status.Conditions, v1alpha1.ConditionReady)
	second := meta.FindStatusCondition(reconcileDeployment(t, c, "m").Status.Conditions, v1alpha1.ConditionReady)
	if !first.LastTransitionTime.Equal(&second.LastTransitionTime) {
		t.Fatalf("transition time changed: %v -> %v", first.LastTransitionTime, second.LastTransitionTime)
	}
}

func TestDeploymentsForArtifact(t *testing.T) {
	c := newClient(t,
		sampleDeployment("uses", func(d *v1alpha1.ModelDeployment) { d.Spec.ArtifactRef = "a" }),
		sampleDeployment("other", nil),
	)
	r := &ModelDeploymentReconciler{Client: c}
	reqs := r.deploymentsForArtifact(context.Background(), &v1alpha1.ModelArtifact{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: ns}})
	if len(reqs) != 1 || reqs[0].Name != "uses" {
		t.Fatalf("requests = %v", reqs)
	}
}

func TestDeploymentFailure(t *testing.T) {
	started := true
	runningUnready := corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
		Name: "server", Started: &started, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
	}}}}
	waiting := func(reason, message string) []corev1.Pod {
		return []corev1.Pod{{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: message}}}}}}}
	}
	cases := []struct {
		name string
		pods []corev1.Pod
		want string
	}{
		{"image pull", waiting("ImagePullBackOff", "pull failed"), "ImagePullBackOff"},
		{"crash", waiting("CrashLoopBackOff", ""), "CrashLoopBackOff"},
		{"benign waiting", waiting("ContainerCreating", ""), v1alpha1.ReasonWaitingForDeployment},
		{"unschedulable", []corev1.Pod{{Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: "Insufficient cpu"}}}}}, v1alpha1.ReasonUnschedulable},
		{"oom", []corev1.Pod{{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "OOMKilled"}}}}}}}, v1alpha1.ReasonOOMKilled},
		{"starting", nil, v1alpha1.ReasonWaitingForDeployment},
		{"readiness lost after startup", []corev1.Pod{runningUnready}, v1alpha1.ReasonReadinessProbeFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, _ := deploymentFailure(tc.pods, v1alpha1.ReasonWaitingForDeployment, "waiting"); got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
}

func TestArtifactLifecycle(t *testing.T) {
	ctx := context.Background()
	key := types.NamespacedName{Namespace: ns, Name: "qwen"}
	c := newClient(t, &v1alpha1.ModelArtifact{
		ObjectMeta: metav1.ObjectMeta{Name: "qwen", Namespace: ns},
		Spec:       v1alpha1.ModelArtifactSpec{Repository: "org/repo", Revision: "main", Filename: "m.gguf"},
	})
	r := &ModelArtifactReconciler{Client: c, PreparerImage: "preparer:test", PreparerPullPolicy: corev1.PullNever}
	reconcile := func() *v1alpha1.ModelArtifact {
		t.Helper()
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
		a := &v1alpha1.ModelArtifact{}
		if err := c.Get(ctx, key, a); err != nil {
			t.Fatal(err)
		}
		return a
	}

	if a := reconcile(); len(a.Finalizers) != 1 || a.Finalizers[0] != v1alpha1.ArtifactFinalizer {
		t.Fatalf("finalizer not added: %v", a.Finalizers)
	}
	reconcile()
	job := &batchv1.Job{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: "qwen-a1"}, job); err != nil {
		t.Fatalf("prepare job not created: %v", err)
	}
	container := job.Spec.Template.Spec.Containers[0]
	env := map[string]string{}
	for _, e := range container.Env {
		env[e.Name] = e.Value
	}
	if env["FORMAT"] != v1alpha1.FormatGGUF || env["FILENAME"] != "m.gguf" || container.ImagePullPolicy != corev1.PullNever {
		t.Fatalf("job container: %+v", container)
	}
	if a := reconcile(); a.Status.Phase != v1alpha1.ArtifactPreparing || a.Status.Job != "qwen-a1" {
		t.Fatalf("status while running: %+v", a.Status)
	}

	job.Status.Succeeded = 1
	if err := c.Status().Update(ctx, job); err != nil {
		t.Fatal(err)
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "qwen-a1-x", Namespace: ns, Labels: map[string]string{batchv1.JobNameLabel: "qwen-a1"}},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "preparer", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			Message: `{"resolvedRevision":"abc","sha256":"def","sizeBytes":42,"path":"artifacts/qwen/abc/m.gguf"}`,
		}}}}},
	}
	if err := c.Create(ctx, pod); err != nil {
		t.Fatal(err)
	}
	a := reconcile()
	if !a.IsReady() || a.Status.SizeBytes != 42 || a.Status.Path != "artifacts/qwen/abc/m.gguf" {
		t.Fatalf("artifact not ready: %+v", a.Status)
	}
}

func TestApplyTerminationFailure(t *testing.T) {
	var status v1alpha1.ModelArtifactStatus
	applyTermination(&status, &corev1.ContainerStateTerminated{ExitCode: 1, Message: strings.Repeat("x", 600) + "tail"})
	if status.Phase != v1alpha1.ArtifactFailed || len(status.Message) != maxArtifactMessage || !strings.HasSuffix(status.Message, "tail") {
		t.Fatalf("status = %+v", status)
	}
	applyTermination(&status, &corev1.ContainerStateTerminated{Message: "not json"})
	if status.Phase != v1alpha1.ArtifactFailed || !strings.Contains(status.Message, "manifest") {
		t.Fatalf("status = %+v", status)
	}
}
