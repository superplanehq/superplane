package dockerprovider

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/fleets/provider"
)

const (
	labelManaged        = "superplane.managed-runner"
	labelFleetManagerID = "superplane.fleet-manager-id"
	labelFleetID        = "superplane.fleet-id"
	labelRunnerID       = "superplane.runner-id"
	labelRunnerVersion  = "superplane.runner-version"
)

type Config struct {
	FleetManagerID string
	Image          string
	RunnerAPIURL   string
	Network        string
	Volumes        []string
	ExtraHosts     []string
	Init           bool
	User           string
	Entrypoint     []string
}

type commandRunner interface {
	Run(context.Context, ...string) ([]byte, error)
	RunWithInput(context.Context, io.Reader, ...string) ([]byte, error)
}

type dockerCLI struct{}

func (d dockerCLI) Run(ctx context.Context, args ...string) ([]byte, error) {
	return d.RunWithInput(ctx, nil, args...)
}

func (dockerCLI) RunWithInput(ctx context.Context, input io.Reader, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", args...) // #nosec G204 -- this provider intentionally invokes the Docker CLI with structured arguments.
	cmd.Stdin = input
	return cmd.CombinedOutput()
}

const tokenFile = "/tmp/superplane-bootstrap/registration-token"

type Provider struct {
	config Config
	docker commandRunner
	log    *slog.Logger
}

func New(config Config, log *slog.Logger) (*Provider, error) {
	return newProvider(config, dockerCLI{}, log)
}

func newProvider(
	config Config,
	docker commandRunner,
	log *slog.Logger,
) (*Provider, error) {
	config.FleetManagerID = strings.TrimSpace(config.FleetManagerID)
	config.Image = strings.TrimSpace(config.Image)
	config.RunnerAPIURL = strings.TrimRight(
		strings.TrimSpace(config.RunnerAPIURL),
		"/",
	)
	config.Network = strings.TrimSpace(config.Network)
	config.Volumes = nonEmpty(config.Volumes)
	config.ExtraHosts = nonEmpty(config.ExtraHosts)
	config.User = strings.TrimSpace(config.User)
	if config.FleetManagerID == "" {
		return nil, fmt.Errorf("Fleet Manager ID is required")
	}
	if config.Image == "" {
		return nil, fmt.Errorf("Docker runner image is required")
	}
	if len(config.Entrypoint) > 0 && strings.TrimSpace(config.Entrypoint[0]) == "" {
		return nil, fmt.Errorf("Docker runner entrypoint executable is required")
	}
	if docker == nil {
		return nil, fmt.Errorf("Docker command runner is required")
	}
	if log == nil {
		log = slog.Default()
	}
	return &Provider{config: config, docker: docker, log: log}, nil
}

func (p *Provider) Name() string {
	return "docker"
}

func (p *Provider) List(
	ctx context.Context,
	fleetID string,
) ([]provider.Resource, error) {
	format := strings.Join([]string{
		"{{.ID}}",
		`{{.Label "` + labelRunnerID + `"}}`,
		`{{.Label "` + labelFleetID + `"}}`,
		"{{.State}}",
		`{{.Label "` + labelFleetManagerID + `"}}`,
	}, "\t")
	args := []string{
		"ps",
		"-a",
		"--filter", "label=" + labelManaged + "=true",
		"--filter", "label=" + labelFleetID + "=" + fleetID,
		"--filter", "label=" + labelFleetManagerID + "=" + p.config.FleetManagerID,
		"--format", format,
	}
	output, err := p.docker.Run(ctx, args...)
	if err != nil {
		return nil, dockerError("list runner containers", output, err)
	}

	var resources []provider.Resource
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 5 || fields[0] == "" || fields[1] == "" {
			continue
		}
		managerID := strings.TrimSpace(fields[4])
		if managerID != p.config.FleetManagerID {
			continue
		}
		resources = append(resources, provider.Resource{
			ID:        fields[0],
			RunnerID:  fields[1],
			FleetID:   fields[2],
			State:     fields[3],
			CreatedAt: time.Time{},
		})
	}
	return resources, nil
}

type bootstrap struct {
	RunnerAPIURL      string            `json:"runner_api_url"`
	RegistrationToken string            `json:"registration_token"`
	Tags              map[string]string `json:"tags,omitempty"`
}

func (p *Provider) BuildBootstrap(
	request provider.RunnerBootstrap,
) ([]byte, error) {
	runnerAPIURL := request.RunnerAPIURL
	if p.config.RunnerAPIURL != "" {
		runnerAPIURL = p.config.RunnerAPIURL
	}
	return json.Marshal(bootstrap{
		RunnerAPIURL:      runnerAPIURL,
		RegistrationToken: request.RegistrationToken,
		Tags:              request.Tags,
	})
}

