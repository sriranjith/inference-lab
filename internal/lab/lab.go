// Package lab implements the local launcher: it creates a kind cluster,
// installs the operator and platform, and serves the playground.
package lab

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Cluster settings.
const (
	ClusterName = "inference-lab-local"
	Namespace   = "inference-lab"
	nodeName    = ClusterName + "-control-plane"
	nodeImage   = "kindest/node:v1.35.0@sha256:4613778f3cfcd10e615029370f5786704559103cf27bef934597ba562b269661"

	installTimeout   = 45 * time.Minute
	apiReadyTimeout  = 3 * time.Minute
	pollInterval     = 2 * time.Second
	minDockerCPUs    = 2
	minDockerMemory  = 3 << 30
	rolloutTimeout   = "180s"
	establishTimeout = "120s"
)

// Components are the images the lab runs, by local image name.
var Components = []string{"inference-operator", "inference-platform", "inference-preparer"}

// LocalTag tags images built from the working tree.
const LocalTag = "local"

// Lab runs the launcher's external tools.
type Lab struct {
	// Kind and Kubectl are tool paths.
	Kind, Kubectl string
	// Kubeconfig is the lab's private kubeconfig.
	Kubeconfig string
	// ImageTag selects released images; LocalTag uses local builds.
	ImageTag string
	// ImagePrefix is the registry prefix of released images.
	ImagePrefix string
	// Stdout and Stderr receive tool output.
	Stdout, Stderr io.Writer
}

// BundledTool returns the tool shipped next to binary, or name to use PATH.
func BundledTool(binary, name string) string {
	path := filepath.Join(filepath.Dir(binary), "tools", name)
	if _, err := os.Stat(path); err == nil {
		return path
	}
	return name
}

func (l *Lab) kube(ctx context.Context, args ...string) *exec.Cmd {
	prefix := []string{"--kubeconfig", l.Kubeconfig, "--context", "kind-" + ClusterName, "--namespace", Namespace}
	return exec.CommandContext(ctx, l.Kubectl, append(prefix, args...)...)
}

func (l *Lab) kind(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, l.Kind, args...)
	cmd.Env = append(os.Environ(), "KIND_EXPERIMENTAL_PROVIDER=docker", "KUBECONFIG="+l.Kubeconfig)
	return cmd
}

func (l *Lab) run(cmd *exec.Cmd) error {
	cmd.Stdout, cmd.Stderr = l.Stdout, l.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(cmd.Path), err)
	}
	return nil
}

// Status prints the lab workloads.
func (l *Lab) Status(ctx context.Context) error {
	return l.run(l.kube(ctx, "get", "pods,modeldeployments,modelartifacts,pvc"))
}

// Stop stops the cluster node, keeping all state.
func (l *Lab) Stop(ctx context.Context) error {
	exists, err := clusterExists(ctx)
	if err != nil || !exists {
		return err
	}
	return l.run(exec.CommandContext(ctx, "docker", "stop", nodeName))
}

// Reset deletes the cluster and all lab state.
func (l *Lab) Reset(ctx context.Context) error {
	exists, err := clusterExists(ctx)
	if err != nil || !exists {
		return err
	}
	return l.run(l.kind(ctx, "delete", "cluster", "--name", ClusterName))
}

func clusterExists(ctx context.Context) (bool, error) {
	out, err := exec.CommandContext(ctx, "docker", "ps", "-a", "--filter",
		"label=io.x-k8s.kind.cluster="+ClusterName, "--format", "{{.Names}}").CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("query Docker: %w: %s", err, bytes.TrimSpace(out))
	}
	for _, name := range strings.Fields(string(out)) {
		if name == nodeName {
			return true, nil
		}
	}
	return false, nil
}

// images maps each local image reference to the reference to run.
func (l *Lab) images() map[string]string {
	images := make(map[string]string, len(Components))
	for _, c := range Components {
		local := c + ":" + LocalTag
		images[local] = local
		if l.ImageTag != LocalTag {
			images[local] = l.ImagePrefix + "-" + strings.TrimPrefix(c, "inference-") + ":" + l.ImageTag
		}
	}
	return images
}

