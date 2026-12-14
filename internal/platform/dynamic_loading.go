package platform

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"inference.local/lab/internal/inference"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/util/retry"
)

const (
	dynamicMode     = "inference.local/dynamic-loading"
	dynamicIdle     = "inference.local/dynamic-idle-seconds"
	dynamicReplicas = "inference.local/dynamic-replicas"
	dynamicLast     = "inference.local/dynamic-last-used"
	dynamicLeases   = "inference.local/dynamic-requests"
)

func dynamicEnabled(d *unstructured.Unstructured) bool {
	return d != nil && d.GetAnnotations()[dynamicMode] == "true"
}

// Per-request leases live on the deployment CR. A resource-version update makes
// acquisition and idle scale-down mutually exclusive even across platform pods.
func updateDynamic(ctx context.Context, deployments dynamic.ResourceInterface, id string, mutate func(*unstructured.Unstructured) (bool, error)) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		d, err := deployments.Get(ctx, id, metav1.GetOptions{})
		if err != nil {
			return err
		}
		changed, err := mutate(d)
		if err != nil || !changed {
			return err
		}
		_, err = deployments.Update(ctx, d, metav1.UpdateOptions{})
		return err
	})
}

func readDynamicLeases(a map[string]string, now time.Time) (map[string]int64, error) {
	leases := map[string]int64{}
	if a[dynamicLeases] != "" && json.Unmarshal([]byte(a[dynamicLeases]), &leases) != nil {
		return nil, fmt.Errorf("invalid dynamic loading request state")
	}
	if leases == nil {
		return nil, fmt.Errorf("invalid dynamic loading request state")
	}
	for id, expiry := range leases {
		if expiry <= now.Unix() {
			delete(leases, id)
		}
	}
	return leases, nil
}

func noteDynamicUse(a map[string]string, now time.Time) {
	last, _ := strconv.ParseInt(a[dynamicLast], 10, 64)
	if now.Unix() > last {
		a[dynamicLast] = strconv.FormatInt(now.Unix(), 10)
	}
}

func suspendIdle(d *unstructured.Unstructured, now time.Time) (bool, error) {
	if !dynamicEnabled(d) || d.GetDeletionTimestamp() != nil {
		return false, nil
	}
	a := d.GetAnnotations()
	leases, err := readDynamicLeases(a, now)
	if err != nil {
		return false, err
	}
	idle, e1 := strconv.Atoi(a[dynamicIdle])
	last, e2 := strconv.ParseInt(a[dynamicLast], 10, 64)
	if e1 != nil || e2 != nil || idle < 60 || idle > 86400 || len(leases) != 0 || now.Unix() < last+int64(idle) {
		return false, nil
	}
	n, _, _ := unstructured.NestedInt64(d.Object, "spec", "replicas")
	if n == 0 {
		return false, nil
	}
	_ = unstructured.SetNestedField(d.Object, int64(0), "spec", "replicas")
	return true, nil
}

