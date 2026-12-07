package adminclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCreateRunnerUsesFleetPathAndAdminBearer(t *testing.T) {
	var received CreateRunnerRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/admin/api/installation/fleets/linux-amd64/runners" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer personal-token" {
			t.Fatalf("authorization = %q", r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"runner":{"id":"runner-1","fleetId":"linux-amd64","state":"pending","runnerVersion":"1.2.3","ephemeral":true},
			"registrationToken":"registration-token",
			"registrationExpiresAt":"2026-09-27T15:00:00Z",
			"runnerApiUrl":"https://superplane.example/runner/v1",
			"displayName":"runner-runner-1"
		}`))
	}))
	defer server.Close()

	client, err := New(server.URL, "personal-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.CreateRunner(context.Background(), "linux-amd64", CreateRunnerRequest{
		IdempotencyKey: "fleet-manager/linux-amd64/generic/request-1",
		Ephemeral:      true,
	})
	if err != nil {
		t.Fatal(err)
	}

	if received.IdempotencyKey != "fleet-manager/linux-amd64/generic/request-1" ||
		!received.Ephemeral {
		t.Fatalf("request = %#v", received)
	}
	if response.Runner.ID != "runner-1" || response.Runner.RunnerVersion != "1.2.3" {
		t.Fatalf("response = %#v", response)
	}
}

func TestCapacityAndListQueriesUseProtoJSONNames(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/admin/api/installation/fleets/fleet-a/capacity":
			if r.URL.Query().Get("generation") != "gen-1" || r.URL.Query().Get("waitSeconds") != "30" {
				t.Fatalf("capacity query = %q", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{
				"runnableTasks":"2",
				"pendingRunners":"1",
				"idleRunners":"0",
				"busyRunners":"3",
				"terminatedRunners":"4",
				"generation":"gen-2"
			}`))
		case "/admin/api/installation/fleets/fleet-a/runners":
			states := r.URL.Query()["states"]
			if len(states) != 2 || states[0] != "pending" || states[1] != "idle" {
				t.Fatalf("states = %#v", states)
			}
			if r.URL.Query().Get("limit") != "1000" {
				t.Fatalf("limit = %q", r.URL.Query().Get("limit"))
			}
			_, _ = w.Write([]byte(`{"runners":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client, err := New(server.URL, "personal-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	capacity, err := client.GetFleetCapacity(context.Background(), "fleet-a", "gen-1", 30)
	if err != nil {
		t.Fatal(err)
	}
	if capacity.RunnableTasks != 2 || capacity.BusyRunners != 3 {
		t.Fatalf("capacity = %#v", capacity)
	}
	if _, err := client.ListRunners(
		context.Background(),
		"fleet-a",
		[]string{RunnerStatePending, RunnerStateIdle},
		1000,
	); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPErrorIncludesStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "runner is busy", http.StatusConflict)
	}))
	defer server.Close()

	client, err := New(server.URL, "personal-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.DeleteRunner(context.Background(), "fleet-a", "runner-1", []string{RunnerStateIdle})
	if !IsStatus(err, http.StatusConflict) {
		t.Fatalf("error = %v", err)
	}
}

func TestDeleteRunnerSendsStatePrecondition(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/admin/api/installation/fleets/fleet-a/runners/runner-1" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		if states := r.URL.Query()["states"]; len(states) != 2 || states[0] != RunnerStatePending || states[1] != RunnerStateIdle {
			t.Errorf("state precondition = %q", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"runner":{"id":"runner-1","state":"terminated"}}`))
	}))
	defer server.Close()
	client, err := New(server.URL, "personal-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	runner, err := client.DeleteRunner(t.Context(), "fleet-a", "runner-1", []string{RunnerStatePending, RunnerStateIdle})
	if err != nil {
		t.Fatal(err)
	}
	if runner.State != RunnerStateTerminated {
		t.Fatalf("runner state = %q", runner.State)
	}
}