// Install creates or starts the cluster and applies the platform.
func (l *Lab) Install(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, installTimeout)
	defer cancel()
	if err := checkDocker(ctx); err != nil {
		return err
	}
	images := l.images()
	refs := make([]string, 0, len(images))
	for _, c := range Components {
		image := images[c+":"+LocalTag]
		refs = append(refs, image)
		if exec.CommandContext(ctx, "docker", "image", "inspect", image).Run() == nil {
			continue
		}
		if l.ImageTag == LocalTag {
			return fmt.Errorf("missing %s; build the local images first (make docker-build)", image)
		}
		if err := l.run(exec.CommandContext(ctx, "docker", "pull", image)); err != nil {
			return fmt.Errorf("pull %s: %w. For private packages, run docker login ghcr.io with a GitHub token that has read:packages", image, err)
		}
	}

	if err := l.ensureCluster(ctx); err != nil {
		return err
	}
	if err := l.run(l.kind(ctx, append([]string{"load", "docker-image", "--name", ClusterName}, refs...)...)); err != nil {
		return err
	}

	manifests, err := l.render(ctx, images)
	if err != nil {
		return err
	}
	// Client-side apply prunes fields removed since the previous install via
	// the last-applied annotation that earlier releases recorded.
	apply := l.kube(ctx, "apply", "-f", "-")
	apply.Stdin = strings.NewReader(manifests)
	if err := l.run(apply); err != nil {
		return fmt.Errorf("apply manifests: %w", err)
	}
	if err := l.run(l.kube(ctx, "wait", "--for=condition=Established", "--timeout="+establishTimeout,
		"crd/models.inference.local", "crd/modelartifacts.inference.local", "crd/modeldeployments.inference.local")); err != nil {
		return err
	}
	for _, deployment := range []string{"inference-operator", "platform-api"} {
		if err := l.run(l.kube(ctx, "rollout", "status", "deployment/"+deployment, "--timeout="+rolloutTimeout)); err != nil {
			return err
		}
	}
	return nil
}

func (l *Lab) ensureCluster(ctx context.Context) error {
	exists, err := clusterExists(ctx)
	if err != nil {
		return err
	}
	if !exists {
		return l.run(l.kind(ctx, "create", "cluster", "--name", ClusterName, "--image", nodeImage, "--wait", "5m", "--kubeconfig", l.Kubeconfig))
	}
	if err := l.run(exec.CommandContext(ctx, "docker", "start", nodeName)); err != nil {
		return err
	}
	if err := l.run(l.kind(ctx, "export", "kubeconfig", "--name", ClusterName, "--kubeconfig", l.Kubeconfig)); err != nil {
		return err
	}
	return waitFor(ctx, apiReadyTimeout, "Kubernetes API", func(ctx context.Context) (bool, error) {
		return l.kube(ctx, "--request-timeout=3s", "get", "--raw=/readyz").Run() == nil, nil
	})
}

func checkDocker(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.OSType}} {{.Architecture}} {{.NCPU}} {{.MemTotal}}").Output()
	if err != nil {
		return fmt.Errorf("start a Docker-compatible engine running Linux containers: %w", err)
	}
	return checkDockerInfo(string(out))
}

func checkDockerInfo(info string) error {
	var osName, arch string
	var cpus, memory uint64
	if _, err := fmt.Sscan(info, &osName, &arch, &cpus, &memory); err != nil {
		return fmt.Errorf("read Docker engine details: %w", err)
	}
	switch {
	case osName != "linux" || (arch != "aarch64" && arch != "arm64" && arch != "x86_64" && arch != "amd64"):
		return fmt.Errorf("docker must use Linux x86-64 or ARM64 containers, found %s/%s", osName, arch)
	case cpus < minDockerCPUs || memory < minDockerMemory:
		return fmt.Errorf("allocate at least 2 CPUs and 3 GiB RAM to Docker; 4 GiB RAM is recommended")
	}
	return nil
}

// waitFor polls test until it reports done, fails, or limit elapses.
func waitFor(ctx context.Context, limit time.Duration, description string, test func(context.Context) (bool, error)) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		if done, err := test(ctx); done || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for %s: %w", description, ctx.Err())
		case <-ticker.C:
		}
	}
}
