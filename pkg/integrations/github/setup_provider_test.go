package github

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/licensing"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support/contexts"
	"github.com/superplanehq/superplane/test/support/logger"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"
)

type manifestSetupTestHTTP struct {
	core.HTTPContext
	db *gorm.DB
}

func (h manifestSetupTestHTTP) DB() *gorm.DB { return h.db }

func manifestSetupTestIntegration(t *testing.T) uuid.UUID {
	t.Helper()
	org, err := models.CreateOrganization(uuid.NewString(), "")
	require.NoError(t, err)
	id := uuid.New()
	_, err = models.CreateIntegration(id, org.ID, "github", "manifest", nil)
	require.NoError(t, err)
	return id
}

func Test__GitHub__SetupProvider__FirstStep(t *testing.T) {
	g := &SetupProvider{}

	t.Run("shows the GitHub Enterprise license requirement when the license is missing", func(t *testing.T) {
		t.Cleanup(withGitHubEnterpriseForTest(communityGitHubEnterprise()))
		step := g.FirstStep(core.SetupStepContext{
			OrganizationID: "11111111-1111-1111-1111-111111111111",
		})
		require.Equal(t, common.PropertyGitHubLocation, step.Inputs[0].Name)
		assert.Equal(t, common.GitHubLocationDotCom, step.Inputs[0].Default)
		options := step.Inputs[0].TypeOptions.Select.Options
		require.Len(t, options, 2)
		assert.Equal(t, common.GitHubLocationEnterpriseCloud, options[1].Value)
		assert.False(t, options[0].Disabled)
		assert.True(t, options[1].Disabled)
		assert.Equal(t, "This option needs a SuperPlane Enterprise license.", options[1].Description)
	})

	t.Run("shows the GitHub Enterprise host for a licensed connection without an experimental flag", func(t *testing.T) {
		withLicensedGitHubEnterprise(t)
		step := g.FirstStep(core.SetupStepContext{
			OrganizationID: "11111111-1111-1111-1111-111111111111",
		})
		require.GreaterOrEqual(t, len(step.Inputs), 2)
		assert.Equal(t, common.PropertyGitHubLocation, step.Inputs[0].Name)
		assert.Equal(t, common.GitHubLocationDotCom, step.Inputs[0].Default)
		assert.Equal(t, common.PropertyHost, step.Inputs[1].Name)
		assert.False(t, step.Inputs[0].TypeOptions.Select.Options[1].Disabled)
	})

	t.Run("keeps GitHub Enterprise host fields when the integration already uses a GHE host", func(t *testing.T) {
		t.Cleanup(withGitHubEnterpriseForTest(communityGitHubEnterprise()))
		step := g.FirstStep(core.SetupStepContext{
			OrganizationID: "11111111-1111-1111-1111-111111111111",
			Configuration:  map[string]any{"host": "acme.ghe.com"},
		})
		require.GreaterOrEqual(t, len(step.Inputs), 2)
		assert.Equal(t, common.PropertyGitHubLocation, step.Inputs[0].Name)
		assert.Equal(t, common.GitHubLocationEnterpriseCloud, step.Inputs[0].Default)
		assert.Equal(t, common.PropertyHost, step.Inputs[1].Name)
		assert.Equal(t, "acme.ghe.com", step.Inputs[1].Default)
		assert.Equal(t, common.OwnerTypeOrganization, step.Inputs[2].Default)
	})
}

