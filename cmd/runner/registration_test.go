package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/superplanehq/superplane/pkg/runners/protocol"
)

func TestRegisterRunnerConsumesBootstrapFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registration-token")
	if err := os.WriteFile(path, []byte("synthetic-grant"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RUNNER_REGISTRATION_TOKEN", "legacy-grant")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer synthetic-grant" {
			t.Error("registration did not use the bootstrap grant")
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("bootstrap grant was not removed: %v", err)
		}
		if _, exists := os.LookupEnv("RUNNER_REGISTRATION_TOKEN"); exists {
			t.Error("legacy registration environment was not cleared")
		}
		fmt.Fprint(w, `{"runner_id":"runner","fleet_id":"fleet","access_token":"synthetic-runner-access"}`)
	}))
	defer server.Close()

	registration, err := registerRunner(t.Context(), server.Client(), server.URL, "", path, protocol.RegistrationDetails{Version: "test"})
	if err != nil || registration.RunnerID != "runner" {
		t.Fatalf("registration failed: %v", err)
	}
}
