// Command preparer downloads, validates and publishes a model artifact, or
// removes one in cleanup mode. It runs as a Kubernetes Job created by the
// operator and reports its manifest through the termination message.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"inference.local/lab/internal/preparer"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, preparer.DefaultTimeout)
	defer cancel()

	manifest, err := preparer.New().Run(ctx, preparer.RequestFromEnv())
	if err != nil || manifest == nil {
		return err
	}
	if err := os.WriteFile(preparer.DefaultTerminationPath, manifest, 0o600); err != nil {
		return fmt.Errorf("write termination message: %w", err)
	}
	fmt.Println(string(manifest))
	return nil
}
