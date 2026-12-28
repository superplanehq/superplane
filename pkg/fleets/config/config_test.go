package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLoadAppliesAWSDefaultsAndRejectsMutableReleaseURL(t *testing.T) {
	body := `{
		"id":"fleet-manager",
		"superplaneUrl":"https://superplane.example",
		"installationAdminToken":"personal-token",
		"runnerReleaseBaseUrl":"https://downloads.example/runner/",
		"fleets":[{
			"id":"linux-amd64",
			"warmCapacity":1,
			"maxCapacity":2,
			"aws":{
				"region":"us-east-1",
				"ami":"ami-123",
				"architecture":"amd64",
				"taskEgress":{"destinations":["api.example:443"]},
				"subnetIds":["subnet-a"],
				"securityGroupIds":["sg-a"]
			}
		}]
	}`
	config, err := Load(writeConfig(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if config.Fleets[0].AWS.InstanceType != "t3.micro" ||
		config.Fleets[0].AWS.VolumeSizeGB != 30 {
		t.Fatalf("defaults were not applied: %#v", config.Fleets[0].AWS)
	}
	if config.Fleets[0].AWS.Region != "us-east-1" {
		t.Fatalf("AWS region = %q", config.Fleets[0].AWS.Region)
	}
	if !slices.Equal(config.Fleets[0].AWS.TaskEgress.Destinations, []string{"api.example:443"}) {
		t.Fatal("task egress policy was not loaded")
	}
	blocked := strings.Replace(body, "api.example:443", "169.254.169.254:80", 1)
	if _, err := Load(writeConfig(t, blocked)); err == nil || !strings.Contains(err.Error(), "aws.taskEgress") {
		t.Fatalf("expected metadata destination to fail validation: %v", err)
	}
	if config.Fleets[0].MaxCapacity != 2 {
		t.Fatalf("maximum capacity = %d", config.Fleets[0].MaxCapacity)
	}
	if config.RunnerReleaseBaseURL != "https://downloads.example/runner" {
		t.Fatalf("runner release base URL = %q", config.RunnerReleaseBaseURL)
	}

	mutable := strings.Replace(
		body,
		"https://downloads.example/runner/",
		"https://downloads.example/runner/latest/",
		1,
	)
	if _, err := Load(writeConfig(t, mutable)); err == nil {
		t.Fatal("expected mutable artifact URL to fail")
	}
}

func TestLoadRejectsUnknownFields(t *testing.T) {
	if _, err := Load(writeConfig(t, `{"unknown":true}`)); err == nil {
		t.Fatal("expected unknown field to fail")
	}
}

func TestLoadDaytonaFleetWithImageAndExplicitLifetime(t *testing.T) {
	body := `{
		"id": "manager",
		"superplaneUrl": "https://superplane.example",
		"installationAdminToken": "token",
		"fleets": [{
			"id": "sandbox",
			"provider": "daytona",
			"daytona": {
				"imageId": "img_runner",
				"architecture": "amd64",
				"region": "us-east",
				"lifetimeSeconds": 7200
			}
		}]
	}`
	config, err := Load(writeConfig(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if got := config.Fleets[0].Daytona; got != (Daytona{
		ImageID: "img_runner", Architecture: "amd64", Region: "us-east", LifetimeSeconds: 7200,
	}) {
		t.Fatalf("Daytona config = %+v", got)
	}

	noLifetime := strings.Replace(body, "7200", "0", 1)
	if _, err := Load(writeConfig(t, noLifetime)); err == nil || !strings.Contains(err.Error(), "daytona.lifetimeSeconds") {
		t.Fatalf("expected invalid Daytona lifetime, got %v", err)
	}
}

func TestLoadRejectsSnakeCaseFields(t *testing.T) {
	_, err := Load(writeConfig(t, `{"superplane_url":"https://superplane.example"}`))
	if err == nil || !strings.Contains(err.Error(), `unknown field "superplane_url"`) {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsRemovedTaskSpecificField(t *testing.T) {
	_, err := Load(writeConfig(t, `{"fleets":[{"taskSpecific":true}]}`))
	if err == nil || !strings.Contains(err.Error(), `unknown field "taskSpecific"`) {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadDefaultsToLongPolling(t *testing.T) {
	config, err := Load(writeConfig(t, validDockerConfig("")))
	if err != nil {
		t.Fatal(err)
	}
	if config.PollTimeout() != 30*time.Second {
		t.Fatalf("poll timeout = %s", config.PollTimeout())
	}
	if config.ReconciliationInterval() != 0 {
		t.Fatalf("reconciliation interval = %s", config.ReconciliationInterval())
	}
	if config.ErrorRetryInterval() != 15*time.Second {
		t.Fatalf("error retry interval = %s", config.ErrorRetryInterval())
	}
	if config.RequestTimeout() != 90*time.Second {
		t.Fatalf("request timeout = %s", config.RequestTimeout())
	}
}

func TestLoadAcceptsPeriodicReconciliation(t *testing.T) {
	config, err := Load(writeConfig(t, validDockerConfig(`
		"reconciliation":{
			"interval":"2s",
			"errorRetryInterval":"3s"
		},
		"http":{"requestTimeout":"4s"},`)))
	if err != nil {
		t.Fatal(err)
	}
	if config.PollTimeout() != 0 {
		t.Fatalf("poll timeout = %s", config.PollTimeout())
	}
	if config.ReconciliationInterval() != 2*time.Second {
		t.Fatalf("reconciliation interval = %s", config.ReconciliationInterval())
	}
	if config.ErrorRetryInterval() != 3*time.Second {
		t.Fatalf("error retry interval = %s", config.ErrorRetryInterval())
	}
	if config.RequestTimeout() != 4*time.Second {
		t.Fatalf("request timeout = %s", config.RequestTimeout())
	}
}

func TestLoadRejectsAmbiguousReconciliationStrategy(t *testing.T) {
	_, err := Load(writeConfig(t, validDockerConfig(`
		"reconciliation":{
			"pollTimeout":"20s",
			"interval":"2s"
		},`)))
	if err == nil || !strings.Contains(
		err.Error(),
		"reconciliation.pollTimeout and reconciliation.interval are mutually exclusive",
	) {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadRejectsRequestTimeoutNotLongerThanPollTimeout(t *testing.T) {
	_, err := Load(writeConfig(t, validDockerConfig(`
		"reconciliation":{"pollTimeout":"30s"},
		"http":{"requestTimeout":"30s"},`)))
	if err == nil || !strings.Contains(
		err.Error(),
		"http.requestTimeout must be longer than reconciliation.pollTimeout",
	) {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadFleetManagerIDAndAWSResourceTags(t *testing.T) {
	config, err := Load(writeConfig(t, `{
		"id":" fleet-manager-production ",
		"superplaneUrl":"https://superplane.example",
		"installationAdminToken":"personal-token",
		"runnerReleaseBaseUrl":"https://downloads.example/runner",
		"fleets":[{
			"id":"linux-amd64",
			"aws":{
				"region":"us-east-1",
				"ami":"ami-123",
				"architecture":"amd64",
				"subnetIds":["subnet-a"],
				"securityGroupIds":["sg-a"],
				"resourceTags":{
					"Environment":"production",
					"CostCenter":"runners"
				},
				"cloudWatch":{
					"logGroupName":" /superplane/runners "
				}
			}
		}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if config.ID != "fleet-manager-production" {
		t.Fatalf("Fleet Manager ID = %q", config.ID)
	}
	if config.Fleets[0].AWS.ResourceTags["Environment"] != "production" ||
		config.Fleets[0].AWS.ResourceTags["CostCenter"] != "runners" {
		t.Fatalf("resource tags = %#v", config.Fleets[0].AWS.ResourceTags)
	}
	if config.Fleets[0].AWS.CloudWatch.LogGroupName != "/superplane/runners" {
		t.Fatalf(
			"CloudWatch log group name = %q",
			config.Fleets[0].AWS.CloudWatch.LogGroupName,
		)
	}
}

func TestLoadAllowsAWSFleetsInDifferentRegions(t *testing.T) {
	config, err := Load(writeConfig(t, `{
		"id":"fleet-manager",
		"superplaneUrl":"https://superplane.example",
		"installationAdminToken":"personal-token",
		"runnerReleaseBaseUrl":"https://downloads.example/runner",
		"fleets":[
			{
				"id":"linux-amd64",
				"aws":{
					"region":"us-east-1",
					"ami":"ami-amd64",
					"architecture":"amd64",
					"subnetIds":["subnet-a"],
					"securityGroupIds":["sg-a"]
				}
			},
			{
				"id":"linux-arm64",
				"aws":{
					"region":"us-west-2",
					"ami":"ami-arm64",
					"architecture":"arm64",
					"subnetIds":["subnet-b"],
					"securityGroupIds":["sg-b"]
				}
			}
		]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if config.Fleets[0].AWS.Region != "us-east-1" ||
		config.Fleets[1].AWS.Region != "us-west-2" {
		t.Fatalf("AWS fleet regions = %#v", config.Fleets)
	}
}

func TestLoadRejectsMissingFleetManagerID(t *testing.T) {
	t.Setenv("INSTALLATION_ADMIN_TOKEN", "personal-token")
	_, err := Load(writeConfig(t, `{
		"superplaneUrl":"http://app:8000",
		"fleets":[{
			"id":"e1-large-amd64",
			"provider":"docker",
			"docker":{
				"image":"runner:dev",
				"architecture":"amd64"
			}
		}]
	}`))
	if err == nil || !strings.Contains(err.Error(), "id is required") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadYAML(t *testing.T) {
	body := `
id: fleet-manager
superplaneUrl: http://app:8000
installationAdminToken: personal-token
reconciliation:
  interval: 2s
  errorRetryInterval: 3s
http:
  requestTimeout: 4s
fleets:
  - id: e1-large-amd64
    provider: docker
    docker:
      image: runner:dev
      architecture: amd64
      runnerApiUrl: http://app:8000
      network: superplane_default
      init: true
      user: "0:0"
      entrypoint: ["/usr/bin/setpriv", "--reuid=node", "--regid=node", "--init-groups", "/usr/local/bin/runner"]
`

	for _, extension := range []string{".yml", ".yaml"} {
		t.Run(extension, func(t *testing.T) {
			config, err := Load(writeConfigWithExtension(t, body, extension))
			if err != nil {
				t.Fatal(err)
			}
			if config.Fleets[0].Provider != ProviderDocker {
				t.Fatalf("provider = %q", config.Fleets[0].Provider)
			}
			if config.Fleets[0].Docker.Image != "runner:dev" {
				t.Fatalf("image = %q", config.Fleets[0].Docker.Image)
			}
			docker := config.Fleets[0].Docker
			if !docker.Init || docker.User != "0:0" || !slices.Equal(docker.Entrypoint,
				[]string{"/usr/bin/setpriv", "--reuid=node", "--regid=node", "--init-groups", "/usr/local/bin/runner"}) {
				t.Fatalf("Docker process options = %#v", docker)
			}
			if config.ReconciliationInterval() != 2*time.Second {
				t.Fatalf(
					"reconciliation interval = %s",
					config.ReconciliationInterval(),
				)
			}
		})
	}
}

func TestLoadEnvironmentConfiguration(t *testing.T) {
	tests := map[string]string{
		"JSON": `{
			"id":"fleet-manager",
			"superplaneUrl":"http://app:8000",
			"fleets":[{
				"id":"e1-large-amd64",
				"provider":"docker",
				"docker":{
					"image":"runner:dev",
					"architecture":"amd64"
				}
			}]
		}`,
		"YAML": `
id: fleet-manager
superplaneUrl: http://app:8000
fleets:
  - id: e1-large-amd64
    provider: docker
    docker:
      image: runner:dev
      architecture: amd64
`,
	}

	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv("FLEET_MANAGER_CONFIG", body)
			t.Setenv("INSTALLATION_ADMIN_TOKEN", "personal-token")

			config, err := Load(filepath.Join(t.TempDir(), "missing.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			if config.InstallationAdminToken != "personal-token" {
				t.Fatalf(
					"installation admin token = %q",
					config.InstallationAdminToken,
				)
			}
			if config.Fleets[0].ID != "e1-large-amd64" {
				t.Fatalf("fleet ID = %q", config.Fleets[0].ID)
			}
		})
	}
}

func TestLoadEnvironmentConfigurationAppliesInstallationAdminTokenOverride(t *testing.T) {
	t.Setenv("FLEET_MANAGER_CONFIG", `{
		"id":"fleet-manager",
		"superplaneUrl":"http://app:8000",
		"installationAdminToken":"config-token",
		"fleets":[{
			"id":"e1-large-amd64",
			"provider":"docker",
			"docker":{
				"image":"runner:dev",
				"architecture":"amd64"
			}
		}]
	}`)
	t.Setenv("INSTALLATION_ADMIN_TOKEN", "environment-token")

	config, err := Load(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatal(err)
	}
	if config.InstallationAdminToken != "environment-token" {
		t.Fatalf(
			"installation admin token = %q",
			config.InstallationAdminToken,
		)
	}
}

func TestLoadEnvironmentConfigurationPrefersFleetManagerAPIToken(t *testing.T) {
	t.Setenv("FLEET_MANAGER_CONFIG", `{
		"id":"fleet-manager",
		"superplaneUrl":"http://app:8000",
		"fleets":[{
			"id":"e1-large-amd64",
			"provider":"docker",
			"docker":{"image":"runner:dev","architecture":"amd64"}
		}]
	}`)
	t.Setenv("INSTALLATION_ADMIN_TOKEN", "legacy-token")
	t.Setenv("FLEET_MANAGER_API_TOKEN", "fleet-manager-token")

	config, err := Load(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatal(err)
	}
	if config.InstallationAdminToken != "fleet-manager-token" {
		t.Fatalf("installation admin token = %q", config.InstallationAdminToken)
	}
}

func TestLoadRejectsWarmCapacityAboveMaximum(t *testing.T) {
	t.Setenv("INSTALLATION_ADMIN_TOKEN", "personal-token")
	_, err := Load(writeConfig(t, `{
		"id":"fleet-manager",
		"superplaneUrl":"http://app:8000",
		"fleets":[{
			"id":"e1-large-amd64",
			"provider":"docker",
			"warmCapacity":2,
			"maxCapacity":1,
			"docker":{
				"image":"runner:dev",
				"architecture":"amd64"
			}
		}]
	}`))
	if err == nil || !strings.Contains(
		err.Error(),
		"fleets[0].warmCapacity must not exceed maxCapacity",
	) {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadDockerProviderDoesNotRequireAWSConfiguration(t *testing.T) {
	t.Setenv("INSTALLATION_ADMIN_TOKEN", "personal-token")
	config, err := Load(writeConfig(t, `{
		"id":"fleet-manager",
		"superplaneUrl":"http://app:8000",
		"installationAdminToken":"",
		"fleets":[{
			"id":"e1-large-amd64",
			"provider":"docker",
			"docker":{
				"image":"runner:dev",
				"architecture":"amd64",
				"runnerApiUrl":"http://app:8000",
				"network":"superplane_default"
			}
		}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if config.InstallationAdminToken != "personal-token" {
		t.Fatalf(
			"installation admin token = %q",
			config.InstallationAdminToken,
		)
	}
	if config.Fleets[0].Provider != ProviderDocker {
		t.Fatalf("provider = %q", config.Fleets[0].Provider)
	}
}

func TestLoadAppliesAzureDefaultsAndRejectsMutableReleaseURL(t *testing.T) {
	body := `{
		"id":"fleet-manager",
		"superplaneUrl":"https://superplane.example",
		"installationAdminToken":"personal-token",
		"runnerReleaseBaseUrl":"https://downloads.example/runner/",
		"fleets":[{
			"id":"linux-amd64",
			"provider":"azure",
			"azure":{
				"subscriptionId":"00000000-0000-0000-0000-000000000000",
				"resourceGroup":"superplane-runners",
				"location":"eastus",
				"imageId":"/galleries/runners/images/superplane-runner-amd64/versions/1.0.0",
				"architecture":"amd64",
				"subnetId":"/subnets/runners",
				"networkSecurityGroupId":"/nsgs/runners",
				"identityId":"/identities/runner",
				"dataCollectionRuleId":"/subscriptions/sub/resourceGroups/logs/providers/Microsoft.Insights/dataCollectionRules/runners",
				"zones":["1","2"]
			}
		}]
	}`
	config, err := Load(writeConfig(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if config.Fleets[0].Azure.VMSize != defaultAzureVMSize ||
		config.Fleets[0].Azure.DiskSizeGB != defaultVolumeSizeGB || config.Fleets[0].Azure.DataCollectionRuleID == "" {
		t.Fatalf("defaults were not applied: %#v", config.Fleets[0].Azure)
	}
	if config.Fleets[0].Provider != ProviderAzure {
		t.Fatalf("provider = %q", config.Fleets[0].Provider)
	}
	mutable := strings.Replace(
		body,
		"https://downloads.example/runner/",
		"https://downloads.example/runner/latest/",
		1,
	)
	if _, err := Load(writeConfig(t, mutable)); err == nil {
		t.Fatal("expected mutable artifact URL to fail")
	}
}

func TestLoadRejectsARMAzureFleetWithoutVMSize(t *testing.T) {
	_, err := Load(writeConfig(t, `{
		"id":"fleet-manager",
		"superplaneUrl":"https://superplane.example",
		"installationAdminToken":"personal-token",
		"runnerReleaseBaseUrl":"https://downloads.example/runner",
		"fleets":[{
			"id":"linux-arm64",
			"provider":"azure",
			"azure":{
				"subscriptionId":"00000000-0000-0000-0000-000000000000",
				"resourceGroup":"superplane-runners",
				"location":"eastus",
				"imageId":"/galleries/runners/images/runner/versions/1.0.0",
				"architecture":"arm64",
				"subnetId":"/subnets/runners",
				"networkSecurityGroupId":"/nsgs/runners",
				"identityId":"/identities/runner",
				"zones":["1"]
			}
		}]
	}`))
	if err == nil || !strings.Contains(err.Error(), "azure.vmSize is required") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadAcceptsAzureFleetWithoutZones(t *testing.T) {
	config, err := Load(writeConfig(t, `{
		"id":"fleet-manager",
		"superplaneUrl":"https://superplane.example",
		"installationAdminToken":"personal-token",
		"runnerReleaseBaseUrl":"https://downloads.example/runner",
		"fleets":[{
			"id":"linux-amd64",
			"provider":"azure",
			"azure":{
				"subscriptionId":"00000000-0000-0000-0000-000000000000",
				"resourceGroup":"superplane-runners",
				"location":"westus",
				"imageId":"/galleries/runners/images/runner/versions/1.0.0",
				"architecture":"amd64",
				"subnetId":"/subnets/runners",
				"networkSecurityGroupId":"/nsgs/runners",
				"identityId":"/identities/runner"
			}
		}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(config.Fleets[0].Azure.Zones) != 0 {
		t.Fatalf("zones = %#v", config.Fleets[0].Azure.Zones)
	}
}

func TestExampleConfigsLoad(t *testing.T) {
	t.Setenv("FLEET_MANAGER_API_TOKEN", "example-token")
	for _, name := range []string{
		"config.example.json",
		"config.azure.example.json",
		"config.gcp.example.json",
		"config.organization.example.yaml",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(filepath.Join("..", name)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLoadAppliesGCPDefaultsAndRejectsMutableReleaseURL(t *testing.T) {
	body := `{
		"id":"gke",
		"superplaneUrl":"https://superplane.example",
		"installationAdminToken":"personal-token",
		"runnerReleaseBaseUrl":"https://downloads.example/runner/",
		"fleets":[
			{
				"id":"e1-large-amd64",
				"provider":"gcp",
				"gcp":{
					"projectId":"my-project",
					"cloudLogging":true,
					"serviceAccountEmail":"runner@my-project.iam.gserviceaccount.com",
					"zones":[" us-central1-a ",""],
					"image":"projects/my-project/global/images/family/superplane-runner-amd64",
					"architecture":"AMD64",
					"subnetwork":"projects/my-project/regions/us-central1/subnetworks/superplane-runners"
				}
			},
			{
				"id":"e1-large-arm64",
				"provider":"gcp",
				"gcp":{
					"projectId":"my-project",
					"zones":["us-central1-a"],
					"image":"projects/my-project/global/images/family/superplane-runner-arm64",
					"architecture":"arm64",
					"subnetwork":"projects/my-project/regions/us-central1/subnetworks/superplane-runners"
				}
			}
		]
	}`
	config, err := Load(writeConfig(t, body))
	if err != nil {
		t.Fatal(err)
	}

	amd64 := config.Fleets[0].GCP
	if amd64.MachineType != "e2-standard-4" ||
		amd64.DiskSizeGB != defaultVolumeSizeGB ||
		amd64.DiskType != "pd-balanced" ||
		amd64.Architecture != "amd64" || !amd64.CloudLogging {
		t.Fatalf("amd64 defaults were not applied: %#v", amd64)
	}
	if len(amd64.Zones) != 1 || amd64.Zones[0] != "us-central1-a" {
		t.Fatalf("zones = %#v", amd64.Zones)
	}
	if config.Fleets[1].GCP.MachineType != "t2a-standard-4" {
		t.Fatalf("arm64 machine type = %q", config.Fleets[1].GCP.MachineType)
	}

	mutable := strings.Replace(
		body,
		"https://downloads.example/runner/",
		"https://downloads.example/runner/latest/",
		1,
	)
	if _, err := Load(writeConfig(t, mutable)); err == nil {
		t.Fatal("expected mutable artifact URL to fail")
	}
}

func TestLoadRejectsInvalidGCPFleets(t *testing.T) {
	tests := map[string]struct {
		fleetManagerID string
		fleetID        string
		gcp            string
		expected       string
	}{
		"logging without identity": {
			fleetManagerID: "gke", fleetID: "e1-large-amd64",
			gcp:      `"projectId":"p","zones":["us-central1-a"],"image":"img","architecture":"amd64","subnetwork":"subnet","cloudLogging":true`,
			expected: "gcp.serviceAccountEmail is required",
		},
		"missing project": {
			fleetManagerID: "gke",
			fleetID:        "e1-large-amd64",
			gcp:            `"zones":["us-central1-a"],"image":"img","architecture":"amd64","subnetwork":"subnet"`,
			expected:       "fleets[0].gcp.projectId is required",
		},
		"missing zones": {
			fleetManagerID: "gke",
			fleetID:        "e1-large-amd64",
			gcp:            `"projectId":"p","image":"img","architecture":"amd64","subnetwork":"subnet"`,
			expected:       "fleets[0].gcp.zones must not be empty",
		},
		"missing image": {
			fleetManagerID: "gke",
			fleetID:        "e1-large-amd64",
			gcp:            `"projectId":"p","zones":["us-central1-a"],"architecture":"amd64","subnetwork":"subnet"`,
			expected:       "fleets[0].gcp.image is required",
		},
		"invalid architecture": {
			fleetManagerID: "gke",
			fleetID:        "e1-large-amd64",
			gcp:            `"projectId":"p","zones":["us-central1-a"],"image":"img","architecture":"x86","subnetwork":"subnet"`,
			expected:       "fleets[0].gcp.architecture must be amd64 or arm64",
		},
		"missing subnetwork": {
			fleetManagerID: "gke",
			fleetID:        "e1-large-amd64",
			gcp:            `"projectId":"p","zones":["us-central1-a"],"image":"img","architecture":"amd64"`,
			expected:       "fleets[0].gcp.subnetwork is required",
		},
		"fleet ID is not a label value": {
			fleetManagerID: "gke",
			fleetID:        "E1.Large",
			gcp:            `"projectId":"p","zones":["us-central1-a"],"image":"img","architecture":"amd64","subnetwork":"subnet"`,
			expected:       "fleets[0].id must be a valid GCP label value",
		},
		"fleet manager ID is not a label value": {
			fleetManagerID: "GKE Production",
			fleetID:        "e1-large-amd64",
			gcp:            `"projectId":"p","zones":["us-central1-a"],"image":"img","architecture":"amd64","subnetwork":"subnet"`,
			expected:       "id must be a valid GCP label value when a GCP fleet is configured",
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Load(writeConfig(t, `{
				"id":"`+test.fleetManagerID+`",
				"superplaneUrl":"https://superplane.example",
				"installationAdminToken":"personal-token",
				"runnerReleaseBaseUrl":"https://downloads.example/runner",
				"fleets":[{
					"id":"`+test.fleetID+`",
					"provider":"gcp",
					"gcp":{`+test.gcp+`}
				}]
			}`))
			if err == nil || !strings.Contains(err.Error(), test.expected) {
				t.Fatalf("error = %v, expected %q", err, test.expected)
			}
		})
	}
}

func validDockerConfig(extra string) string {
	return `{
		"id":"fleet-manager",
		"superplaneUrl":"http://app:8000",
		"installationAdminToken":"personal-token",
		` + extra + `
		"fleets":[{
			"id":"e1-large-amd64",
			"provider":"docker",
			"docker":{
				"image":"runner:dev",
				"architecture":"amd64"
			}
		}]
	}`
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	return writeConfigWithExtension(t, body, ".json")
}

func writeConfigWithExtension(t *testing.T, body, extension string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fleet-manager"+extension)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadOrganizationScope(t *testing.T) {
	for _, organization := range []string{"", "acme", "16cdb689-0b81-4b91-a417-cc0aa11eaa72"} {
		t.Run(organization, func(t *testing.T) {
			config, err := Load(writeConfig(t, validDockerConfig(`"organization":"  `+organization+`  ",`)))
			if err != nil {
				t.Fatal(err)
			}
			if config.Organization != organization {
				t.Fatalf("organization = %q", config.Organization)
			}
		})
	}
	if _, err := Load(writeConfig(t, validDockerConfig(`"organizationId":"16cdb689-0b81-4b91-a417-cc0aa11eaa72",`))); err == nil {
		t.Fatal("old organizationId field must be rejected")
	}
}

func TestResourceOwnershipUsesResolvedOrganization(t *testing.T) {
	config := &Config{ID: "manager", Organization: "acme"}
	const organizationID = "16cdb689-0b81-4b91-a417-cc0aa11eaa72"
	owner := config.ResourceOwnerID(organizationID)
	if owner == config.ID || len(owner) > 63 || !gcpLabelValuePattern.MatchString(owner) {
		t.Fatalf("invalid owner %q", owner)
	}
	config.Organization = organizationID
	if config.ResourceOwnerID(organizationID) != owner {
		t.Fatal("slug and UUID must keep the same ownership")
	}
	if config.ResourceOwnerID("") != config.ID {
		t.Fatal("installation ownership changed")
	}
	if config.ResourceOwnerID("26cdb689-0b81-4b91-a417-cc0aa11eaa72") == owner {
		t.Fatal("organization ownership collided")
	}
	config.ID = "another-manager"
	if config.ResourceOwnerID(organizationID) == owner {
		t.Fatal("manager ownership collided")
	}
}
