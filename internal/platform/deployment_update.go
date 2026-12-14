package platform

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

var cpuPattern = regexp.MustCompile(`^([1-9][0-9]*m|[1-9][0-9]*)$`)
var memPattern = regexp.MustCompile(`^[1-9][0-9]*(Mi|Gi)$`)

type vllmConfig struct {
	DType       string `json:"dtype"`
	MaxModelLen int64  `json:"maxModelLen"`
	MaxNumSeqs  int64  `json:"maxNumSeqs"`
	KVCacheMiB  int64  `json:"kvCacheMiB"`
	OMPThreads  int64  `json:"ompThreads"`
}
type deploymentConfig struct {
	ProfileID string      `json:"profileId,omitempty"`
	CPU       string      `json:"cpu"`
	Memory    string      `json:"memory"`
	Replicas  int64       `json:"replicas"`
	VLLM      *vllmConfig `json:"vllm,omitempty"`
}

func validateDeployment(c deploymentConfig, runtime string) error {
	if c.Replicas < 1 || c.Replicas > 3 || !cpuPattern.MatchString(c.CPU) || !memPattern.MatchString(c.Memory) {
		return fmt.Errorf("replicas must be 1–3; use CPU such as 1 or 500m and memory such as 4Gi")
	}
	cpu, e := resource.ParseQuantity(c.CPU)
	if e != nil || cpu.Sign() <= 0 {
		return fmt.Errorf("invalid CPU")
	}
	mem, e := resource.ParseQuantity(c.Memory)
	if e != nil || mem.Sign() <= 0 {
		return fmt.Errorf("invalid memory")
	}
	if c.VLLM != nil {
		v := c.VLLM
		if runtime != "vllm" {
			return fmt.Errorf("vLLM settings require the vLLM runtime")
		}
		if v.DType != "float32" && v.DType != "bfloat16" {
			return fmt.Errorf("dtype must be float32 or bfloat16")
		}
		if v.MaxModelLen < 128 || v.MaxModelLen > 32768 || v.MaxNumSeqs < 1 || v.MaxNumSeqs > 64 || v.KVCacheMiB < 16 || v.KVCacheMiB > 8192 || v.OMPThreads < 1 || v.OMPThreads > 32 {
			return fmt.Errorf("vLLM configuration is outside supported bounds")
		}
	}
	return nil
}
func configMap(c *vllmConfig) map[string]interface{} {
	return map[string]interface{}{"dtype": c.DType, "maxModelLen": c.MaxModelLen, "maxNumSeqs": c.MaxNumSeqs, "kvCacheMiB": c.KVCacheMiB, "ompThreads": c.OMPThreads}
}
func (s *server) updateDeployment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	m, ok := s.hostedModel(w, r, id)
	if !ok {
		return
	}
	var cfg deploymentConfig
	if !decode(w, r, &cfg) {
		return
	}
	cfg.CPU = strings.TrimSpace(cfg.CPU)
	cfg.Memory = strings.TrimSpace(cfg.Memory)
	d, err := s.deployments.Get(r.Context(), id, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		fail(w, 404, "deployment not found")
		return
	}
	if err != nil {
		fail(w, 503, "could not read deployment")
		return
	}
	runtimeName, _, _ := unstructured.NestedString(d.Object, "spec", "runtime")
	if runtimeName == "" {
		runtimeName = m.Runtime
	}
	if err = validateDeployment(cfg, runtimeName); err != nil {
		fail(w, 400, err.Error())
		return
	}
	if d.GetDeletionTimestamp() != nil {
		fail(w, 409, "deployment is stopping")
		return
	}
	if dynamicEnabled(d) {
		fail(w, 409, "disable dynamic loading before changing deployment resources")
		return
	}
	_ = unstructured.SetNestedField(d.Object, cfg.CPU, "spec", "resources", "cpu")
	_ = unstructured.SetNestedField(d.Object, cfg.Memory, "spec", "resources", "memory")
	_ = unstructured.SetNestedField(d.Object, cfg.Replicas, "spec", "replicas")
	if cfg.VLLM != nil {
		_ = unstructured.SetNestedMap(d.Object, configMap(cfg.VLLM), "spec", "vllm")
	}
	_, err = s.deployments.Update(r.Context(), d, metav1.UpdateOptions{})
	if apierrors.IsConflict(err) {
		fail(w, 409, "deployment changed; refresh and retry")
		return
	}
	if err != nil {
		fail(w, 503, "could not update deployment")
		return
	}
	output(w, 202, map[string]string{"status": "DEPLOYING"})
}
