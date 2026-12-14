package platform

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"inference.local/lab/internal/benchmark"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const guideLabel = "inference.local/guidellm"
const guideMetadata = "inference.local/experiment"

type guideRequest struct {
	Route       string   `json:"route,omitempty"`
	Models      []string `json:"models"`
	Prompts     []string `json:"prompts"`
	Requests    int      `json:"requests"`
	Concurrency int      `json:"concurrency"`
	MaxTokens   int      `json:"maxTokens"`
}
type guideTarget struct {
	Model         model          `json:"model"`
	Deployment    map[string]any `json:"deployment"`
	DeploymentUID string         `json:"deploymentUID"`
	Generation    int64          `json:"generation"`
	Artifact      map[string]any `json:"artifact"`
	ArtifactSpec  map[string]any `json:"artifactSpec"`
}
type guideExperiment struct {
	ID       string        `json:"id"`
	Created  string        `json:"created"`
	Status   string        `json:"status"`
	Message  string        `json:"message,omitempty"`
	Workload guideRequest  `json:"workload"`
	Targets  []guideTarget `json:"targets"`
}

func (s *server) createGuideExperiment(w http.ResponseWriter, r *http.Request) {
	var req guideRequest
	if !decode(w, r, &req) {
		return
	}
	if req.Route == "" {
		req.Route = "direct"
	}
	if req.Route != "direct" && req.Route != "gateway" {
		fail(w, 400, "invalid benchmark route")
		return
	}
	if len(req.Models) < 1 || len(req.Models) > 6 || len(req.Prompts) < 1 || len(req.Prompts) > 30 || req.Requests < 1 || req.Requests > 1000 || req.Concurrency < 1 || req.Concurrency > 16 || req.MaxTokens < 1 || req.MaxTokens > 512 {
		fail(w, 400, "Select 1–6 models, 1–30 prompts, 1–1000 requests, concurrency 1–16, and output cap 1–512")
		return
	}
	total := 0
	for _, p := range req.Prompts {
		total += len(p)
		if strings.TrimSpace(p) == "" || len(p) > 4000 {
			fail(w, 400, "Each prompt must be 1–4000 bytes")
			return
		}
	}
	if total > 16000 {
		fail(w, 400, "Prompts must total at most 16000 bytes")
		return
	}
	seen := map[string]bool{}
	targets := make([]guideTarget, 0, len(req.Models))
	for _, id := range req.Models {
		if seen[id] {
			fail(w, 400, "Models must be unique")
			return
		}
		seen[id] = true
		m, err := s.get(r.Context(), id)
		if err != nil {
			fail(w, 404, "Model not found")
			return
		}
		if m.OpenAIModel != "" {
			fail(w, 400, "GuideLLM currently supports cluster-hosted models only")
			return
		}
		state, d, err := s.status(r.Context(), id)
		if err != nil || state != "READY" || d == nil {
			fail(w, 409, "All selected models must be ready")
			return
		}
		if req.Route == "direct" && dynamicEnabled(d) {
			fail(w, 409, "use the gateway for dynamically managed models")
			return
		}
		spec, _, _ := unstructured.NestedMap(d.Object, "spec")
		_, art, artSpec := s.catalogArtifact(r.Context(), id)
		targets = append(targets, guideTarget{Model: m, Deployment: spec, DeploymentUID: string(d.GetUID()), Generation: d.GetGeneration(), Artifact: art, ArtifactSpec: artSpec})
	}
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		fail(w, 500, "Could not create experiment ID")
		return
	}
	id := "guide-" + hex.EncodeToString(random[:])
	job, err := s.buildGuideJob(id, req, targets)
	if err != nil {
		fail(w, 500, "Could not configure experiment")
		return
	}
	created, err := s.cluster.BatchV1().Jobs(s.namespace).Create(r.Context(), job, metav1.CreateOptions{})
	if err != nil {
		fail(w, 503, "Could not create benchmark job")
		return
	}
	output(w, 202, guideJobView(*created))
}

