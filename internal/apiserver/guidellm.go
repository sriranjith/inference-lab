package apiserver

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
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"inference.local/lab/internal/benchmark"
	"inference.local/lab/internal/dynamicload"
	"inference.local/lab/internal/httpx"
	"inference.local/lab/internal/platform"
	"inference.local/lab/internal/validation"
)

// GuideLLM experiment labels and annotations.
const (
	guideLabel     = "inference.local/guidellm"
	guideMetadata  = "inference.local/experiment"
	guideCancelled = "inference.local/cancelled"
	guidePrefix    = "guide-"
	guideIDLength  = len(guidePrefix) + 16

	// guideGatewaySecret holds the gateway key used by gateway-routed experiments.
	guideGatewaySecret = "inference-gateway-benchmark"
	// historyClaim is the PVC shared by the platform API and GuideLLM Jobs.
	historyClaim = "benchmark-history"

	guideDeadlineSeconds = 7200
	maxGuideResultBytes  = 32 << 20
)

// GuideLLM experiment states.
const (
	guidePending   = "PENDING"
	guideRunning   = "RUNNING"
	guideCompleted = "COMPLETED"
	guideFailed    = "FAILED"
	guideCancel    = "CANCELLED"
)

// Experiment bounds.
const (
	maxGuideModels      = 6
	maxGuidePrompts     = 30
	maxGuideRequests    = 1000
	maxGuideConcurrency = 16
	maxGuideTokens      = 512
	maxGuidePromptTotal = 16000
)

type guideRequest struct {
	Route       string   `json:"route,omitempty"`
	Models      []string `json:"models"`
	Prompts     []string `json:"prompts"`
	Requests    int      `json:"requests"`
	Concurrency int      `json:"concurrency"`
	MaxTokens   int      `json:"maxTokens"`
}

func (req guideRequest) validate() string {
	if req.Route != routeDirect && req.Route != routeGateway {
		return "invalid benchmark route"
	}
	if len(req.Models) < 1 || len(req.Models) > maxGuideModels || len(req.Prompts) < 1 || len(req.Prompts) > maxGuidePrompts ||
		req.Requests < 1 || req.Requests > maxGuideRequests || req.Concurrency < 1 || req.Concurrency > maxGuideConcurrency ||
		req.MaxTokens < 1 || req.MaxTokens > maxGuideTokens {
		return "Select 1–6 models, 1–30 prompts, 1–1000 requests, concurrency 1–16, and output cap 1–512"
	}
	total := 0
	for _, p := range req.Prompts {
		total += len(p)
		if strings.TrimSpace(p) == "" || len(p) > maxPromptBytes {
			return "Each prompt must be 1–4000 bytes"
		}
	}
	if total > maxGuidePromptTotal {
		return "Prompts must total at most 16000 bytes"
	}
	return ""
}

// guideTarget snapshots a benchmarked model's configuration.
type guideTarget struct {
	Model         platform.Model `json:"model"`
	Deployment    map[string]any `json:"deployment"`
	DeploymentUID string         `json:"deploymentUID"`
	Generation    int64          `json:"generation"`
	Artifact      map[string]any `json:"artifact"`
	ArtifactSpec  map[string]any `json:"artifactSpec"`
}

// guideExperiment is the API view of a GuideLLM Job.
type guideExperiment struct {
	ID       string        `json:"id"`
	Created  string        `json:"created"`
	Status   string        `json:"status"`
	Message  string        `json:"message,omitempty"`
	Workload guideRequest  `json:"workload"`
	Targets  []guideTarget `json:"targets"`
}

func (s *Server) createGuideExperiment(w http.ResponseWriter, r *http.Request) {
	var req guideRequest
	if !httpx.Decode(w, r, &req) {
		return
	}
	if req.Route == "" {
		req.Route = routeDirect
	}
	if msg := req.validate(); msg != "" {
		httpx.Error(w, http.StatusBadRequest, msg)
		return
	}
	ctx := r.Context()
	seen := map[string]bool{}
	targets := make([]guideTarget, 0, len(req.Models))
	for _, id := range req.Models {
		if seen[id] {
			httpx.Error(w, http.StatusBadRequest, "Models must be unique")
			return
		}
		seen[id] = true
		m, err := s.svc.GetModel(ctx, id)
		if err != nil {
			httpx.Error(w, http.StatusNotFound, "Model not found")
			return
		}
		if m.IsExternal() {
			httpx.Error(w, http.StatusBadRequest, "GuideLLM currently supports cluster-hosted models only")
			return
		}
		status, md, err := s.svc.DeploymentStatus(ctx, id)
		if err != nil || status != platform.StatusReady || md == nil {
			httpx.Error(w, http.StatusConflict, "All selected models must be ready")
			return
		}
		if req.Route == routeDirect && dynamicload.Enabled(md) {
			httpx.Error(w, http.StatusConflict, "use the gateway for dynamically managed models")
			return
		}
		a := s.svc.ArtifactSummary(ctx, id)
		targets = append(targets, guideTarget{Model: m, Deployment: platform.ToMap(&md.Spec), DeploymentUID: string(md.UID), Generation: md.Generation, Artifact: a.Status, ArtifactSpec: a.Spec})
	}
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		httpx.Error(w, http.StatusInternalServerError, "Could not create experiment ID")
		return
	}
	job, err := s.buildGuideJob(guidePrefix+hex.EncodeToString(random[:]), req, targets)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, "Could not configure experiment")
		return
	}
	if err := s.client.Create(ctx, job); err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "Could not create benchmark job")
		return
	}
	httpx.JSON(w, http.StatusAccepted, guideJobView(job))
}

