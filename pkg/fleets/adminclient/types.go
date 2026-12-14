package adminclient

import "time"

const (
	RunnerStatePending    = "pending"
	RunnerStateIdle       = "idle"
	RunnerStateBusy       = "busy"
	RunnerStateTerminated = "terminated"
)

type FleetSpec struct {
	OperatingSystem string   `json:"operatingSystem"`
	Architecture    string   `json:"architecture"`
	CPUMillicores   int32    `json:"cpuMillicores"`
	MemoryMB        int32    `json:"memoryMb"`
	DiskGB          int32    `json:"diskGb"`
	Capabilities    []string `json:"capabilities"`
}

type Fleet struct {
	ID            string    `json:"id"`
	Enabled       bool      `json:"enabled"`
	Spec          FleetSpec `json:"spec"`
	RunnerVersion string    `json:"runnerVersion"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

type Runner struct {
	ID                string            `json:"id"`
	FleetID           string            `json:"fleetId"`
	State             string            `json:"state"`
	RunnerVersion     string            `json:"runnerVersion"`
	RegisteredAt      *time.Time        `json:"registeredAt,omitempty"`
	LastSeenAt        *time.Time        `json:"lastSeenAt,omitempty"`
	TerminationReason *string           `json:"terminationReason,omitempty"`
	CreatedAt         time.Time         `json:"createdAt"`
	UpdatedAt         time.Time         `json:"updatedAt"`
	TerminatedAt      *time.Time        `json:"terminatedAt,omitempty"`
	ProviderDeletedAt *time.Time        `json:"providerDeletedAt,omitempty"`
	Ephemeral         bool              `json:"ephemeral"`
	Tags              map[string]string `json:"tags"`
}

type ListRunnersRequest struct {
	States  []string
	Limit   int
	AfterID string
}

type RunnerListPage struct {
	Runners     []Runner `json:"runners"`
	HasNextPage bool     `json:"hasNextPage"`
}

type Capacity struct {
	RunnableTasks     int64  `json:"runnableTasks,string"`
	PendingRunners    int64  `json:"pendingRunners,string"`
	IdleRunners       int64  `json:"idleRunners,string"`
	BusyRunners       int64  `json:"busyRunners,string"`
	TerminatedRunners int64  `json:"terminatedRunners,string"`
	Generation        string `json:"generation"`
}

type CreateRunnerRequest struct {
	FleetID        string `json:"fleetId,omitempty"`
	IdempotencyKey string `json:"idempotencyKey,omitempty"`
	Ephemeral      bool   `json:"ephemeral"`
	FleetManagerID string `json:"fleetManagerId,omitempty"`
	Provider       string `json:"provider,omitempty"`
}

type ProviderDeletionRequest struct {
	FleetID        string `json:"fleetId,omitempty"`
	FleetManagerID string `json:"fleetManagerId"`
	Provider       string `json:"provider"`
}

type CreateRunnerResponse struct {
	Runner                Runner    `json:"runner"`
	RegistrationToken     string    `json:"registrationToken"`
	RegistrationExpiresAt time.Time `json:"registrationExpiresAt"`
	RunnerAPIURL          string    `json:"runnerApiUrl"`
	DisplayName           string    `json:"displayName"`
}

type CreateFleetRequest struct {
	FleetID       string    `json:"fleetId"`
	RunnerVersion string    `json:"runnerVersion"`
	Spec          FleetSpec `json:"spec"`
}

type UpdateFleetRequest struct {
	RunnerVersion string    `json:"runnerVersion"`
	Spec          FleetSpec `json:"spec"`
}
