package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"inference.local/lab/config"
)

const (
	cluster   = "inference-lab-local"
	node      = cluster + "-control-plane"
	namespace = "inference-lab"
	nodeImage = "kindest/node:v1.35.0@sha256:4613778f3cfcd10e615029370f5786704559103cf27bef934597ba562b269661"
)

var version = "dev"
var imageTag = "local"
var imagePrefix = "ghcr.io/sriranjith/inference-lab"

type lab struct {
	kind, kubectl, kubeconfig string
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	usage := "Usage: inference-lab up [--port 8081] | status | stop | reset --yes | version"
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Println(usage)
		return nil
	}
	if args[0] == "version" && len(args) == 1 {
		fmt.Println(version)
		return nil
	}

	options := flag.NewFlagSet(args[0], flag.ContinueOnError)
	var port *int
	switch args[0] {
	case "up":
		port = options.Int("port", 8081, "localhost HTTP port")
	case "reset":
		if len(args) != 2 || args[1] != "--yes" {
			return fmt.Errorf("reset deletes the lab cluster, catalog, models and benchmarks. Run inference-lab reset --yes to proceed")
		}
		args = args[:1]
	case "stop", "status":
	default:
		return fmt.Errorf("%s", usage)
	}
	if err := options.Parse(args[1:]); err != nil {
		return err
	}
	if options.NArg() != 0 {
		return fmt.Errorf("%s", usage)
	}
	stateRoot, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	state := filepath.Join(stateRoot, "inference-lab")
	if err := os.MkdirAll(state, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(state, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("cannot lock lab state: %w", err)
	}

	binary, err := os.Executable()
	if err != nil {
		return err
	}
	l := lab{
		kind:       bundledTool(binary, "kind"),
		kubectl:    bundledTool(binary, "kubectl"),
		kubeconfig: filepath.Join(state, "kubeconfig"),
	}
	switch args[0] {
	case "status":
		return runCommand(l.kube(ctx, "get", "pods,modeldeployments,modelartifacts,pvc"))
	case "stop", "reset":
		exists, err := clusterExists(ctx)
		if err != nil || !exists {
			return err
		}
		if args[0] == "stop" {
			return runCommand(exec.CommandContext(ctx, "docker", "stop", node))
		}
		return runCommand(l.kindCommand(ctx, "delete", "cluster", "--name", cluster))
	}

	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(*port))
	if *port < 1 || *port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535")
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return fmt.Errorf("Playground port %s is unavailable: %w", address, err)
	}
	listener.Close()
	setup, cancel := context.WithTimeout(ctx, 45*time.Minute)
	defer cancel()
	if err := l.install(setup); err != nil {
		return err
	}
	return l.serve(ctx, address, *port, func() error {
		return syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	})
}

func bundledTool(binary, name string) string {
	path := filepath.Join(filepath.Dir(binary), "tools", name)
	if _, err := os.Stat(path); err == nil {
		return path
	}
	return name
}

func (l lab) kube(ctx context.Context, args ...string) *exec.Cmd {
	prefix := []string{"--kubeconfig", l.kubeconfig, "--context", "kind-" + cluster, "--namespace", namespace}
	return exec.CommandContext(ctx, l.kubectl, append(prefix, args...)...)
}

func (l lab) kindCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, l.kind, args...)
	cmd.Env = append(os.Environ(), "KIND_EXPERIMENTAL_PROVIDER=docker", "KUBECONFIG="+l.kubeconfig)
	return cmd
}

func runCommand(cmd *exec.Cmd) error {
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(cmd.Path), err)
	}
	return nil
}

func clusterExists(ctx context.Context) (bool, error) {
	out, err := exec.CommandContext(ctx, "docker", "ps", "-a", "--filter",
		"label=io.x-k8s.kind.cluster="+cluster, "--format", "{{.Names}}").CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("query Docker: %w: %s", err, bytes.TrimSpace(out))
	}
	for _, name := range strings.Fields(string(out)) {
		if name == node {
			return true, nil
		}
	}
	return false, nil
}

