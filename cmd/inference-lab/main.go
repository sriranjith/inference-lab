// Command inference-lab runs the lab on a local kind cluster.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"

	"inference.local/lab/internal/lab"
)

// Set at release build time with -ldflags -X.
var (
	version     = "dev"
	imageTag    = lab.LocalTag
	imagePrefix = "ghcr.io/sriranjith/inference-lab"
)

const usage = "Usage: inference-lab up [--port 8081] | status | stop | reset --yes | version"

var errUsage = errors.New("invalid command or arguments")

func main() {
	os.Exit(exitCode())
}

func exitCode() int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil && ctx.Err() == nil {
		if errors.Is(err, errUsage) {
			fmt.Fprintln(os.Stderr, usage)
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
		return 1
	}
	return 0
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Println(usage)
		return nil
	}
	command, args := args[0], args[1:]
	if command == "version" && len(args) == 0 {
		fmt.Println(version)
		return nil
	}

	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	port := flags.Int("port", 8081, "localhost HTTP port")
	switch command {
	case "up":
	case "reset":
		if len(args) != 1 || args[0] != "--yes" {
			return errors.New("reset deletes the lab cluster, catalog, models and benchmarks. Run inference-lab reset --yes to proceed")
		}
		args = nil
	case "stop", "status":
	default:
		return errUsage
	}
	if command != "up" && len(args) > 0 {
		return errUsage
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errUsage
	}

	state, unlock, err := lockState()
	if err != nil {
		return err
	}
	defer unlock()

	binary, err := os.Executable()
	if err != nil {
		return err
	}
	l := &lab.Lab{
		Kind:        lab.BundledTool(binary, "kind"),
		Kubectl:     lab.BundledTool(binary, "kubectl"),
		Kubeconfig:  filepath.Join(state, "kubeconfig"),
		ImageTag:    imageTag,
		ImagePrefix: imagePrefix,
		Stdout:      os.Stdout,
		Stderr:      os.Stderr,
	}
	switch command {
	case "status":
		return l.Status(ctx)
	case "stop":
		return l.Stop(ctx)
	case "reset":
		return l.Reset(ctx)
	}

	if *port < 1 || *port > 65535 {
		return errors.New("port must be between 1 and 65535")
	}
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(*port))
	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("playground port %s is unavailable: %w", address, err)
	}
	_ = listener.Close()
	if err := l.Install(ctx); err != nil {
		return err
	}
	// Release the lock once ready so status and stop work while serving.
	return l.Serve(ctx, address, *port, func() error { unlock(); return nil })
}

// lockState creates the state directory and takes an exclusive lock so only
// one launcher mutates the lab at a time.
func lockState() (string, func(), error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return "", nil, err
	}
	state := filepath.Join(root, "inference-lab")
	if err := os.MkdirAll(state, 0o700); err != nil {
		return "", nil, err
	}
	stateDir, err := os.OpenRoot(state)
	if err != nil {
		return "", nil, err
	}
	defer stateDir.Close()
	lock, err := stateDir.OpenFile("lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		return "", nil, fmt.Errorf("cannot lock lab state: %w", err)
	}
	released := false
	return state, func() {
		if !released {
			released = true
			_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
			_ = lock.Close()
		}
	}, nil
}
