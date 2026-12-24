package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/superplanehq/superplane/pkg/runners/egress"
)

func waitForTaskRelay() error {
	if os.Getenv("SUPERPLANE_EGRESS_RELAY") != "1" {
		return nil
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		connection, err := net.DialTimeout("tcp4", egress.ProxyAddress, 100*time.Millisecond)
		if err == nil {
			return connection.Close()
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The namespace launcher runs this process after dropping privileges.
func runTaskRuntime(args []string) error {
	if os.Geteuid() == 0 {
		return fmt.Errorf("task runtime requires a non-root identity")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if args[0] == "task-runtime" || os.Getenv("SUPERPLANE_EGRESS_RELAY") == "1" {
		closeRelay, err := egress.StartRelay(ctx, egress.SocketMount)
		if err != nil {
			return err
		}
		defer closeRelay()
	}
	if args[0] == "task-relay" {
		<-ctx.Done()
		return nil
	}
	if len(args) < 2 {
		return fmt.Errorf("missing task command")
	}
	var environment []string
	encoded, err := os.ReadFile("/superplane-task-env")
	if err != nil {
		return err
	}
	if err := json.Unmarshal(encoded, &environment); err != nil {
		return err
	}
	// #nosec G204 G702 -- the runtime executes the task command directly after the sandbox launcher drops privileges.
	cmd := exec.CommandContext(ctx, args[1], args[2:]...)
	cmd.Env = environment
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			os.Exit(exit.ExitCode())
		}
		return err
	}
	return nil
}