// buildGuideJob returns a Job that benchmarks each target in sequence: an
// init container writes the shared dataset, then one container per target
// runs GuideLLM. The Pod has no Kubernetes API credentials.
func (s *Server) buildGuideJob(id string, req guideRequest, targets []guideTarget) (*batchv1.Job, error) {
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
	containers := []corev1.Container{{
		Name:  "prepare",
		Image: benchmark.GuideLLMImage,
		Command: []string{"python", "-c", "import json,os; p=os.environ['DIR']; os.makedirs(p,exist_ok=True); f=open(p+'/prompts.jsonl','w'); " +
			"d=json.loads(os.environ['DATA']); [f.write(json.dumps(d[i%len(d)])+'\\n') for i in range(int(os.environ['REQUESTS']))]; f.close()"},
		Env:          []corev1.EnvVar{{Name: "DIR", Value: dir}, {Name: "DATA", Value: string(raw)}, {Name: "REQUESTS", Value: strconv.Itoa(req.Requests)}},
		VolumeMounts: []corev1.VolumeMount{vol},
	}}
	for i, t := range targets {
		modelName := t.Model.ID
		if ref, _ := t.Deployment["artifactRef"].(string); ref == "" {
			modelName = t.Model.Repository + ":" + t.Model.Quantization
		}
		target := s.svc.RuntimeURL(t.Model.ID)
		if req.Route == routeGateway {
			target = fmt.Sprintf("http://127.0.0.1:%d", benchmark.GatewayProxyPort)
			modelName = t.Model.ID
		}
		args, err := benchmark.GuideLLMArgs(benchmark.GuideLLMOptions{
			Target: target, Model: modelName, DatasetPath: dir + "/prompts.jsonl",
			OutputPath: fmt.Sprintf("%s/%d.json", dir, i), Concurrency: req.Concurrency, Requests: req.Requests,
		})
		if err != nil {
			return nil, err
		}
		c := corev1.Container{
			Name:         fmt.Sprintf("model-%d", i),
			Image:        benchmark.GuideLLMImage,
			Args:         args,
			Env:          []corev1.EnvVar{{Name: "USER", Value: "guidellm"}},
			VolumeMounts: []corev1.VolumeMount{vol},
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("512Mi")},
				Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("2Gi")},
			},
		}
		if req.Route == routeGateway {
			c.Command = []string{"python", "-c", benchmark.GatewayProxyScript}
			c.Env = append(c.Env,
				corev1.EnvVar{Name: "GUIDE_GATEWAY_KEY", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: guideGatewaySecret}, Key: "api-key",
				}}},
				corev1.EnvVar{Name: "GUIDE_GATEWAY_HOST", Value: strings.TrimPrefix(s.selfURL, "http://")},
			)
		}
		containers = append(containers, c)
	}
	// Init containers run sequentially; the final target is the main container.
	last := containers[len(containers)-1]
	last.Name = "benchmark"
	initContainers := containers[:len(containers)-1]

	backoff, deadline := int32(0), int64(guideDeadlineSeconds)
	automount, group := false, int64(65532)
	labels := map[string]string{guideLabel: "true"}
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: id, Namespace: s.namespace, Labels: labels, Annotations: map[string]string{guideMetadata: string(meta)}},
		Spec: batchv1.JobSpec{
			BackoffLimit:          &backoff,
			ActiveDeadlineSeconds: &deadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					AutomountServiceAccountToken: &automount,
					RestartPolicy:                corev1.RestartPolicyNever,
					SecurityContext:              &corev1.PodSecurityContext{FSGroup: &group},
					Volumes: []corev1.Volume{{Name: "history", VolumeSource: corev1.VolumeSource{
						PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: historyClaim},
					}}},
					InitContainers: initContainers,
					Containers:     []corev1.Container{last},
				},
			},
		},
	}, nil
}