func (s *server) buildGuideJob(id string, req guideRequest, targets []guideTarget) (*batchv1.Job, error) {
	meta, err := json.Marshal(guideExperiment{ID: id, Workload: req, Targets: targets})
	if err != nil {
		return nil, err
	}
	dataset := make([]map[string]any, 0, len(req.Prompts))
	for _, p := range req.Prompts {
		dataset = append(dataset, map[string]any{"prompt": p, "output_tokens_count": req.MaxTokens})
	}
	raw, err := json.Marshal(dataset)
	if err != nil {
		return nil, err
	}
	dir := "/data/guidellm/" + id
	vol := corev1.VolumeMount{Name: "history", MountPath: "/data"}
	// One init container writes the shared workload; model containers then run in order.
	init := []corev1.Container{{Name: "prepare", Image: benchmark.GuideLLMImage, Command: []string{"python", "-c", "import json,os; p=os.environ['DIR']; os.makedirs(p,exist_ok=True); f=open(p+'/prompts.jsonl','w'); d=json.loads(os.environ['DATA']); [f.write(json.dumps(d[i%len(d)])+'\\n') for i in range(int(os.environ['REQUESTS']))]; f.close()"}, Env: []corev1.EnvVar{{Name: "DIR", Value: dir}, {Name: "DATA", Value: string(raw)}, {Name: "REQUESTS", Value: strconv.Itoa(req.Requests)}}, VolumeMounts: []corev1.VolumeMount{vol}}}
	for i, t := range targets {
		modelName := t.Model.ID
		if ref, ok := t.Deployment["artifactRef"].(string); !ok || ref == "" {
			modelName = t.Model.Repository + ":" + t.Model.Quantization
		}
		target := s.runtimeURL(t.Model.ID)
		if req.Route == "gateway" {
			target = "http://127.0.0.1:18080"
			modelName = t.Model.ID
		}
		args, err := benchmark.GuideLLMArgs(benchmark.GuideLLMOptions{Target: target, Model: modelName, DatasetPath: dir + "/prompts.jsonl", OutputPath: fmt.Sprintf("%s/%d.json", dir, i), Concurrency: req.Concurrency, Requests: req.Requests})
		if err != nil {
			return nil, err
		}
		container := corev1.Container{Name: fmt.Sprintf("model-%d", i), Image: benchmark.GuideLLMImage, Args: args, Env: []corev1.EnvVar{{Name: "USER", Value: "guidellm"}}, VolumeMounts: []corev1.VolumeMount{vol}, Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("512Mi")}, Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("2Gi")}}}
		if req.Route == "gateway" {
			container.Command = []string{"python", "-c", guideGatewayProxy}
			container.Env = append(container.Env, corev1.EnvVar{Name: "GUIDE_GATEWAY_KEY", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "inference-gateway-benchmark"}, Key: "api-key"}}}, corev1.EnvVar{Name: "GUIDE_GATEWAY_HOST", Value: "platform-api." + s.namespace + ".svc.cluster.local:8080"})
		}
		init = append(init, container)
	}
	last := init[len(init)-1]
	init = init[:len(init)-1]
	last.Name = "benchmark"
	zero := int32(0)
	deadline := int64(7200)
	no := false
	group := int64(65532)
	return &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: id, Namespace: s.namespace, Labels: map[string]string{guideLabel: "true"}, Annotations: map[string]string{guideMetadata: string(meta)}}, Spec: batchv1.JobSpec{BackoffLimit: &zero, ActiveDeadlineSeconds: &deadline, Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{guideLabel: "true"}}, Spec: corev1.PodSpec{AutomountServiceAccountToken: &no, RestartPolicy: corev1.RestartPolicyNever, SecurityContext: &corev1.PodSecurityContext{FSGroup: &group}, Volumes: []corev1.Volume{{Name: "history", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "benchmark-history"}}}}, InitContainers: init, Containers: []corev1.Container{last}}}}}, nil
}