func Test__GitHub__SetupProvider__OnCapabilityUpdate(t *testing.T) {
	g := &SetupProvider{}
	log := logger.DiscardLogger()

	t.Run("returns nil when there are no changes", func(t *testing.T) {
		step, err := g.OnCapabilityUpdate(core.CapabilityUpdateContext{
			Logger:       log,
			Changes:      nil,
			Capabilities: &contexts.CapabilityContext{},
		})
		require.NoError(t, err)
		require.Nil(t, step)
	})

	t.Run("returns error when requested capabilities list is empty", func(t *testing.T) {
		_, err := g.OnCapabilityUpdate(core.CapabilityUpdateContext{
			Logger: log,
			Changes: map[core.IntegrationCapabilityState][]string{
				core.IntegrationCapabilityStateEnabled: {"github.getIssue"},
			},
			Capabilities: &contexts.CapabilityContext{},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no requested capabilities")
	})

	t.Run("returns error when authentication method property is missing", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		_, err := g.OnCapabilityUpdate(core.CapabilityUpdateContext{
			Logger: log,
			Changes: map[core.IntegrationCapabilityState][]string{
				core.IntegrationCapabilityStateRequested: {"github.runWorkflow"},
			},
			Properties:   intCtx.Properties(),
			Capabilities: &contexts.CapabilityContext{},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "authentication method")
	})

	t.Run("returns error for invalid authentication method", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		require.NoError(t, intCtx.Properties().Create(core.IntegrationPropertyDefinition{
			Name:  common.PropertyAuthMethod,
			Value: "not-a-real-method",
		}))

		_, err := g.OnCapabilityUpdate(core.CapabilityUpdateContext{
			Logger: log,
			Changes: map[core.IntegrationCapabilityState][]string{
				core.IntegrationCapabilityStateRequested: {"github.runWorkflow"},
			},
			Properties:   intCtx.Properties(),
			Capabilities: &contexts.CapabilityContext{},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid authentication method")
	})

	t.Run("enables capabilities when no new permissions are required", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		require.NoError(t, intCtx.Properties().Create(core.IntegrationPropertyDefinition{
			Name:  common.PropertyAuthMethod,
			Value: common.AuthMethodPAT,
		}))

		capCtx := &contexts.CapabilityContext{
			EnabledCapabilities: []string{"github.getIssue"},
		}

		step, err := g.OnCapabilityUpdate(core.CapabilityUpdateContext{
			Logger: log,
			Changes: map[core.IntegrationCapabilityState][]string{
				core.IntegrationCapabilityStateRequested: {"github.onIssue"},
			},
			Properties:   intCtx.Properties(),
			Capabilities: capCtx,
		})
		require.NoError(t, err)
		require.Nil(t, step)
		assert.Contains(t, capCtx.EnabledCapabilities, "github.getIssue")
		assert.Contains(t, capCtx.EnabledCapabilities, "github.onIssue")
	})

	t.Run("PAT requests permission update step when new permissions are needed", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		require.NoError(t, intCtx.Properties().Create(core.IntegrationPropertyDefinition{
			Name:  common.PropertyAuthMethod,
			Value: common.AuthMethodPAT,
		}))
		require.NoError(t, intCtx.Properties().Create(core.IntegrationPropertyDefinition{
			Name:  common.PropertyOwner,
			Value: "acme-corp",
		}))

		capCtx := &contexts.CapabilityContext{}

		step, err := g.OnCapabilityUpdate(core.CapabilityUpdateContext{
			Logger: log,
			Changes: map[core.IntegrationCapabilityState][]string{
				core.IntegrationCapabilityStateRequested: {"github.runWorkflow"},
			},
			Properties:   intCtx.Properties(),
			Capabilities: capCtx,
		})
		require.NoError(t, err)
		require.NotNil(t, step)
		assert.Equal(t, SetupStepUpdatePATPermissions, step.Name)
		assert.Equal(t, core.SetupStepTypeInputs, step.Type)
		assert.Contains(t, step.Instructions, "acme-corp")
		assert.Contains(t, capCtx.RequestedCapabilties, "github.runWorkflow")
	})

	t.Run("GitHub App requests permission update step when new permissions are needed", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		require.NoError(t, intCtx.Properties().CreateMany([]core.IntegrationPropertyDefinition{
			{Name: common.PropertyAuthMethod, Value: common.AuthMethodApp},
			{Name: common.PropertyOwner, Value: "acme-corp"},
			{Name: common.PropertyOwnerType, Value: common.OwnerTypeUser},
			{Name: common.PropertyAppSlug, Value: "superplane-dev"},
		}))

		capCtx := &contexts.CapabilityContext{}

		step, err := g.OnCapabilityUpdate(core.CapabilityUpdateContext{
			Logger: log,
			Changes: map[core.IntegrationCapabilityState][]string{
				core.IntegrationCapabilityStateRequested: {"github.runWorkflow"},
			},
			Properties:   intCtx.Properties(),
			Capabilities: capCtx,
		})
		require.NoError(t, err)
		require.NotNil(t, step)
		assert.Equal(t, SetupStepUpdateAppPermissions, step.Name)
		assert.Contains(t, step.Instructions, "superplane-dev")
		assert.Contains(t, step.Instructions, "settings/apps/superplane-dev/permissions")
		assert.Contains(t, capCtx.RequestedCapabilties, "github.runWorkflow")
	})
}