func (l lab) install(ctx context.Context) error {
	if err := checkDocker(ctx); err != nil {
		return err
	}
	images := map[string]string{}
	for _, component := range []string{"operator", "platform", "preparer"} {
		local := "inference-" + component + ":local"
		images[local] = local
		if imageTag != "local" {
			images[local] = imagePrefix + "-" + component + ":" + imageTag
		}
		image := images[local]
		if exec.CommandContext(ctx, "docker", "image", "inspect", image).Run() == nil {
			continue
		}
		if imageTag == "local" {
			return fmt.Errorf("missing %s; build the local images first", image)
		}
		if err := runCommand(exec.CommandContext(ctx, "docker", "pull", image)); err != nil {
			return fmt.Errorf("pull %s: %w. For private packages, run docker login ghcr.io with a GitHub token that has read:packages", image, err)
		}
	}

	exists, err := clusterExists(ctx)
	if err != nil {
		return err
	}
	if !exists {
		if err := runCommand(l.kindCommand(ctx, "create", "cluster", "--name", cluster, "--image", nodeImage, "--wait", "5m", "--kubeconfig", l.kubeconfig)); err != nil {
			return err
		}
	} else {
		if err := runCommand(exec.CommandContext(ctx, "docker", "start", node)); err != nil {
			return err
		}
		if err := runCommand(l.kindCommand(ctx, "export", "kubeconfig", "--name", cluster, "--kubeconfig", l.kubeconfig)); err != nil {
			return err
		}
		if err := waitFor(ctx, 3*time.Minute, "Kubernetes API", func(ctx context.Context) (bool, error) {
			return l.kube(ctx, "--request-timeout=3s", "get", "--raw=/readyz").Run() == nil, nil
		}); err != nil {
			return err
		}
	}
	if err := runCommand(l.kindCommand(ctx, "load", "docker-image", "--name", cluster,
		images["inference-operator:local"], images["inference-platform:local"], images["inference-preparer:local"])); err != nil {
		return err
	}

	replacements := strings.NewReplacer(
		"inference-operator:local", images["inference-operator:local"],
		"inference-platform:local", images["inference-platform:local"],
		"inference-preparer:local", images["inference-preparer:local"],
	)
	if err := l.apply(ctx, strings.NewReader("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: "+namespace+"\n")); err != nil {
		return err
	}
	for _, file := range []string{"crd.yaml", "catalog.yaml", "artifact.yaml"} {
		if err := l.applyFile(ctx, file, replacements); err != nil {
			return err
		}
	}
	crds := []string{"crd/modeldeployments.inference.local", "crd/models.inference.local",
		"crd/benchmarkruns.inference.local", "crd/modelartifacts.inference.local"}
	if err := runCommand(l.kube(ctx, append([]string{"wait", "--for=condition=Established", "--timeout=120s"}, crds...)...)); err != nil {
		return err
	}
	for _, file := range []string{"operator.yaml", "platform.yaml"} {
		if err := l.applyFile(ctx, file, replacements); err != nil {
			return err
		}
	}
	for _, deployment := range []string{"inference-operator", "platform-api"} {
		if err := runCommand(l.kube(ctx, "rollout", "status", "deployment/"+deployment, "--timeout=180s")); err != nil {
			return err
		}
	}
	return nil
}

func (l lab) applyFile(ctx context.Context, file string, replacements *strings.Replacer) error {
	contents, err := config.Manifests.ReadFile(file)
	if err != nil {
		return err
	}
	if err := l.apply(ctx, strings.NewReader(replacements.Replace(string(contents)))); err != nil {
		return fmt.Errorf("apply %s: %w", file, err)
	}
	return nil
}

func (l lab) apply(ctx context.Context, input io.Reader) error {
	cmd := l.kube(ctx, "apply", "-f", "-")
	cmd.Stdin = input
	return runCommand(cmd)
}

func checkDocker(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, "docker", "info", "--format", "{{.OSType}} {{.Architecture}} {{.NCPU}} {{.MemTotal}}").Output()
	if err != nil {
		return fmt.Errorf("start a Docker-compatible engine running Linux containers: %w", err)
	}
	var osName, arch string
	var cpus, memory uint64
	if _, err := fmt.Sscan(string(out), &osName, &arch, &cpus, &memory); err != nil {
		return fmt.Errorf("read Docker engine details: %w", err)
	}
	if osName != "linux" || (arch != "aarch64" && arch != "arm64" && arch != "x86_64" && arch != "amd64") {
		return fmt.Errorf("Docker must use Linux x86-64 or ARM64 containers, found %s/%s", osName, arch)
	}
	if cpus < 2 || memory < 3<<30 {
		return fmt.Errorf("allocate at least 2 CPUs and 3 GiB RAM to Docker; 4 GiB RAM is recommended")
	}
	return nil
}

func waitFor(ctx context.Context, limit time.Duration, description string, test func(context.Context) (bool, error)) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		if ready, err := test(ctx); ready || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for %s: %w", description, ctx.Err())
		case <-ticker.C:
		}
	}
}