func TestCreateAndUpdateFleetUseInstallationEndpoints(t *testing.T) {
	requests := make([]string, 0, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer personal-token" {
			t.Fatalf("authorization = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"fleet":{"id":"linux-amd64","runnerVersion":"v1.2.3"}}`))
	}))
	defer server.Close()

	client, err := New(server.URL, "personal-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	spec := FleetSpec{OperatingSystem: "linux", Architecture: "amd64"}
	if _, err := client.CreateFleet(context.Background(), CreateFleetRequest{
		FleetID: "linux-amd64", RunnerVersion: "v1.2.3", Spec: spec,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.UpdateFleet(context.Background(), "linux-amd64", UpdateFleetRequest{
		RunnerVersion: "v1.2.3", Spec: spec,
	}); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"POST /admin/api/installation/fleets",
		"PATCH /admin/api/installation/fleets/linux-amd64",
	}
	if len(requests) != len(want) || requests[0] != want[0] || requests[1] != want[1] {
		t.Fatalf("requests = %#v, want %#v", requests, want)
	}
}

func TestCreateFleetRetriesServerFailure(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls == 1 {
			http.Error(w, "temporary failure", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"fleet":{"id":"linux-amd64"}}`))
	}))
	defer server.Close()

	client, err := New(server.URL, "personal-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.CreateFleet(context.Background(), CreateFleetRequest{FleetID: "linux-amd64"}); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
}

func TestDescribeRunnerUsesFleetAndRunnerPath(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("method = %q", r.Method)
		}
		if r.URL.Path != "/admin/api/installation/fleets/fleet-a/runners/runner-1" {
			t.Fatalf("path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{
			"runner":{"id":"runner-1","fleetId":"fleet-a","state":"terminated","runnerVersion":"1.2.3"}
		}`))
	}))
	defer server.Close()

	client, err := New(server.URL, "personal-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	runner, err := client.DescribeRunner(context.Background(), "fleet-a", "runner-1")
	if err != nil {
		t.Fatal(err)
	}
	if runner.ID != "runner-1" || runner.State != RunnerStateTerminated {
		t.Fatalf("runner = %#v", runner)
	}
}

