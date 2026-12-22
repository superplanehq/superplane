package config

import "os"

func MCPRegistrationRetentionEnabled() bool {
	return os.Getenv("SUPERPLANE_MCP_REGISTRATION_RETENTION") == "yes"
}
