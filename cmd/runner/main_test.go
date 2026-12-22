package main

import (
	"bytes"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/spf13/pflag"
)

func TestRunnerTagsAcceptListAndSingleTag(t *testing.T) {
	t.Setenv("RUNNER_TAGS", `fleet_manager_id=manager-a,"note=hello, world"`)
	flags := pflag.NewFlagSet("runner", pflag.ContinueOnError)
	var tags map[string]string
	if err := registerRunnerTagFlags(flags, &tags); err != nil {
		t.Fatal(err)
	}
	if err := flags.Parse([]string{"--tag", "role=worker", "--tags", "role=builder,zone=us-east-1"}); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"fleet_manager_id": "manager-a", "note": "hello, world", "role": "builder", "zone": "us-east-1"}
	if !reflect.DeepEqual(tags, want) {
		t.Fatalf("tags = %#v, want %#v", tags, want)
	}
}

func TestForwardShutdownSignalsLogsSignal(t *testing.T) {
	var logs bytes.Buffer
	signals := make(chan os.Signal, 1)
	shutdown := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		forwardShutdownSignals(
			signals,
			shutdown,
			slog.New(slog.NewTextHandler(&logs, nil)),
		)
		close(done)
	}()

	signals <- syscall.SIGTERM
	close(signals)

	select {
	case <-shutdown:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for forwarded shutdown")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for signal forwarding to stop")
	}
	if !strings.Contains(logs.String(), "runner received shutdown signal") {
		t.Fatalf("missing shutdown signal log:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "signal="+syscall.SIGTERM.String()) {
		t.Fatalf("missing signal name:\n%s", logs.String())
	}
}

func TestPrintVersion(t *testing.T) {
	previousVersion := Version
	Version = "v1.2.3-rc.1"
	t.Cleanup(func() { Version = previousVersion })

	var output bytes.Buffer
	if !printVersion([]string{"--version"}, &output) {
		t.Fatal("expected --version to be handled")
	}
	if output.String() != "runner v1.2.3-rc.1\n" {
		t.Fatalf("version output = %q", output.String())
	}
}

func TestRunRejectsPositionalArguments(t *testing.T) {
	args, flags := os.Args, pflag.CommandLine
	t.Cleanup(func() {
		os.Args, pflag.CommandLine = args, flags
	})
	os.Args = []string{"runner", "unexpected", "--url", "https://runner.example.invalid"}
	pflag.CommandLine = pflag.NewFlagSet("runner", pflag.ContinueOnError)
	t.Setenv("RUNNER_TAGS", "")
	t.Setenv("RUNNER_REGISTRATION_TOKEN", "")

	err := run()
	if err == nil || err.Error() != "unexpected positional arguments" {
		t.Fatalf("run() error = %v, want an argument error", err)
	}
}
