package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	flag "github.com/spf13/pflag"
	"github.com/superplanehq/superplane/pkg/reviewer"
	"github.com/superplanehq/superplane/pkg/runners/agent"
	"github.com/superplanehq/superplane/pkg/runners/egress"
	"github.com/superplanehq/superplane/pkg/runners/hosttags"
	"github.com/superplanehq/superplane/pkg/runners/protocol"
)

var Version = "dev"

const tagsFromEC2Environment = "RUNNER_TAGS_FROM_EC2_METADATA"

func main() {
	if len(os.Args) == 2 && os.Args[1] == "ec2-metadata-enabled" {
		fmt.Println(envBool(tagsFromEC2Environment, false))
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "task-runtime" || os.Args[1] == "task-relay") {
		if err := runTaskRuntime(os.Args[1:]); err != nil {
			slog.Error("task runtime stopped", slog.Any("error", err))
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "task-relay-ready" {
		if err := waitForTaskRelay(); err != nil {
			slog.Error("task relay unavailable", slog.Any("error", err))
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "review" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		err := reviewer.Run(ctx, os.Args[2:], os.Stdout, os.Stderr, nil)
		stop()
		if err != nil {
			slog.Error("review failed", slog.Any("error", err))
			os.Exit(1)
		}
		return
	}
	if printVersion(os.Args[1:], os.Stdout) {
		return
	}
	if err := run(); err != nil {
		slog.Error("runner stopped", slog.Any("error", err))
		os.Exit(1)
	}
}

func printVersion(args []string, output io.Writer) bool {
	if len(args) != 1 || args[0] != "--version" {
		return false
	}
	fmt.Fprintf(output, "runner %s\n", Version)
	return true
}

func run() error {
	var tags map[string]string
	if err := registerRunnerTagFlags(flag.CommandLine, &tags); err != nil {
		return err
	}
	tagsFromEC2 := flag.Bool("tags-from-ec2-metadata", envBool(tagsFromEC2Environment, false), "add EC2 instance details as runner tags")
	tagsFromGCP := flag.Bool("tags-from-gcp-metadata", envBool("RUNNER_TAGS_FROM_GCP_METADATA", false), "add Google Cloud instance details as runner tags")
	defaultWorkDirectory, err := agent.ResolveTaskWorkDir()
	if err != nil {
		return err
	}

	apiURL := flag.String(
		"url",
		env("RUNNER_API_URL", ""),
		"SuperPlane runner API base URL",
	)
	registrationToken := flag.String(
		"registration-token",
		"",
		"single-use generic or task-specific registration token",
	)
	registrationTokenFile := flag.String("registration-token-file", "", "read and remove a single-use registration token file")
	spoolDirectory := flag.String(
		"spool-directory",
		env(
			"RUNNER_LOG_SPOOL_DIRECTORY",
			os.TempDir()+"/superplane-runner-logs",
		),
		"directory for unacknowledged log chunks",
	)
	taskWorkDirectory := flag.String(
		"task-work-directory",
		env("RUNNER_TASK_WORK_DIRECTORY", defaultWorkDirectory),
		"host task working directory",
	)
	resetTaskHome := flag.Bool(
		"reset-task-home",
		envBool("RUNNER_RESET_TASK_HOME", false),
		"create a fresh HOME for the task",
	)
	maxExecutionSeconds := flag.Int(
		"max-execution-seconds",
		envInt("RUNNER_MAX_EXECUTION_SECONDS", 0),
		"maximum execution time in seconds; zero uses the task limit",
	)
	logChunkBytes := flag.Int64(
		"log-chunk-bytes",
		envInt64("RUNNER_LOG_CHUNK_BYTES", 64*1024),
		"target size for one log upload",
	)
	logSpoolMaxBytes := flag.Int64(
		"log-spool-max-bytes",
		envInt64("RUNNER_LOG_SPOOL_MAX_BYTES", 10*1024*1024),
		"maximum unacknowledged log bytes on disk",
	)
	flag.Parse()

	if strings.TrimSpace(*apiURL) == "" {
		return fmt.Errorf("--url or RUNNER_API_URL is required")
	}
	var isolation *agent.TaskIsolation
	if *tagsFromEC2 {
		var policy egress.Config
		raw := strings.TrimSpace(os.Getenv("RUNNER_EC2_TASK_POLICY"))
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.DisallowUnknownFields()
		if !strings.HasPrefix(raw, "{") || decoder.Decode(&policy) != nil || decoder.Decode(new(any)) != io.EOF {
			return fmt.Errorf("RUNNER_EC2_TASK_POLICY must contain an EC2 task policy object")
		}
		binary, err := os.Executable()
		if err != nil {
			return err
		}
		isolation, err = agent.NewTaskIsolation(policy, binary)
		if err != nil {
			return err
		}
		if err := isolation.Prepare(); err != nil {
			return err
		}
	}
	if *tagsFromEC2 {
		cloudTags, err := hosttags.FromEC2(context.Background())
		if err != nil {
			slog.Warn("EC2 tags unavailable", slog.Any("error", err))
		}
		for key, value := range cloudTags {
			if _, exists := tags[key]; !exists {
				tags[key] = value
			}
		}
	}
	if *tagsFromGCP {
		cloudTags, err := hosttags.FromGCP(context.Background())
		if err != nil {
			slog.Warn("Google Cloud tags unavailable", slog.Any("error", err))
		}
		for key, value := range cloudTags {
			if _, exists := tags[key]; !exists {
				tags[key] = value
			}
		}
	}
	details, err := registrationDetails(tags)
	if err != nil {
		return err
	}
	details.Version = Version

	startupContext, stopStartup := signal.NotifyContext(
		context.Background(),
		syscall.SIGINT,
		syscall.SIGTERM,
	)
	defer stopStartup()

	httpClient := &http.Client{Timeout: 30 * time.Second}
	registrationContext, cancelRegistration := context.WithTimeout(startupContext, 30*time.Second)
	registration, err := registerRunner(
		registrationContext,
		httpClient,
		*apiURL,
		*registrationToken,
		*registrationTokenFile,
		details,
	)
	cancelRegistration()
	if err != nil {
		return err
	}
	stopStartup()

	shutdown := make(chan struct{}, 2)
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(signals)
	go forwardShutdownSignals(signals, shutdown, slog.Default())

	config := agent.DefaultConfig()
	config.BaseURL = *apiURL
	config.Registration = registration
	config.Version = Version
	config.TaskWorkDir = *taskWorkDirectory
	config.ResetTaskHome = *resetTaskHome
	config.TaskIsolation = isolation
	config.MaxExecutionSeconds = *maxExecutionSeconds
	config.LogSpoolDirectory = *spoolDirectory
	config.LogChunkBytes = *logChunkBytes
	config.LogSpoolMaxBytes = *logSpoolMaxBytes
	config.Shutdown = shutdown
	config.Log = slog.Default()

	slog.Info(
		"runner registered",
		slog.String("runner_id", registration.RunnerID),
		slog.String("fleet_id", registration.FleetID),
		slog.String("version", Version),
	)
	runner := &agent.Agent{HTTP: httpClient, Config: config}
	return runner.Run(context.Background())
}

func registerRunnerTagFlags(flags *flag.FlagSet, tags *map[string]string) error {
	flags.StringToStringVar(tags, "tags", map[string]string{}, "runner tags in comma-separated key=value form")
	value := flags.Lookup("tags").Value
	flags.Var(value, "tag", "runner tag in key=value form (repeatable)")
	if configured := strings.TrimSpace(os.Getenv("RUNNER_TAGS")); configured != "" {
		if err := value.Set(configured); err != nil {
			return fmt.Errorf("parse RUNNER_TAGS: %w", err)
		}
	}
	return nil
}

func registrationDetails(tags map[string]string) (protocol.RegistrationDetails, error) {
	for _, reserved := range []string{"os", "arch", "hostname", "ip"} {
		if _, exists := tags[reserved]; exists {
			return protocol.RegistrationDetails{}, fmt.Errorf("runner tag %q is reserved", reserved)
		}
	}
	hostname, err := os.Hostname()
	if err != nil {
		return protocol.RegistrationDetails{}, fmt.Errorf("read runner hostname: %w", err)
	}
	if strings.TrimSpace(hostname) == "" {
		return protocol.RegistrationDetails{}, fmt.Errorf("runner hostname is empty")
	}
	mergedTags := make(map[string]string, len(tags))
	for key, value := range tags {
		mergedTags[key] = value
	}
	return protocol.RegistrationDetails{
		OS: runtime.GOOS, Arch: runtime.GOARCH, Hostname: hostname, Tags: mergedTags,
	}, nil
}

func forwardShutdownSignals(
	signals <-chan os.Signal,
	shutdown chan<- struct{},
	log *slog.Logger,
) {
	for received := range signals {
		log.Info(
			"runner received shutdown signal",
			slog.String("signal", received.String()),
		)
		shutdown <- struct{}{}
	}
}

func env(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}

func envBool(name string, fallback bool) bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	if value == "" {
		return fallback
	}
	return value == "1" || value == "true" || value == "yes"
}

func envInt(name string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func envInt64(name string, fallback int64) int64 {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return fallback
	}
	return parsed
}