func guideJobView(job *batchv1.Job) guideExperiment {
	var x guideExperiment
	_ = json.Unmarshal([]byte(job.Annotations[guideMetadata]), &x)
	x.ID = job.Name
	x.Created = job.CreationTimestamp.UTC().Format(time.RFC3339)
	x.Status = guidePending
	if job.Annotations[guideCancelled] == "true" {
		x.Status = guideCancel
		return x
	}
	if job.Status.Active > 0 {
		x.Status = guideRunning
	}
	for _, c := range job.Status.Conditions {
		if c.Status != corev1.ConditionTrue {
			continue
		}
		switch c.Type {
		case batchv1.JobComplete:
			x.Status = guideCompleted
		case batchv1.JobFailed:
			x.Status, x.Message = guideFailed, c.Message
		}
	}
	return x
}

func (s *Server) listGuideJobs(r *http.Request) ([]batchv1.Job, error) {
	jobs := &batchv1.JobList{}
	err := s.client.List(r.Context(), jobs, client.InNamespace(s.namespace), client.MatchingLabels{guideLabel: "true"})
	return jobs.Items, err
}

// guideExperimentsRunning reports whether any experiment is pending or running.
func (s *Server) guideExperimentsRunning(r *http.Request) (bool, error) {
	jobs, err := s.listGuideJobs(r)
	if err != nil {
		return false, err
	}
	for i := range jobs {
		if st := guideJobView(&jobs[i]).Status; st == guideRunning || st == guidePending {
			return true, nil
		}
	}
	return false, nil
}

func (s *Server) listGuideExperiments(w http.ResponseWriter, r *http.Request) {
	jobs, err := s.listGuideJobs(r)
	if err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "Experiments unavailable")
		return
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].CreationTimestamp.After(jobs[j].CreationTimestamp.Time) })
	views := make([]guideExperiment, 0, len(jobs))
	for i := range jobs {
		views = append(views, guideJobView(&jobs[i]))
	}
	httpx.JSON(w, http.StatusOK, views)
}

// findGuideJob loads the {id} experiment Job, writing an error on failure.
func (s *Server) findGuideJob(w http.ResponseWriter, r *http.Request) *batchv1.Job {
	id := r.PathValue("id")
	if !strings.HasPrefix(id, guidePrefix) || len(id) != guideIDLength || !validation.IsName(id) {
		httpx.Error(w, http.StatusNotFound, "Experiment not found")
		return nil
	}
	job := &batchv1.Job{}
	if err := s.client.Get(r.Context(), s.svc.Key(id), job); err != nil {
		if apierrors.IsNotFound(err) {
			httpx.Error(w, http.StatusNotFound, "Experiment not found")
		} else {
			httpx.Error(w, http.StatusServiceUnavailable, "Experiment unavailable")
		}
		return nil
	}
	if job.Labels[guideLabel] != "true" {
		httpx.Error(w, http.StatusNotFound, "Experiment not found")
		return nil
	}
	return job
}

func (s *Server) getGuideExperiment(w http.ResponseWriter, r *http.Request) {
	if job := s.findGuideJob(w, r); job != nil {
		httpx.JSON(w, http.StatusOK, guideJobView(job))
	}
}

func (s *Server) cancelGuideExperiment(w http.ResponseWriter, r *http.Request) {
	job := s.findGuideJob(w, r)
	if job == nil {
		return
	}
	switch guideJobView(job).Status {
	case guideCompleted, guideFailed, guideCancel:
		httpx.Error(w, http.StatusConflict, "Experiment is no longer running")
		return
	}
	suspended := true
	job.Spec.Suspend = &suspended
	if job.Annotations == nil {
		job.Annotations = map[string]string{}
	}
	job.Annotations[guideCancelled] = "true"
	if err := s.client.Update(r.Context(), job); err != nil {
		httpx.Error(w, http.StatusServiceUnavailable, "Could not cancel experiment")
		return
	}
	httpx.JSON(w, http.StatusOK, httpx.Status{Status: "cancelled"})
}

func (s *Server) guideResult(w http.ResponseWriter, r *http.Request) {
	job := s.findGuideJob(w, r)
	if job == nil {
		return
	}
	i, err := strconv.Atoi(r.PathValue("index"))
	if err != nil || i < 0 || i >= len(guideJobView(job).Targets) {
		httpx.Error(w, http.StatusNotFound, "Result not found")
		return
	}
	f, err := os.Open(filepath.Join(s.guideDir, job.Name, strconv.Itoa(i)+".json"))
	if err != nil {
		httpx.Error(w, http.StatusNotFound, "Result not available")
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.Copy(w, io.LimitReader(f, maxGuideResultBytes))
}