func Test__GitHub__SetupProvider__OnPropertyUpdate(t *testing.T) {
	g := &SetupProvider{}
	_, err := g.OnPropertyUpdate(core.PropertyUpdateContext{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no property updates are supported")
}

func Test__GitHub__SetupProvider__OnSecretUpdate(t *testing.T) {
	g := &SetupProvider{}
	log := logger.DiscardLogger()
	intCtx := &contexts.IntegrationContext{}

	t.Run("unknown secret", func(t *testing.T) {
		_, err := g.OnSecretUpdate(core.SecretUpdateContext{
			Logger:     log,
			SecretName: "other",
			Value:      "x",
			Properties: intCtx.Properties(),
			Secrets:    intCtx.Secrets(),
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown secret")
	})

	t.Run("PAT value is required", func(t *testing.T) {
		_, err := g.OnSecretUpdate(core.SecretUpdateContext{
			Logger:     log,
			SecretName: common.SecretPAT,
			Value:      "   ",
			Properties: intCtx.Properties(),
			Secrets:    intCtx.Secrets(),
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "value is required")
	})
}

func Test__GitHub__SetupProvider__OnStepSubmit(t *testing.T) {
	g := &SetupProvider{}
	log := logger.DiscardLogger()

	t.Run("unknown step", func(t *testing.T) {
		_, err := g.OnStepSubmit(core.SetupStepContext{
			Step:   core.StepInfo{Name: "nope"},
			Logger: log,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown step")
	})

	t.Run("selectOwner validation", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		_, err := g.OnStepSubmit(core.SetupStepContext{
			Step:       core.StepInfo{Name: SetupStepSelectOwner, Inputs: "not-a-map"},
			Logger:     log,
			Properties: intCtx.Properties(),
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid input")

		_, err = g.OnStepSubmit(core.SetupStepContext{
			Step: core.StepInfo{Name: SetupStepSelectOwner, Inputs: map[string]any{
				common.PropertyOwnerType: 1,
				common.PropertyOwner:     "x",
			}},
			Logger:     log,
			Properties: intCtx.Properties(),
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid owner type")

		_, err = g.OnStepSubmit(core.SetupStepContext{
			Step: core.StepInfo{Name: SetupStepSelectOwner, Inputs: map[string]any{
				common.PropertyOwnerType: common.OwnerTypeUser,
				common.PropertyOwner:     "",
			}},
			Logger:     log,
			Properties: intCtx.Properties(),
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "owner is required")
	})

	t.Run("selectOwner success moves to capability selection", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		next, err := g.OnStepSubmit(core.SetupStepContext{
			Step: core.StepInfo{Name: SetupStepSelectOwner, Inputs: map[string]any{
				common.PropertyOwnerType: common.OwnerTypeUser,
				common.PropertyOwner:     "superplanehq",
			}},
			Logger:     log,
			Properties: intCtx.Properties(),
		})
		require.NoError(t, err)
		require.NotNil(t, next)
		assert.Equal(t, SetupStepCapabilitySelection, next.Name)
		assert.Equal(t, core.SetupStepTypeCapabilitySelection, next.Type)

		ownerType, err := intCtx.Properties().GetString(common.PropertyOwnerType)
		require.NoError(t, err)
		assert.Equal(t, common.OwnerTypeUser, ownerType)
		owner, err := intCtx.Properties().GetString(common.PropertyOwner)
		require.NoError(t, err)
		assert.Equal(t, "superplanehq", owner)
		host, err := intCtx.Properties().GetString(common.PropertyHost)
		require.NoError(t, err)
		assert.Equal(t, "", host)
	})

	t.Run("selectOwner rejects an unlicensed GitHub Enterprise host", func(t *testing.T) {
		t.Cleanup(withGitHubEnterpriseForTest(communityGitHubEnterprise()))
		intCtx := &contexts.IntegrationContext{}
		_, err := g.OnStepSubmit(core.SetupStepContext{
			Step: core.StepInfo{Name: SetupStepSelectOwner, Inputs: map[string]any{
				common.PropertyOwnerType: common.OwnerTypeOrganization,
				common.PropertyOwner:     "acme",
				common.PropertyHost:      "acme.ghe.com",
			}},
			Logger:         log,
			OrganizationID: "11111111-1111-1111-1111-111111111111",
			Properties:     intCtx.Properties(),
		})
		require.Error(t, err)
		assert.Equal(t, licensing.ErrNotLicensed.Error(), grpcerrors.StatusMessage(err))
		assert.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	})

	t.Run("selectOwner accepts licensed GitHub Enterprise Cloud without an experimental flag", func(t *testing.T) {
		withLicensedGitHubEnterprise(t)
		intCtx := &contexts.IntegrationContext{}
		httpCtx := &contexts.HTTPContext{Responses: []*http.Response{
			{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))},
		}}
		next, err := g.OnStepSubmit(core.SetupStepContext{
			Step: core.StepInfo{Name: SetupStepSelectOwner, Inputs: map[string]any{
				common.PropertyGitHubLocation: common.GitHubLocationEnterpriseCloud,
				common.PropertyOwnerType:      common.OwnerTypeOrganization,
				common.PropertyOwner:          "acme",
				common.PropertyHost:           "acme.ghe.com",
			}},
			Logger:         log,
			OrganizationID: "11111111-1111-1111-1111-111111111111",
			HTTP:           httpCtx,
			Properties:     intCtx.Properties(),
		})
		require.NoError(t, err)
		require.NotNil(t, next)
		host, err := intCtx.Properties().GetString(common.PropertyHost)
		require.NoError(t, err)
		assert.Equal(t, "acme.ghe.com", host)
		ownerType, err := intCtx.Properties().GetString(common.PropertyOwnerType)
		require.NoError(t, err)
		assert.Equal(t, common.OwnerTypeOrganization, ownerType)
	})

	t.Run("factory onboarding requests factory capabilities and opens the GitHub App", func(t *testing.T) {
		withLicensedGitHubEnterprise(t)
		intCtx := &contexts.IntegrationContext{}
		capCtx := &contexts.CapabilityContext{}
		httpCtx := &contexts.HTTPContext{Responses: []*http.Response{
			{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))},
		}}
		next, err := g.OnStepSubmit(core.SetupStepContext{
			Step: core.StepInfo{Name: SetupStepSelectOwner, Inputs: map[string]any{
				common.PropertyGitHubLocation: common.GitHubLocationEnterpriseCloud,
				common.PropertyOwnerType:      common.OwnerTypeOrganization,
				common.PropertyOwner:          "acme",
				common.PropertyHost:           "acme.ghe.com",
			}},
			Logger:           log,
			OrganizationID:   "11111111-1111-1111-1111-111111111111",
			HTTP:             manifestSetupTestHTTP{HTTPContext: httpCtx, db: database.DB(t.Context())},
			Properties:       intCtx.Properties(),
			Capabilities:     capCtx,
			Configuration:    map[string]any{"factoryOnboarding": true},
			IntegrationID:    manifestSetupTestIntegration(t),
			BrowserAccountID: uuid.New(),
			BaseURL:          "https://app.superplane.test",
			WebhooksBaseURL:  "https://hooks.superplane.test",
		})
		require.NoError(t, err)
		require.NotNil(t, next)
		assert.Equal(t, SetupStepCreateApp, next.Name)
		assert.Contains(t, capCtx.RequestedCapabilties, "github.getIssue")
		assert.Contains(t, capCtx.RequestedCapabilties, "github.createPullRequest")
		assert.Contains(t, capCtx.RequestedCapabilties, "github.listCheckRunsForRef")
		assert.Contains(t, capCtx.RequestedCapabilties, "github.getCombinedCommitStatus")
		assert.Contains(t, capCtx.RequestedCapabilties, "github.onDependabotAlert")
		require.NotNil(t, next.RedirectPrompt)
		assert.Equal(t, "https://acme.ghe.com/organizations/acme/settings/apps/new", next.RedirectPrompt.URL)
	})

	t.Run("factory onboarding selectOwner can be submitted again after revert", func(t *testing.T) {
		withLicensedGitHubEnterprise(t)
		intCtx := &contexts.IntegrationContext{}
		capCtx := &contexts.CapabilityContext{}
		httpCtx := &contexts.HTTPContext{Responses: []*http.Response{
			{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))},
			{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{}`))},
		}}
		submit := func() (*core.SetupStep, error) {
			return g.OnStepSubmit(core.SetupStepContext{
				Step: core.StepInfo{Name: SetupStepSelectOwner, Inputs: map[string]any{
					common.PropertyGitHubLocation: common.GitHubLocationEnterpriseCloud,
					common.PropertyOwnerType:      common.OwnerTypeOrganization,
					common.PropertyOwner:          "acme",
					common.PropertyHost:           "acme.ghe.com",
				}},
				Logger:           log,
				OrganizationID:   "11111111-1111-1111-1111-111111111111",
				HTTP:             manifestSetupTestHTTP{HTTPContext: httpCtx, db: database.DB(t.Context())},
				Properties:       intCtx.Properties(),
				Capabilities:     capCtx,
				Configuration:    map[string]any{"factoryOnboarding": true},
				IntegrationID:    manifestSetupTestIntegration(t),
				BrowserAccountID: uuid.New(),
				BaseURL:          "https://app.superplane.test",
				WebhooksBaseURL:  "https://hooks.superplane.test",
			})
		}
		first, err := submit()
		require.NoError(t, err)
		require.Equal(t, SetupStepCreateApp, first.Name)
		require.NoError(t, g.OnStepRevert(core.SetupStepContext{
			Step:       core.StepInfo{Name: SetupStepSelectOwner},
			Logger:     log,
			Properties: intCtx.Properties(),
		}))
		next, err := submit()
		require.NoError(t, err)
		require.NotNil(t, next)
		assert.Equal(t, SetupStepCreateApp, next.Name)
	})

	t.Run("selectOwner rejects a user account on GitHub Enterprise Cloud", func(t *testing.T) {
		withLicensedGitHubEnterprise(t)
		intCtx := &contexts.IntegrationContext{}
		_, err := g.OnStepSubmit(core.SetupStepContext{
			Step: core.StepInfo{Name: SetupStepSelectOwner, Inputs: map[string]any{
				common.PropertyGitHubLocation: common.GitHubLocationEnterpriseCloud,
				common.PropertyOwnerType:      common.OwnerTypeUser,
				common.PropertyOwner:          "octocat",
				common.PropertyHost:           "acme.ghe.com",
			}},
			Logger:         log,
			OrganizationID: "11111111-1111-1111-1111-111111111111",
			HTTP:           &contexts.HTTPContext{},
			Properties:     intCtx.Properties(),
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "organization owner")
	})

	t.Run("capabilitySelection leads to auth method step", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		require.NoError(t, intCtx.Properties().Create(core.IntegrationPropertyDefinition{
			Name:  common.PropertyOwnerType,
			Value: common.OwnerTypeUser,
		}))
		capCtx := &contexts.CapabilityContext{}

		next, err := g.OnStepSubmit(core.SetupStepContext{
			Step: core.StepInfo{
				Name:         SetupStepCapabilitySelection,
				Capabilities: []string{"github.getIssue"},
			},
			Logger:       log,
			Properties:   intCtx.Properties(),
			Capabilities: capCtx,
		})
		require.NoError(t, err)
		require.NotNil(t, next)
		assert.Equal(t, SetupStepSelectAuthMethod, next.Name)
		assert.Contains(t, capCtx.RequestedCapabilties, "github.getIssue")
	})

	t.Run("selectAuthMethod validation", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		_, err := g.OnStepSubmit(core.SetupStepContext{
			Step:       core.StepInfo{Name: SetupStepSelectAuthMethod, Inputs: 42},
			Logger:     log,
			Properties: intCtx.Properties(),
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid input")

		_, err = g.OnStepSubmit(core.SetupStepContext{
			Step: core.StepInfo{Name: SetupStepSelectAuthMethod, Inputs: map[string]any{
				common.PropertyAuthMethod: "nope",
			}},
			Logger:     log,
			Properties: intCtx.Properties(),
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid authentication method")
	})

	t.Run("selectAuthMethod PAT produces enter PAT step", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		require.NoError(t, intCtx.Properties().Create(core.IntegrationPropertyDefinition{
			Name:  common.PropertyOwner,
			Value: "my-org",
		}))
		capCtx := &contexts.CapabilityContext{
			RequestedCapabilties: []string{"github.getRepositoryPermission"},
		}

		next, err := g.OnStepSubmit(core.SetupStepContext{
			Step: core.StepInfo{Name: SetupStepSelectAuthMethod, Inputs: map[string]any{
				common.PropertyAuthMethod: common.AuthMethodPAT,
			}},
			Logger:       log,
			Properties:   intCtx.Properties(),
			Capabilities: capCtx,
		})
		require.NoError(t, err)
		require.NotNil(t, next)
		assert.Equal(t, SetupStepEnterPAT, next.Name)
		authMethod, err := intCtx.Properties().GetString(common.PropertyAuthMethod)
		require.NoError(t, err)
		assert.Equal(t, common.AuthMethodPAT, authMethod)
		assert.Contains(t, next.Instructions, "my-org")
	})

	t.Run("selectAuthMethod GitHub App produces redirect step for user owner", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		require.NoError(t, intCtx.Properties().Create(core.IntegrationPropertyDefinition{
			Name:  common.PropertyOwnerType,
			Value: common.OwnerTypeUser,
		}))
		require.NoError(t, intCtx.Properties().Create(core.IntegrationPropertyDefinition{
			Name:  common.PropertyOwner,
			Value: "devuser",
		}))
		capCtx := &contexts.CapabilityContext{
			RequestedCapabilties: []string{"github.getRepositoryPermission"},
		}
		integrationID := manifestSetupTestIntegration(t)

		next, err := g.OnStepSubmit(core.SetupStepContext{
			Step: core.StepInfo{Name: SetupStepSelectAuthMethod, Inputs: map[string]any{
				common.PropertyAuthMethod: common.AuthMethodApp,
			}},
			Logger:           log,
			Properties:       intCtx.Properties(),
			Capabilities:     capCtx,
			IntegrationID:    integrationID,
			BrowserAccountID: uuid.New(),
			HTTP:             manifestSetupTestHTTP{db: database.DB(t.Context())},
			BaseURL:          "https://app.superplane.test",
			WebhooksBaseURL:  "https://hooks.superplane.test",
		})
		require.NoError(t, err)
		require.NotNil(t, next)
		assert.Equal(t, SetupStepCreateApp, next.Name)
		assert.Equal(t, core.SetupStepTypeRedirectPrompt, next.Type)
		require.NotNil(t, next.RedirectPrompt)
		assert.Equal(t, "POST", next.RedirectPrompt.Method)
		assert.Equal(t, "https://github.com/settings/apps/new", next.RedirectPrompt.URL)
		assert.Contains(t, next.RedirectPrompt.FormData["manifest"], "SuperPlane")
		assert.Contains(t, next.RedirectPrompt.FormData["manifest"], integrationID.String())
		assert.NotEmpty(t, next.RedirectPrompt.FormData["state"])
		_, err = intCtx.Properties().GetString(common.PropertyAppState)
		require.Error(t, err)
	})

	t.Run("selectAuthMethod GitHub App uses organization app URL when owner type is org", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		require.NoError(t, intCtx.Properties().Create(core.IntegrationPropertyDefinition{
			Name:  common.PropertyOwnerType,
			Value: common.OwnerTypeOrganization,
		}))
		require.NoError(t, intCtx.Properties().Create(core.IntegrationPropertyDefinition{
			Name:  common.PropertyOwner,
			Value: "bigcorp",
		}))
		capCtx := &contexts.CapabilityContext{
			RequestedCapabilties: []string{"github.getRepositoryPermission"},
		}

		next, err := g.OnStepSubmit(core.SetupStepContext{
			Step: core.StepInfo{Name: SetupStepSelectAuthMethod, Inputs: map[string]any{
				common.PropertyAuthMethod: common.AuthMethodApp,
			}},
			Logger:           log,
			Properties:       intCtx.Properties(),
			Capabilities:     capCtx,
			IntegrationID:    manifestSetupTestIntegration(t),
			BrowserAccountID: uuid.New(),
			HTTP:             manifestSetupTestHTTP{db: database.DB(t.Context())},
			BaseURL:          "https://app.superplane.test",
			WebhooksBaseURL:  "https://hooks.superplane.test",
		})
		require.NoError(t, err)
		require.NotNil(t, next.RedirectPrompt)
		assert.Equal(t, "https://github.com/organizations/bigcorp/settings/apps/new", next.RedirectPrompt.URL)
	})

	t.Run("enterPAT validation", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}

		_, err := g.OnStepSubmit(core.SetupStepContext{
			Step:         core.StepInfo{Name: SetupStepEnterPAT, Inputs: "not-map"},
			Logger:       log,
			Properties:   intCtx.Properties(),
			Secrets:      intCtx.Secrets(),
			Capabilities: &contexts.CapabilityContext{},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid input")

		_, err = g.OnStepSubmit(core.SetupStepContext{
			Step:         core.StepInfo{Name: SetupStepEnterPAT, Inputs: map[string]any{common.SecretPAT: ""}},
			Logger:       log,
			Properties:   intCtx.Properties(),
			Secrets:      intCtx.Secrets(),
			Capabilities: &contexts.CapabilityContext{},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "personal access token is required")
	})

	t.Run("enterPAT lists org repos through setup HTTP on Enterprise host", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		require.NoError(t, intCtx.Properties().CreateMany([]core.IntegrationPropertyDefinition{
			{Name: common.PropertyOwner, Value: "acme"},
			{Name: common.PropertyOwnerType, Value: common.OwnerTypeOrganization},
			{Name: common.PropertyHost, Value: "acme.ghe.com"},
		}))
		repoList := mocks.GitHubResponse(http.StatusOK, `[]`)
		repoList.Header.Set("Content-Type", "application/json")
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{repoList},
		}

		next, err := g.OnStepSubmit(core.SetupStepContext{
			Step: core.StepInfo{Name: SetupStepEnterPAT, Inputs: map[string]any{
				common.SecretPAT: "ghe_token",
			}},
			Logger:       log,
			HTTP:         httpCtx,
			Properties:   intCtx.Properties(),
			Secrets:      intCtx.Secrets(),
			Capabilities: &contexts.CapabilityContext{},
		})
		require.NoError(t, err)
		require.NotNil(t, next)
		assert.Equal(t, "done", next.Name)
		require.NotEmpty(t, httpCtx.Requests)
		assert.Contains(t, httpCtx.Requests[0].URL.String(), "https://api.acme.ghe.com/")
	})

	t.Run("update PAT permissions submit enables requested capabilities", func(t *testing.T) {
		capCtx := &contexts.CapabilityContext{
			RequestedCapabilties: []string{"github.getIssue"},
		}
		next, err := g.OnStepSubmit(core.SetupStepContext{
			Step:         core.StepInfo{Name: SetupStepUpdatePATPermissions},
			Logger:       log,
			Capabilities: capCtx,
		})
		require.NoError(t, err)
		require.Nil(t, next)
		assert.Contains(t, capCtx.EnabledCapabilities, "github.getIssue")
	})

	t.Run("update app permissions submit leads to accept step", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		require.NoError(t, intCtx.Properties().CreateMany([]core.IntegrationPropertyDefinition{
			{
				Name:  common.PropertyAppInstallationID,
				Value: "12345",
			},
			{
				Name:  common.PropertyAppInstallationURL,
				Value: "https://github.com/organizations/testhq/settings/installations/12345",
			},
		}))

		next, err := g.OnStepSubmit(core.SetupStepContext{
			Step:       core.StepInfo{Name: SetupStepUpdateAppPermissions},
			Logger:     log,
			Properties: intCtx.Properties(),
		})
		require.NoError(t, err)
		require.NotNil(t, next)
		assert.Equal(t, SetupStepAcceptAppPermissionUpdate, next.Name)
		assert.Contains(t, next.Instructions, "12345")
		assert.Contains(t, next.Instructions, "permissions/update")
	})

	t.Run("accept app permission update enables requested capabilities", func(t *testing.T) {
		capCtx := &contexts.CapabilityContext{
			RequestedCapabilties: []string{"github.runWorkflow"},
		}
		next, err := g.OnStepSubmit(core.SetupStepContext{
			Step:         core.StepInfo{Name: SetupStepAcceptAppPermissionUpdate},
			Logger:       log,
			Capabilities: capCtx,
		})
		require.NoError(t, err)
		require.Nil(t, next)
		assert.Contains(t, capCtx.EnabledCapabilities, "github.runWorkflow")
	})

	t.Run("setup app redirect cannot be submitted as a completed step", func(t *testing.T) {
		next, err := g.OnStepSubmit(core.SetupStepContext{
			Step:   core.StepInfo{Name: SetupStepCreateApp},
			Logger: log,
		})
		require.Error(t, err)
		require.Nil(t, next)
	})
}

func Test__GitHub__SetupProvider__OnStepRevert(t *testing.T) {
	g := &SetupProvider{}
	log := logger.DiscardLogger()

	t.Run("unknown step", func(t *testing.T) {
		err := g.OnStepRevert(core.SetupStepContext{
			Step:   core.StepInfo{Name: "unknown"},
			Logger: log,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unknown step")
	})

	t.Run("selectOwner clears owner properties", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		require.NoError(t, intCtx.Properties().CreateMany([]core.IntegrationPropertyDefinition{
			{Name: common.PropertyOwnerType, Value: common.OwnerTypeUser},
			{Name: common.PropertyOwner, Value: "acme"},
			{Name: common.PropertyHost, Value: "acme.ghe.com"},
			{Name: common.PropertyAuthMethod, Value: common.AuthMethodApp},
			{Name: common.PropertyAppState, Value: "state-token"},
		}))

		require.NoError(t, g.OnStepRevert(core.SetupStepContext{
			Step:       core.StepInfo{Name: SetupStepSelectOwner},
			Logger:     log,
			Properties: intCtx.Properties(),
		}))
		_, err := intCtx.Properties().GetString(common.PropertyOwner)
		require.Error(t, err)
		_, err = intCtx.Properties().GetString(common.PropertyAuthMethod)
		require.Error(t, err)
		_, err = intCtx.Properties().GetString(common.PropertyAppState)
		require.Error(t, err)
	})

	t.Run("capabilitySelection clears capability state", func(t *testing.T) {
		capCtx := &contexts.CapabilityContext{
			RequestedCapabilties:  []string{"a"},
			EnabledCapabilities:   []string{"b"},
			AvailableCapabilities: []string{"c"},
		}
		require.NoError(t, g.OnStepRevert(core.SetupStepContext{
			Step:         core.StepInfo{Name: SetupStepCapabilitySelection},
			Logger:       log,
			Capabilities: capCtx,
		}))
		assert.Empty(t, capCtx.RequestedCapabilties)
		assert.Empty(t, capCtx.EnabledCapabilities)
	})

	t.Run("selectAuthMethod clears auth properties", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		require.NoError(t, intCtx.Properties().CreateMany([]core.IntegrationPropertyDefinition{
			{Name: common.PropertyAuthMethod, Value: common.AuthMethodPAT},
			{Name: common.PropertyAppState, Value: "state-token"},
		}))

		require.NoError(t, g.OnStepRevert(core.SetupStepContext{
			Step:       core.StepInfo{Name: SetupStepSelectAuthMethod},
			Logger:     log,
			Properties: intCtx.Properties(),
		}))
		_, err := intCtx.Properties().GetString(common.PropertyAuthMethod)
		require.Error(t, err)
	})

	t.Run("enterPAT clears secret", func(t *testing.T) {
		intCtx := &contexts.IntegrationContext{}
		require.NoError(t, intCtx.SetSecret(common.SecretPAT, []byte("sek")))

		require.NoError(t, g.OnStepRevert(core.SetupStepContext{
			Step:    core.StepInfo{Name: SetupStepEnterPAT},
			Logger:  log,
			Secrets: intCtx.Secrets(),
		}))
		_, err := intCtx.Secrets().Get(common.SecretPAT)
		require.Error(t, err)
	})

	t.Run("setup app revert is a no-op", func(t *testing.T) {
		require.NoError(t, g.OnStepRevert(core.SetupStepContext{
			Step:   core.StepInfo{Name: SetupStepCreateApp},
			Logger: log,
		}))
	})
}
