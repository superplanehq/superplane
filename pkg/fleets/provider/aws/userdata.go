package awsprovider

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"text/template"

	"github.com/superplanehq/superplane/pkg/fleets/provider"
	"github.com/superplanehq/superplane/pkg/runners/egress"
)

//go:embed userdata.sh.tmpl
var userDataTemplateSource string

var userDataTemplate = template.Must(template.New("userdata").Funcs(template.FuncMap{
	"shellQuote": strconv.Quote,
	"literal":    func(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" },
}).Parse(userDataTemplateSource))

type userData struct {
	provider.RunnerBootstrap
	CloudWatchAgentConfig string
	Tags                  string
	TaskEgress            string
}

type cloudWatchAgentConfig struct {
	Agent cloudWatchAgentSettings `json:"agent"`
	Logs  cloudWatchLogs          `json:"logs"`
}

type cloudWatchAgentSettings struct {
	Region string `json:"region"`
}

type cloudWatchLogs struct {
	LogsCollected      cloudWatchLogsCollected `json:"logs_collected"`
	ForceFlushInterval int                     `json:"force_flush_interval"`
}

type cloudWatchLogsCollected struct {
	Files    cloudWatchLogFiles `json:"files"`
	Journald cloudWatchJournal  `json:"journald"`
}

type cloudWatchLogFiles struct {
	CollectList []cloudWatchLogFile `json:"collect_list"`
}

type cloudWatchLogFile struct {
	FilePath      string `json:"file_path"`
	LogGroupName  string `json:"log_group_name"`
	LogStreamName string `json:"log_stream_name"`
}

type cloudWatchJournal struct {
	CollectList []cloudWatchJournalSource `json:"collect_list"`
}

type cloudWatchJournalSource struct {
	LogGroupName  string `json:"log_group_name"`
	LogStreamName string `json:"log_stream_name"`
	Priority      string `json:"priority"`
}

func buildUserData(
	request provider.RunnerBootstrap,
	cloudWatchRegion string,
	cloudWatchLogGroup string,
	taskEgress egress.Config,
) ([]byte, error) {
	switch {
	case strings.TrimSpace(request.RunnerID) == "":
		return nil, fmt.Errorf("runner ID is required")
	case strings.TrimSpace(request.FleetID) == "":
		return nil, fmt.Errorf("fleet ID is required")
	case strings.TrimSpace(request.RunnerAPIURL) == "":
		return nil, fmt.Errorf("runner API URL is required")
	case strings.TrimSpace(request.RegistrationToken) == "":
		return nil, fmt.Errorf("runner registration token is required")
	case strings.TrimSpace(request.Artifact.URL) == "":
		return nil, fmt.Errorf("runner artifact URL is required")
	case len(strings.TrimSpace(request.Artifact.SHA256)) != 64:
		return nil, fmt.Errorf("runner artifact SHA-256 is invalid")
	}

	templateData := userData{RunnerBootstrap: request}
	policy, err := json.Marshal(taskEgress)
	if err != nil {
		return nil, err
	}
	templateData.TaskEgress = string(policy)
	tags, err := provider.FormatRunnerTags(request.Tags)
	if err != nil {
		return nil, fmt.Errorf("encode runner tags: %w", err)
	}
	templateData.Tags = tags
	if cloudWatchLogGroup != "" {
		config := cloudWatchAgentConfig{
			Agent: cloudWatchAgentSettings{Region: cloudWatchRegion},
			Logs: cloudWatchLogs{
				ForceFlushInterval: 1,
				LogsCollected: cloudWatchLogsCollected{
					Files: cloudWatchLogFiles{
						CollectList: []cloudWatchLogFile{{
							FilePath:      "/var/log/superplane-runner.log",
							LogGroupName:  cloudWatchLogGroup,
							LogStreamName: "{instance_id}",
						}, {
							FilePath:      "/var/log/cloud-init.log",
							LogGroupName:  cloudWatchLogGroup,
							LogStreamName: "{instance_id}/cloud-init",
						}, {
							FilePath:      "/var/log/cloud-init-output.log",
							LogGroupName:  cloudWatchLogGroup,
							LogStreamName: "{instance_id}/cloud-init-output",
						}},
					},
					Journald: cloudWatchJournal{
						CollectList: []cloudWatchJournalSource{{
							LogGroupName:  cloudWatchLogGroup,
							LogStreamName: "{instance_id}/system",
							Priority:      "info",
						}},
					},
				},
			},
		}
		encoded, err := json.Marshal(config)
		if err != nil {
			return nil, fmt.Errorf("encode CloudWatch Agent config: %w", err)
		}
		templateData.CloudWatchAgentConfig = string(encoded)
	}

	var output bytes.Buffer
	if err := userDataTemplate.Execute(&output, templateData); err != nil {
		return nil, fmt.Errorf("render AWS runner bootstrap: %w", err)
	}
	return output.Bytes(), nil
}
