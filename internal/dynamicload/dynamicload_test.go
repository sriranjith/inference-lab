package dynamicload

import (
	"context"
	"strconv"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1alpha1 "inference.local/lab/api/v1alpha1"
)

var key = types.NamespacedName{Namespace: "lab", Name: "sample"}

func newClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	s := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(s).WithObjects(objs...).WithStatusSubresource(&v1alpha1.ModelDeployment{}).Build()
}

func deployment(replicas int32, annotations map[string]string) *v1alpha1.ModelDeployment {
	return &v1alpha1.ModelDeployment{
		ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: key.Namespace, Annotations: annotations},
		Spec:       v1alpha1.ModelDeploymentSpec{Runtime: v1alpha1.RuntimeVLLM, Replicas: &replicas},
	}
}

func get(t *testing.T, c client.Client) *v1alpha1.ModelDeployment {
	t.Helper()
	md := &v1alpha1.ModelDeployment{}
	if err := c.Get(context.Background(), key, md); err != nil {
		t.Fatal(err)
	}
	return md
}

func TestLeasesAndIdle(t *testing.T) {
	now := time.Now()
	c := newClient(t, deployment(0, map[string]string{
		AnnotationEnabled: "true", AnnotationIdleSeconds: "60", AnnotationReplicas: "2",
		AnnotationLastUsed: strconv.FormatInt(now.Add(-2*time.Minute).Unix(), 10),
	}))
	release1, err := Acquire(context.Background(), c, key)
	if err != nil {
		t.Fatal(err)
	}
	release2, err := Acquire(context.Background(), c, key)
	if err != nil {
		t.Fatal(err)
	}
	md := get(t, c)
	if *md.Spec.Replicas != 2 {
		t.Fatalf("wanted 2 replicas, got %d", *md.Spec.Replicas)
	}
	later := now.Add(2 * time.Minute)
	if changed, err := SuspendIdle(md, later); err != nil || changed {
		t.Fatalf("suspended active requests: %v %v", changed, err)
	}
	release1()
	if changed, err := SuspendIdle(get(t, c), later); err != nil || changed {
		t.Fatalf("suspended remaining request: %v %v", changed, err)
	}
	release2()
	md = get(t, c)
	if changed, err := SuspendIdle(md, later); err != nil || !changed || *md.Spec.Replicas != 0 {
		t.Fatalf("idle model not suspended: %v %v", changed, err)
	}
}

func TestSuspendRejectsInvalidLeaseState(t *testing.T) {
	md := deployment(1, map[string]string{AnnotationEnabled: "true", AnnotationIdleSeconds: "60", AnnotationLastUsed: "1", AnnotationLeases: "invalid"})
	if changed, err := SuspendIdle(md, time.Now()); err == nil || changed {
		t.Fatal("invalid state should prevent suspension")
	}
}

func TestAcquireIsNoopWhenDisabled(t *testing.T) {
	c := newClient(t, deployment(1, nil))
	release, err := Acquire(context.Background(), c, key)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if md := get(t, c); md.Annotations[AnnotationLeases] != "" {
		t.Fatalf("lease recorded: %v", md.Annotations)
	}
}

func TestConfigure(t *testing.T) {
	c := newClient(t, deployment(1, nil))
	ctx := context.Background()
	if err := Configure(ctx, c, key, true, 30); err == nil {
		t.Fatal("short idle timeout accepted")
	}
	if err := Configure(ctx, c, key, true, 60); err != nil {
		t.Fatal(err)
	}
	md := get(t, c)
	if !Enabled(md) || md.Annotations[AnnotationReplicas] != "1" || IdleSeconds(md) != 60 {
		t.Fatalf("policy not persisted: %v", md.Annotations)
	}
	if err := Configure(ctx, c, key, false, 0); err != nil {
		t.Fatal(err)
	}
	if md := get(t, c); Enabled(md) || len(md.Annotations) != 0 || *md.Spec.Replicas != 1 {
		t.Fatalf("policy not cleared: %v", md.Annotations)
	}
}

func TestConfigureRejectsLlamaCPP(t *testing.T) {
	md := deployment(1, nil)
	md.Spec.Runtime = v1alpha1.RuntimeLlamaCPP
	if err := Configure(context.Background(), newClient(t, md), key, true, 60); err == nil {
		t.Fatal("llama.cpp accepted")
	}
}

func TestSuspenderSweep(t *testing.T) {
	c := newClient(t, deployment(1, map[string]string{AnnotationEnabled: "true", AnnotationIdleSeconds: "60", AnnotationReplicas: "1", AnnotationLastUsed: "1"}))
	s := &Suspender{Client: c, Namespace: key.Namespace}
	s.sweep(context.Background(), func(err error, msg string, _ ...any) { t.Fatalf("%s: %v", msg, err) })
	if n := *get(t, c).Spec.Replicas; n != 0 {
		t.Fatalf("replicas = %d", n)
	}
}
