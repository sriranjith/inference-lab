package platform

import (
	"net/http"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type amount struct {
	cpu int64
	mem int64
}

func podRequests(p corev1.Pod) amount {
	var main, init amount
	for _, c := range p.Spec.Containers {
		main.cpu += c.Resources.Requests.Cpu().MilliValue()
		main.mem += c.Resources.Requests.Memory().Value()
	}
	for _, c := range p.Spec.InitContainers {
		v := c.Resources.Requests.Cpu().MilliValue()
		if v > init.cpu {
			init.cpu = v
		}
		v = c.Resources.Requests.Memory().Value()
		if v > init.mem {
			init.mem = v
		}
	}
	if init.cpu > main.cpu {
		main.cpu = init.cpu
	}
	if init.mem > main.mem {
		main.mem = init.mem
	}
	main.cpu += p.Spec.Overhead.Cpu().MilliValue()
	main.mem += p.Spec.Overhead.Memory().Value()
	return main
}
func (s *server) capacity(w http.ResponseWriter, r *http.Request) {
	if s.cluster == nil {
		fail(w, 503, "capacity unavailable")
		return
	}
	nodes, err := s.cluster.CoreV1().Nodes().List(r.Context(), metav1.ListOptions{})
	if err != nil {
		fail(w, 503, "capacity unavailable")
		return
	}
	pods, err := s.cluster.CoreV1().Pods("").List(r.Context(), metav1.ListOptions{})
	if err != nil {
		fail(w, 503, "capacity unavailable")
		return
	}
	allocated := map[string]amount{}
	for _, p := range pods.Items {
		if p.Spec.NodeName == "" || p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		a := allocated[p.Spec.NodeName]
		q := podRequests(p)
		a.cpu += q.cpu
		a.mem += q.mem
		allocated[p.Spec.NodeName] = a
	}
	out := []map[string]interface{}{}
	for _, n := range nodes.Items {
		a := allocated[n.Name]
		cpu := n.Status.Allocatable.Cpu().MilliValue()
		mem := n.Status.Allocatable.Memory().Value()
		freeCPU := cpu - a.cpu
		freeMem := mem - a.mem
		if freeCPU < 0 {
			freeCPU = 0
		}
		if freeMem < 0 {
			freeMem = 0
		}
		ready := false
		for _, c := range n.Status.Conditions {
			if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
				ready = true
			}
		}
		out = append(out, map[string]interface{}{"name": n.Name, "ready": ready, "unschedulable": n.Spec.Unschedulable, "allocatableMilliCPU": cpu, "requestedMilliCPU": a.cpu, "availableMilliCPU": freeCPU, "allocatableMemoryBytes": mem, "requestedMemoryBytes": a.mem, "availableMemoryBytes": freeMem})
	}
	output(w, 200, map[string]interface{}{"nodes": out, "note": "Approximate reservations, not live usage or a scheduling guarantee. Pending unscheduled Pods and restartable init sidecars are not included."})
}
