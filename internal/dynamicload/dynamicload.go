// Package dynamicload implements scale-to-zero for model deployments.
//
// The policy and in-flight request leases live in annotations on the
// ModelDeployment. Every change is an optimistic-concurrency update, so lease
// acquisition and idle scale-down are mutually exclusive even across
// platform API replicas.
package dynamicload

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	v1alpha1 "inference.local/lab/api/v1alpha1"
)

// Annotations persisted on a ModelDeployment.
const (
	AnnotationEnabled     = "inference.local/dynamic-loading"
	AnnotationIdleSeconds = "inference.local/dynamic-idle-seconds"
	AnnotationReplicas    = "inference.local/dynamic-replicas"
	AnnotationLastUsed    = "inference.local/dynamic-last-used"
	AnnotationLeases      = "inference.local/dynamic-requests"
)

// Policy bounds.
const (
	MinIdleSeconds = 60
	MaxIdleSeconds = 86400

	maxLeases   = 1000
	maxReplicas = 3
	leaseTTL    = 10 * time.Minute
	// enableGrace covers requests that started before tracking was enabled.
	enableGrace    = 3 * time.Minute
	releaseTimeout = 5 * time.Second
)

// ErrStopping is returned when the deployment is being deleted.
var ErrStopping = errors.New("deployment is stopping")

// Enabled reports whether dynamic loading is enabled for md.
func Enabled(md *v1alpha1.ModelDeployment) bool {
	return md != nil && md.Annotations[AnnotationEnabled] == "true"
}

// IdleSeconds returns the configured idle timeout, or 0 when unset.
func IdleSeconds(md *v1alpha1.ModelDeployment) int {
	if md == nil {
		return 0
	}
	n, _ := strconv.Atoi(md.Annotations[AnnotationIdleSeconds])
	return n
}

// update applies mutate to the latest ModelDeployment, retrying on conflict.
func update(ctx context.Context, c client.Client, key types.NamespacedName, mutate func(*v1alpha1.ModelDeployment) (bool, error)) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		md := &v1alpha1.ModelDeployment{}
		if err := c.Get(ctx, key, md); err != nil {
			return err
		}
		changed, err := mutate(md)
		if err != nil || !changed {
			return err
		}
		return c.Update(ctx, md)
	})
}

func readLeases(a map[string]string, now time.Time) (map[string]int64, error) {
	leases := map[string]int64{}
	if a[AnnotationLeases] != "" && json.Unmarshal([]byte(a[AnnotationLeases]), &leases) != nil {
		return nil, errors.New("invalid dynamic loading request state")
	}
	if leases == nil {
		return nil, errors.New("invalid dynamic loading request state")
	}
	for id, expiry := range leases {
		if expiry <= now.Unix() {
			delete(leases, id)
		}
	}
	return leases, nil
}

func writeLeases(a map[string]string, leases map[string]int64) {
	raw, _ := json.Marshal(leases)
	a[AnnotationLeases] = string(raw)
}

func noteUse(a map[string]string, now time.Time) {
	last, _ := strconv.ParseInt(a[AnnotationLastUsed], 10, 64)
	if now.Unix() > last {
		a[AnnotationLastUsed] = strconv.FormatInt(now.Unix(), 10)
	}
}

func savedReplicas(a map[string]string) (int32, error) {
	n, err := strconv.ParseInt(a[AnnotationReplicas], 10, 32)
	if err != nil || n < 1 || n > maxReplicas {
		return 0, errors.New("invalid saved replica count")
	}
	return int32(n), nil
}