func (s *server) configureDynamicLoading(w http.ResponseWriter, r *http.Request) {
	var cfg struct {
		Enabled     bool `json:"enabled"`
		IdleSeconds int  `json:"idleSeconds"`
	}
	if !decode(w, r, &cfg) {
		return
	}
	if cfg.Enabled && (cfg.IdleSeconds < 60 || cfg.IdleSeconds > 86400) {
		fail(w, 400, "idle timeout must be between 60 and 86400 seconds")
		return
	}
	if cfg.Enabled {
		if !s.benchmarkRun.TryLock() {
			fail(w, 409, "wait for the active benchmark to finish")
			return
		}
		defer s.benchmarkRun.Unlock()
		if s.cluster == nil {
			fail(w, 503, "cannot check running experiments")
			return
		}
		jobs, err := s.cluster.BatchV1().Jobs(s.namespace).List(r.Context(), metav1.ListOptions{LabelSelector: guideLabel + "=true"})
		if err != nil {
			fail(w, 503, "cannot check running experiments")
			return
		}
		for _, job := range jobs.Items {
			status := guideJobView(job).Status
			if status == "RUNNING" || status == "PENDING" {
				fail(w, 409, "wait for active GuideLLM experiments to finish")
				return
			}
		}
	}
	id := r.PathValue("id")
	if _, ok := s.hostedModel(w, r, id); !ok {
		return
	}
	err := updateDynamic(r.Context(), s.deployments, id, func(d *unstructured.Unstructured) (bool, error) {
		if d.GetDeletionTimestamp() != nil {
			return false, fmt.Errorf("deployment is stopping")
		}
		runtime, _, _ := unstructured.NestedString(d.Object, "spec", "runtime")
		if runtime != "vllm" && runtime != "sglang" {
			return false, fmt.Errorf("dynamic loading supports vLLM and SGLang deployments")
		}
		a := d.GetAnnotations()
		if a == nil {
			a = map[string]string{}
		}
		if cfg.Enabled {
			if !dynamicEnabled(d) {
				n, _, _ := unstructured.NestedInt64(d.Object, "spec", "replicas")
				if n < 1 {
					return false, fmt.Errorf("deployment must have at least one replica before enabling")
				}
				a[dynamicReplicas] = strconv.FormatInt(n, 10)
				// Existing requests may have started before tracking was enabled.
				a[dynamicLast] = strconv.FormatInt(time.Now().Add(3*time.Minute).Unix(), 10)
			}
			a[dynamicMode] = "true"
			a[dynamicIdle] = strconv.Itoa(cfg.IdleSeconds)
		} else {
			if dynamicEnabled(d) {
				n, err := strconv.ParseInt(a[dynamicReplicas], 10, 64)
				if err != nil || n < 1 || n > 3 {
					return false, fmt.Errorf("invalid saved replica count")
				}
				_ = unstructured.SetNestedField(d.Object, n, "spec", "replicas")
			}
			delete(a, dynamicMode)
			delete(a, dynamicIdle)
			delete(a, dynamicReplicas)
			delete(a, dynamicLast)
			delete(a, dynamicLeases)
		}
		d.SetAnnotations(a)
		return true, nil
	})
	if err != nil {
		fail(w, 409, "could not update dynamic loading: "+err.Error())
		return
	}
	output(w, 200, map[string]any{"enabled": cfg.Enabled, "idleSeconds": cfg.IdleSeconds})
}

func (s *server) acquireDynamic(ctx context.Context, id string) (func(), error) {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	key := hex.EncodeToString(token[:])
	acquired := false
	err := updateDynamic(ctx, s.deployments, id, func(d *unstructured.Unstructured) (bool, error) {
		if !dynamicEnabled(d) {
			return false, nil
		}
		a := d.GetAnnotations()
		now := time.Now()
		leases, err := readDynamicLeases(a, now)
		if err != nil {
			return false, err
		}
		if len(leases) >= 1000 {
			return false, fmt.Errorf("too many active requests")
		}
		leases[key] = now.Add(10 * time.Minute).Unix()
		raw, _ := json.Marshal(leases)
		a[dynamicLeases] = string(raw)
		noteDynamicUse(a, now)
		n, err := strconv.ParseInt(a[dynamicReplicas], 10, 64)
		if err != nil || n < 1 || n > 3 {
			return false, fmt.Errorf("invalid saved replica count")
		}
		_ = unstructured.SetNestedField(d.Object, n, "spec", "replicas")
		d.SetAnnotations(a)
		acquired = true
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	if !acquired {
		return func() {}, nil
	}
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := updateDynamic(ctx, s.deployments, id, func(d *unstructured.Unstructured) (bool, error) {
			if !dynamicEnabled(d) {
				return false, nil
			}
			a := d.GetAnnotations()
			leases, err := readDynamicLeases(a, time.Now())
			if err != nil {
				return false, err
			}
			delete(leases, key)
			raw, _ := json.Marshal(leases)
			a[dynamicLeases] = string(raw)
			noteDynamicUse(a, time.Now())
			d.SetAnnotations(a)
			return true, nil
		}); err != nil {
			log.Printf("release dynamic request model=%q: %v", id, err)
		}
	}, nil
}

func RunDynamicLoadingController(ctx context.Context, resources dynamic.Interface, namespace string) {
	deployments := resources.Resource(inference.ModelDeployment).Namespace(namespace)
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			items, err := deployments.List(ctx, metav1.ListOptions{})
			if err != nil {
				log.Printf("dynamic loading list: %v", err)
				continue
			}
			for _, item := range items.Items {
				if !dynamicEnabled(&item) {
					continue
				}
				if err := updateDynamic(ctx, deployments, item.GetName(), func(d *unstructured.Unstructured) (bool, error) { return suspendIdle(d, time.Now()) }); err != nil {
					log.Printf("dynamic loading reconcile model=%q: %v", item.GetName(), err)
				}
			}
		}
	}
}
