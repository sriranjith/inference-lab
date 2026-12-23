package platform

import (
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1alpha1 "inference.local/lab/api/v1alpha1"
	"inference.local/lab/internal/dynamicload"
)

func deployment(generation, observed int64, cond *metav1.Condition) *v1alpha1.ModelDeployment {
	md := &v1alpha1.ModelDeployment{ObjectMeta: metav1.ObjectMeta{Name: "m", Generation: generation}}
	md.Status.ObservedGeneration = observed
	if cond != nil {
		cond.Type = v1alpha1.ConditionReady
		md.Status.Conditions = []metav1.Condition{*cond}
	}
	return md
}

func TestDeploymentStatus(t *testing.T) {
	zero := int32(0)
	suspended := deployment(1, 1, nil)
	suspended.Spec.Replicas = &zero
	suspended.Annotations = map[string]string{dynamicload.AnnotationEnabled: "true"}
	stopping := deployment(1, 1, nil)
	stopping.DeletionTimestamp = &metav1.Time{}

	for _, tc := range []struct {
		name string
		md   *v1alpha1.ModelDeployment
		want Status
	}{
		{"not deployed", nil, StatusNotDeployed},
		{"stopping", stopping, StatusStopping},
		{"suspended", suspended, StatusSuspended},
		{"stale generation", deployment(2, 1, &metav1.Condition{Status: metav1.ConditionTrue}), StatusDeploying},
		{"no condition", deployment(1, 1, nil), StatusDeploying},
		{"ready", deployment(1, 1, &metav1.Condition{Status: metav1.ConditionTrue}), StatusReady},
		{"probe failing", deployment(1, 1, &metav1.Condition{Status: metav1.ConditionFalse, Reason: v1alpha1.ReasonReadinessProbeFailed}), StatusNotReady},
		{"oom", deployment(1, 1, &metav1.Condition{Status: metav1.ConditionFalse, Reason: v1alpha1.ReasonOOMKilled}), StatusFailed},
		{"waiting", deployment(1, 1, &metav1.Condition{Status: metav1.ConditionFalse, Reason: v1alpha1.ReasonWaitingForDeployment}), StatusDeploying},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := DeploymentStatus(tc.md); got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestArtifactPhase(t *testing.T) {
	deleting := &v1alpha1.ModelArtifact{}
	deleting.DeletionTimestamp = &metav1.Time{}
	ready := &v1alpha1.ModelArtifact{Status: v1alpha1.ModelArtifactStatus{Phase: v1alpha1.ArtifactReady}}
	for _, tc := range []struct {
		a    *v1alpha1.ModelArtifact
		want string
	}{
		{nil, ArtifactRegistered},
		{deleting, ArtifactDeleting},
		{&v1alpha1.ModelArtifact{}, v1alpha1.ArtifactPreparing},
		{ready, v1alpha1.ArtifactReady},
	} {
		if got := ArtifactPhase(tc.a); got != tc.want {
			t.Errorf("got %s, want %s", got, tc.want)
		}
	}
}

func TestModelResourceRoundTrip(t *testing.T) {
	hosted := Model{ID: "m", Name: "M", Repository: "org/model", Quantization: "Q4", Image: "img", Runtime: v1alpha1.RuntimeLlamaCPP, Description: "d"}
	if got := ModelFromResource(hosted.Resource("ns")); got != hosted {
		t.Fatalf("hosted round trip: %+v", got)
	}
	external := Model{ID: "x", Name: "X", OpenAIModel: "provider", Repository: "ignored"}
	got := ModelFromResource(external.Resource("ns"))
	if !got.IsExternal() || got.Repository != "" {
		t.Fatalf("external model kept hosted fields: %+v", got)
	}
}

func TestParseRuntimeMetricsAggregatesEngines(t *testing.T) {
	in := "vllm:num_requests_running{engine=\"0\"} 2\nvllm:num_requests_running{engine=\"1\"} 3\n" +
		"vllm:kv_cache_usage_perc{engine=\"0\"} 0.3\nvllm:kv_cache_usage_perc{engine=\"1\"} 0.4\n" +
		"vllm:generation_tokens_total{model=\"m\"} 15\n"
	m, err := ParseRuntimeMetrics(strings.NewReader(in))
	if err != nil || m["requestsRunning"] != 5 || m["kvCacheUsage"] != .4 || m["generationTokens"] != 15 {
		t.Fatalf("metrics: %v %v", m, err)
	}
}

func TestToMapOmitsEmpty(t *testing.T) {
	if ToMap(&v1alpha1.ModelArtifactStatus{}) != nil {
		t.Fatal("empty status should map to nil")
	}
	if m := ToMap(&v1alpha1.ModelArtifactStatus{Phase: v1alpha1.ArtifactReady}); m["phase"] != v1alpha1.ArtifactReady {
		t.Fatalf("unexpected map: %v", m)
	}
}