// Acquire records an in-flight request lease and scales the deployment up.
// The returned release function must be called when the request finishes.
// It is a no-op when dynamic loading is disabled.
func Acquire(ctx context.Context, c client.Client, key types.NamespacedName) (release func(), err error) {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	lease := hex.EncodeToString(token[:])
	acquired := false
	err = update(ctx, c, key, func(md *v1alpha1.ModelDeployment) (bool, error) {
		if !Enabled(md) {
			return false, nil
		}
		now := time.Now()
		leases, err := readLeases(md.Annotations, now)
		if err != nil {
			return false, err
		}
		if len(leases) >= maxLeases {
			return false, errors.New("too many active requests")
		}
		n, err := savedReplicas(md.Annotations)
		if err != nil {
			return false, err
		}
		leases[lease] = now.Add(leaseTTL).Unix()
		writeLeases(md.Annotations, leases)
		noteUse(md.Annotations, now)
		md.Spec.Replicas = &n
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
		// Release even when the request context was cancelled.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
		defer cancel()
		err := update(ctx, c, key, func(md *v1alpha1.ModelDeployment) (bool, error) {
			if !Enabled(md) {
				return false, nil
			}
			now := time.Now()
			leases, err := readLeases(md.Annotations, now)
			if err != nil {
				return false, err
			}
			delete(leases, lease)
			writeLeases(md.Annotations, leases)
			noteUse(md.Annotations, now)
			return true, nil
		})
		if err != nil {
			logf.FromContext(ctx).Error(err, "release dynamic loading lease", "model", key.Name)
		}
	}, nil
}

// Configure enables or disables dynamic loading. Enabling saves the current
// replica count; disabling restores it and clears all state.
func Configure(ctx context.Context, c client.Client, key types.NamespacedName, enabled bool, idleSeconds int) error {
	if enabled && (idleSeconds < MinIdleSeconds || idleSeconds > MaxIdleSeconds) {
		return fmt.Errorf("idle timeout must be between %d and %d seconds", MinIdleSeconds, MaxIdleSeconds)
	}
	return update(ctx, c, key, func(md *v1alpha1.ModelDeployment) (bool, error) {
		if md.DeletionTimestamp != nil {
			return false, ErrStopping
		}
		if rt := md.Spec.Runtime; rt != v1alpha1.RuntimeVLLM && rt != v1alpha1.RuntimeSGLang {
			return false, errors.New("dynamic loading supports vLLM and SGLang deployments")
		}
		if md.Annotations == nil {
			md.Annotations = map[string]string{}
		}
		a := md.Annotations
		if enabled {
			if !Enabled(md) {
				n := int32(0)
				if md.Spec.Replicas != nil {
					n = *md.Spec.Replicas
				}
				if n < 1 {
					return false, errors.New("deployment must have at least one replica before enabling")
				}
				a[AnnotationReplicas] = strconv.Itoa(int(n))
				a[AnnotationLastUsed] = strconv.FormatInt(time.Now().Add(enableGrace).Unix(), 10)
			}
			a[AnnotationEnabled] = "true"
			a[AnnotationIdleSeconds] = strconv.Itoa(idleSeconds)
			return true, nil
		}
		if Enabled(md) {
			n, err := savedReplicas(a)
			if err != nil {
				return false, err
			}
			md.Spec.Replicas = &n
		}
		for _, k := range []string{AnnotationEnabled, AnnotationIdleSeconds, AnnotationReplicas, AnnotationLastUsed, AnnotationLeases} {
			delete(a, k)
		}
		return true, nil
	})
}

// SuspendIdle scales md to zero when it has been idle past its timeout and
// has no active leases. It reports whether md was changed.
func SuspendIdle(md *v1alpha1.ModelDeployment, now time.Time) (bool, error) {
	if !Enabled(md) || md.DeletionTimestamp != nil {
		return false, nil
	}
	a := md.Annotations
	leases, err := readLeases(a, now)
	if err != nil {
		return false, err
	}
	idle, e1 := strconv.Atoi(a[AnnotationIdleSeconds])
	last, e2 := strconv.ParseInt(a[AnnotationLastUsed], 10, 64)
	if e1 != nil || e2 != nil {
		return false, fmt.Errorf("invalid dynamic loading timestamps: %w", errors.Join(e1, e2))
	}
	if idle < MinIdleSeconds || idle > MaxIdleSeconds || len(leases) != 0 || now.Unix() < last+int64(idle) {
		return false, nil
	}
	if md.Spec.Replicas == nil || *md.Spec.Replicas == 0 {
		return false, nil
	}
	zero := int32(0)
	md.Spec.Replicas = &zero
	return true, nil
}