func (p *Provider) Create(
	ctx context.Context,
	request provider.CreateRequest,
) (provider.Resource, error) {
	if strings.TrimSpace(request.RunnerID) == "" {
		return provider.Resource{}, fmt.Errorf("runner ID is required")
	}
	if strings.TrimSpace(request.FleetID) == "" {
		return provider.Resource{}, fmt.Errorf("fleet ID is required")
	}
	var boot bootstrap
	if err := json.Unmarshal(request.Bootstrap, &boot); err != nil {
		return provider.Resource{}, fmt.Errorf("decode Docker runner bootstrap: %w", err)
	}
	if boot.RunnerAPIURL == "" || boot.RegistrationToken == "" {
		return provider.Resource{}, fmt.Errorf("Docker runner bootstrap is incomplete")
	}
	tags, err := provider.FormatRunnerTags(boot.Tags)
	if err != nil {
		return provider.Resource{}, fmt.Errorf("encode Docker runner tags: %w", err)
	}

	name := "superplane-runner-" + request.RunnerID
	args := []string{
		"create",
		"--name", name,
		"--label", labelManaged + "=true",
		"--label", labelFleetManagerID + "=" + p.config.FleetManagerID,
		"--label", labelFleetID + "=" + request.FleetID,
		"--label", labelRunnerID + "=" + request.RunnerID,
		"--label", labelRunnerVersion + "=" + request.RunnerVersion,
	}
	if p.config.Network != "" {
		args = append(args, "--network", p.config.Network)
	}
	for _, volume := range p.config.Volumes {
		args = append(args, "--volume", volume)
	}
	for _, host := range p.config.ExtraHosts {
		args = append(args, "--add-host", host)
	}
	if tags != "" {
		args = append(args, "--env", "RUNNER_TAGS="+tags)
	}
	if p.config.Init {
		args = append(args, "--init")
	}
	if p.config.User != "" {
		args = append(args, "--user", p.config.User)
	}
	if len(p.config.Entrypoint) > 0 {
		args = append(args, "--entrypoint", p.config.Entrypoint[0])
	}
	args = append(args, p.config.Image)
	if len(p.config.Entrypoint) > 1 {
		args = append(args, p.config.Entrypoint[1:]...)
	}
	args = append(
		args,
		"--url", boot.RunnerAPIURL,
		"--registration-token-file", tokenFile,
	)
	output, err := p.docker.Run(ctx, args...)
	if err != nil {
		return provider.Resource{}, dockerError(
			"create runner container",
			output,
			err,
		)
	}
	containerID := strings.TrimSpace(string(output))
	if containerID == "" {
		return provider.Resource{}, fmt.Errorf("Docker returned an empty container ID")
	}
	if err := p.startRunner(ctx, containerID, boot.RegistrationToken); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if output, cleanupErr := p.docker.Run(cleanup, "rm", "-f", containerID); cleanupErr != nil {
			p.log.Warn("remove unstarted Docker runner", slog.Any("error", dockerError("remove runner container", output, cleanupErr)))
		}
		return provider.Resource{}, err
	}
	p.log.Info(
		"created Docker runner",
		slog.String("runner_id", request.RunnerID),
		slog.String("fleet_id", request.FleetID),
		slog.String("container_id", containerID),
	)
	return provider.Resource{
		ID:        containerID,
		RunnerID:  request.RunnerID,
		FleetID:   request.FleetID,
		State:     "running",
		CreatedAt: time.Now().UTC(),
	}, nil
}

func (p *Provider) startRunner(ctx context.Context, containerID, token string) error {
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	// Only the runner can execute in this container at bootstrap. The directory
	// must permit the configured runner user to unlink the file before registration.
	if err := writer.WriteHeader(&tar.Header{Name: "superplane-bootstrap", Mode: 0777, Typeflag: tar.TypeDir}); err != nil {
		return err
	}
	if err := writer.WriteHeader(&tar.Header{Name: "superplane-bootstrap/registration-token", Mode: 0444, Size: int64(len(token))}); err != nil {
		return err
	}
	if _, err := io.WriteString(writer, token); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	if _, err := p.docker.RunWithInput(ctx, &archive, "cp", "-", containerID+":/tmp"); err != nil {
		return fmt.Errorf("copy Docker runner registration file: %w", err)
	}
	output, err := p.docker.Run(ctx, "start", containerID)
	if err != nil {
		return dockerError("start runner container", output, err)
	}
	return nil
}

func (p *Provider) Delete(
	ctx context.Context,
	resource provider.Resource,
) error {
	output, err := p.docker.Run(ctx, "rm", "-f", resource.ID)
	if err != nil {
		return dockerError("delete runner container", output, err)
	}
	return nil
}

func (p *Provider) DeletionIsSynchronous() bool {
	return true
}

func dockerError(operation string, output []byte, err error) error {
	message := strings.TrimSpace(string(output))
	if message == "" {
		return fmt.Errorf("%s: %w", operation, err)
	}
	return fmt.Errorf("%s: %w: %s", operation, err, message)
}

func nonEmpty(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, value)
		}
	}
	return out
}

var _ provider.SynchronousDeletionProvider = (*Provider)(nil)
