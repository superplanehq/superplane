package main

import (
	"context"
	"fmt"
	"net/http"
	"os"

	"github.com/superplanehq/superplane/pkg/runners/protocol"
)

func registerRunner(ctx context.Context, client *http.Client, url, token, tokenFile string, details protocol.RegistrationDetails) (protocol.Registration, error) {
	legacyToken := env("RUNNER_REGISTRATION_TOKEN", "")
	if err := os.Unsetenv("RUNNER_REGISTRATION_TOKEN"); err != nil {
		return protocol.Registration{}, err
	}
	if tokenFile != "" {
		if token != "" {
			return protocol.Registration{}, fmt.Errorf("use only one registration token input")
		}
		grant, err := os.ReadFile(tokenFile) // #nosec G304 -- the administrator supplies the bootstrap file path.
		if err != nil {
			return protocol.Registration{}, fmt.Errorf("read registration token file: %w", err)
		}
		if err := os.Remove(tokenFile); err != nil {
			return protocol.Registration{}, fmt.Errorf("remove registration token file: %w", err)
		}
		token = string(grant)
	} else if token == "" {
		token = legacyToken
	}
	return protocol.Register(ctx, client, url, token, details)
}
