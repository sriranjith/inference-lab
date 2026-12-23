package dynamicload

import (
	"context"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	v1alpha1 "inference.local/lab/api/v1alpha1"
)

// DefaultInterval is how often the Suspender checks for idle deployments.
const DefaultInterval = 15 * time.Second

// Suspender periodically scales idle dynamically loaded deployments to zero.
type Suspender struct {
	Client    client.Client
	Namespace string
	Interval  time.Duration
}

// Start runs until ctx is cancelled. It never returns an error so a transient
// API failure does not stop the platform.
func (s *Suspender) Start(ctx context.Context) error {
	interval := s.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	log := logf.FromContext(ctx).WithName("dynamic-loading")
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			s.sweep(ctx, log.Error)
		}
	}
}

func (s *Suspender) sweep(ctx context.Context, logError func(error, string, ...any)) {
	list := &v1alpha1.ModelDeploymentList{}
	if err := s.Client.List(ctx, list, client.InNamespace(s.Namespace)); err != nil {
		logError(err, "list model deployments")
		return
	}
	for i := range list.Items {
		md := &list.Items[i]
		if !Enabled(md) {
			continue
		}
		err := update(ctx, s.Client, client.ObjectKeyFromObject(md), func(latest *v1alpha1.ModelDeployment) (bool, error) {
			return SuspendIdle(latest, time.Now())
		})
		if err != nil {
			logError(err, "suspend idle deployment", "model", md.Name)
		}
	}
}