func TestCreateRunnerRetriesServerFailureWithSameIdempotencyKey(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var request CreateRunnerRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		if request.IdempotencyKey != "stable-key" {
			t.Fatalf("idempotency key = %q", request.IdempotencyKey)
		}
		if calls == 1 {
			http.Error(w, "temporary failure", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{
			"runner":{"id":"runner-1","fleetId":"fleet-a","state":"pending","runnerVersion":"1.0.0"},
			"registrationToken":"token",
			"registrationExpiresAt":"2026-09-27T15:00:00Z",
			"runnerApiUrl":"https://superplane.example/runner/v1",
			"displayName":"runner-runner-1"
		}`))
	}))
	defer server.Close()

	client, err := New(server.URL, "personal-token", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.CreateRunner(context.Background(), "fleet-a", CreateRunnerRequest{
		IdempotencyKey: "stable-key",
		Ephemeral:      true,
	}); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
}

func TestOrganizationClientScopesAllOperations(t *testing.T) {
	const organizationID = "16cdb689-0b81-4b91-a417-cc0aa11eaa72"
	base := "/api/v1/organizations/" + organizationID
	cases := []struct {
		name, method, path string
		runner             bool
		call               func(*Client) error
	}{
		{"list fleets", "GET", "/fleets", false, func(c *Client) error { _, err := c.ListFleets(t.Context()); return err }},
		{"describe fleet", "GET", "/fleets/builds", false, func(c *Client) error { _, err := c.DescribeFleet(t.Context(), "builds"); return err }},
		{"create fleet", "POST", "/fleets", false, func(c *Client) error {
			_, err := c.CreateFleet(t.Context(), CreateFleetRequest{FleetID: "builds"})
			return err
		}},
		{"update fleet", "PATCH", "/fleets/builds", false, func(c *Client) error {
			_, err := c.UpdateFleet(t.Context(), "builds", UpdateFleetRequest{})
			return err
		}},
		{"capacity", "GET", "/fleets/builds/capacity", false, func(c *Client) error { _, err := c.GetFleetCapacity(t.Context(), "builds", "", 0); return err }},
		{"create runner", "POST", "/runners", true, func(c *Client) error {
			_, err := c.CreateRunner(t.Context(), "builds", CreateRunnerRequest{Ephemeral: true})
			return err
		}},
		{"list runners", "GET", "/runners", true, func(c *Client) error {
			_, err := c.ListRunnersPage(t.Context(), "builds", ListRunnersRequest{States: []string{RunnerStateIdle}, Limit: 10, AfterID: "cursor"})
			return err
		}},
		{"describe runner", "GET", "/runners/runner-1", true, func(c *Client) error { _, err := c.DescribeRunner(t.Context(), "builds", "runner-1"); return err }},
		{"delete runner", "DELETE", "/runners/runner-1", true, func(c *Client) error {
			_, err := c.DeleteRunner(t.Context(), "builds", "runner-1", []string{RunnerStateIdle})
			return err
		}},
		{"provider deleted", "POST", "/runners/runner-1:provider-deleted", true, func(c *Client) error {
			_, err := c.MarkRunnerProviderDeleted(t.Context(), "builds", "runner-1", ProviderDeletionRequest{FleetManagerID: "manager", Provider: "docker"})
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/organizations/acme" {
					if r.Header.Get("X-Organization-Id") != "acme" {
						t.Error("resolution must use the configured organization")
					}
					_, _ = w.Write([]byte(`{"organization":{"metadata":{"id":"` + organizationID + `","slug":"acme"}}}`))
					return
				}
				if r.Method != tc.method || r.URL.Path != base+tc.path {
					t.Errorf("request = %s %s", r.Method, r.URL.Path)
				}
				if r.Header.Get("Authorization") != "Bearer organization-token" || r.Header.Get("X-Organization-Id") != organizationID {
					t.Error("missing organization credentials")
				}
				if tc.runner {
					fleetID := r.URL.Query().Get("fleetId")
					if r.Method == "POST" {
						var body map[string]any
						if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
							t.Error(err)
						}
						fleetID, _ = body["fleetId"].(string)
					}
					if fleetID != "builds" {
						t.Errorf("runner fleet = %q", fleetID)
					}
					if tc.name == "list runners" && (r.URL.Query().Get("afterId") != "cursor" || r.URL.Query().Get("limit") != "10" || r.URL.Query().Get("states") != RunnerStateIdle) {
						t.Error("lost list query")
					}
					if tc.name == "delete runner" && r.URL.Query().Get("states") != RunnerStateIdle {
						t.Error("lost termination precondition")
					}
				}
				_, _ = w.Write([]byte(`{}`))
			}))
			defer server.Close()
			client, err := NewOrganization(t.Context(), server.URL, "organization-token", "acme", server.Client())
			if err != nil {
				t.Fatal(err)
			}
			if err := tc.call(client); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestOrganizationClientDoesNotFallBackToInstallation(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path != "/api/v1/organizations/acme" {
					t.Errorf("unexpected fallback: %s", r.URL.Path)
				}
				w.WriteHeader(status)
			}))
			defer server.Close()
			_, err := NewOrganization(t.Context(), server.URL, "token", "acme", server.Client())
			if !IsStatus(err, status) || calls != 1 {
				t.Fatalf("calls=%d, error=%v", calls, err)
			}
		})
	}
}

func TestOrganizationResolutionRejectsInvalidOrMismatchedIdentity(t *testing.T) {
	for _, id := range []string{"", "acme", "00000000-0000-0000-0000-000000000000", "26cdb689-0b81-4b91-a417-cc0aa11eaa72"} {
		t.Run(id, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"organization":{"metadata":{"id":"` + id + `"}}}`))
			}))
			defer server.Close()
			if _, err := NewOrganization(t.Context(), server.URL, "token", "acme", server.Client()); err == nil {
				t.Fatal("accepted an organization response without a valid UUID")
			}
		})
	}
}

func TestOrganizationUUIDDoesNotFallBackToMatchingSlug(t *testing.T) {
	const requestedID = "16cdb689-0b81-4b91-a417-cc0aa11eaa72"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/organizations/"+requestedID {
			t.Errorf("organization request = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"organization":{"metadata":{"id":"26cdb689-0b81-4b91-a417-cc0aa11eaa72","slug":"` + requestedID + `"}}}`))
	}))
	defer server.Close()

	client, err := NewOrganization(t.Context(), server.URL, "token", requestedID, server.Client())
	if err == nil || !strings.Contains(err.Error(), "does not match") || client != nil {
		t.Fatalf("expected organization ID mismatch, got client=%v, error=%v", client, err)
	}
}
