package config

import (
	"fmt"
	"os"
)

const MaxWebhookPayloadSize = 512 * 1024

func PublicAPIBasePath() string {
	return os.Getenv("PUBLIC_API_BASE_PATH")
}

// IsSelfHosted identifies single-host installs and the self-hosted Helm chart.
// Kubernetes alone does not distinguish a self-hosted cluster from Cloud.
func IsSelfHosted() bool {
	return os.Getenv("SUPERPLANE_INSTALLATION_TYPE") == "single-host" || os.Getenv("SUPERPLANE_SELF_HOSTED") == "yes"
}

func RabbitMQURL() (string, error) {
	URL := os.Getenv("RABBITMQ_URL")
	if URL == "" {
		return "", fmt.Errorf("RABBITMQ_URL not set")
	}

	return URL, nil
}

func MaxEmitCount() int {
	return intFromEnv("SUPERPLANE_MAX_EMIT_COUNT", 100)
}

func MaxPayloadSize() int {
	return intFromEnv("SUPERPLANE_MAX_PAYLOAD_SIZE", 512*1024)
}