func guideJobView(job batchv1.Job) guideExperiment {
	var x guideExperiment
	_ = json.Unmarshal([]byte(job.Annotations[guideMetadata]), &x)
	x.ID = job.Name
	x.Created = job.CreationTimestamp.UTC().Format("2006-01-02T15:04:05Z")
	x.Status = "PENDING"
	if job.Annotations["inference.local/cancelled"] == "true" {
		x.Status = "CANCELLED"
		return x
	}
	if job.Status.Active > 0 {
		x.Status = "RUNNING"
	}
	for _, c := range job.Status.Conditions {
		if c.Status == corev1.ConditionTrue {
			if c.Type == batchv1.JobComplete {
				x.Status = "COMPLETED"
			}
			if c.Type == batchv1.JobFailed {
				x.Status = "FAILED"
				x.Message = c.Message
			}
		}
	}
	return x
}
func (s *server) listGuideExperiments(w http.ResponseWriter, r *http.Request) {
	jobs, err := s.cluster.BatchV1().Jobs(s.namespace).List(r.Context(), metav1.ListOptions{LabelSelector: guideLabel + "=true"})
	if err != nil {
		fail(w, 503, "Experiments unavailable")
		return
	}
	sort.Slice(jobs.Items, func(i, j int) bool {
		return jobs.Items[i].CreationTimestamp.After(jobs.Items[j].CreationTimestamp.Time)
	})
	views := make([]guideExperiment, 0, len(jobs.Items))
	for _, job := range jobs.Items {
		views = append(views, guideJobView(job))
	}
	output(w, 200, views)
}
func (s *server) findGuideJob(w http.ResponseWriter, r *http.Request) *batchv1.Job {
	id := r.PathValue("id")
	if !strings.HasPrefix(id, "guide-") || len(id) != 22 || !modelID.MatchString(id) {
		fail(w, 404, "Experiment not found")
		return nil
	}
	job, err := s.cluster.BatchV1().Jobs(s.namespace).Get(r.Context(), id, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			fail(w, 404, "Experiment not found")
		} else {
			fail(w, 503, "Experiment unavailable")
		}
		return nil
	}
	if job.Labels[guideLabel] != "true" {
		fail(w, 404, "Experiment not found")
		return nil
	}
	return job
}
func (s *server) getGuideExperiment(w http.ResponseWriter, r *http.Request) {
	if job := s.findGuideJob(w, r); job != nil {
		output(w, 200, guideJobView(*job))
	}
}
func (s *server) cancelGuideExperiment(w http.ResponseWriter, r *http.Request) {
	job := s.findGuideJob(w, r)
	if job == nil {
		return
	}
	status := guideJobView(*job).Status
	if status == "COMPLETED" || status == "FAILED" || status == "CANCELLED" {
		fail(w, 409, "Experiment is no longer running")
		return
	}
	suspended := true
	job.Spec.Suspend = &suspended
	job.Annotations["inference.local/cancelled"] = "true"
	if _, err := s.cluster.BatchV1().Jobs(s.namespace).Update(r.Context(), job, metav1.UpdateOptions{}); err != nil {
		fail(w, 503, "Could not cancel experiment")
		return
	}
	output(w, 200, map[string]string{"status": "cancelled"})
}
func (s *server) guideResult(w http.ResponseWriter, r *http.Request) {
	job := s.findGuideJob(w, r)
	if job == nil {
		return
	}
	x := guideJobView(*job)
	i, err := strconv.Atoi(r.PathValue("index"))
	if err != nil || i < 0 || i >= len(x.Targets) {
		fail(w, 404, "Result not found")
		return
	}
	f, err := os.Open(filepath.Join(s.guideDir, job.Name, strconv.Itoa(i)+".json"))
	if err != nil {
		fail(w, 404, "Result not available")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.Copy(w, io.LimitReader(f, 32<<20))
}
