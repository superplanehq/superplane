package support

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	eebilling "github.com/superplanehq/superplane/ee/billing"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	billingtestsupport "github.com/superplanehq/superplane/ee/billing/testsupport"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/secrets"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	// Register components, triggers, integrations, and widgets for fixtures.
	_ "github.com/superplanehq/superplane/pkg/components/approval"
	_ "github.com/superplanehq/superplane/pkg/components/deletememory"
	_ "github.com/superplanehq/superplane/pkg/components/display"
	_ "github.com/superplanehq/superplane/pkg/components/filter"
	_ "github.com/superplanehq/superplane/pkg/components/graphql"
	_ "github.com/superplanehq/superplane/pkg/components/http"
	_ "github.com/superplanehq/superplane/pkg/components/if"
	_ "github.com/superplanehq/superplane/pkg/components/loop"
	_ "github.com/superplanehq/superplane/pkg/components/merge"
	_ "github.com/superplanehq/superplane/pkg/components/noop"
	_ "github.com/superplanehq/superplane/pkg/components/readmemory"
	_ "github.com/superplanehq/superplane/pkg/components/runner"
	_ "github.com/superplanehq/superplane/pkg/components/runner/claude"
	_ "github.com/superplanehq/superplane/pkg/components/runner/codex"
	_ "github.com/superplanehq/superplane/pkg/components/runner/openrouter"
	_ "github.com/superplanehq/superplane/pkg/components/runner/superplane"
	_ "github.com/superplanehq/superplane/pkg/components/ssh"
	_ "github.com/superplanehq/superplane/pkg/components/updatememory"
	_ "github.com/superplanehq/superplane/pkg/components/upsertmemory"
	_ "github.com/superplanehq/superplane/pkg/components/wait"
	_ "github.com/superplanehq/superplane/pkg/integrations/circleci"
	_ "github.com/superplanehq/superplane/pkg/integrations/github"
	_ "github.com/superplanehq/superplane/pkg/integrations/semaphore"
	_ "github.com/superplanehq/superplane/pkg/integrations/sentry"
	_ "github.com/superplanehq/superplane/pkg/triggers/schedule"
	_ "github.com/superplanehq/superplane/pkg/triggers/start"
	_ "github.com/superplanehq/superplane/pkg/widgets/annotation"
)

type ResourceRegistry struct {
	User         uuid.UUID
	UserModel    *models.User
	Organization *models.Organization
	Account      *models.Account
	Encryptor    crypto.Encryptor
	AuthService  *authorization.AuthService
	Registry     *registry.Registry
}

func (r *ResourceRegistry) Close() {}

type SetupOptions struct {
	Source    bool
	Stage     bool
	Approvals int
}

func Setup(t require.TestingT) *ResourceRegistry {
	return SetupWithOptions(t, SetupOptions{
		Source:    true,
		Stage:     true,
		Approvals: 1,
	})
}

// SetRunnerAccess sets the organization grant used by runner lifecycle fixtures.
func SetRunnerAccess(tx *gorm.DB, organizationID uuid.UUID, enabled bool) error {
	return billingmodels.SetOrganizationFeatureGrant(tx, billingmodels.OrganizationFeatureGrant{
		OrganizationID: organizationID, FeatureKey: billing.FeatureOrganizationRunners, Enabled: enabled,
	})
}

// SetHostedDefaultModel configures the installation's hosted default for a test.
// An empty model clears the default. No provider connection is needed.
func SetHostedDefaultModel(t *testing.T, model string) {
	t.Helper()
	db := database.DB(t.Context())
	previous, err := models.GetInstallationLLMSettings(db)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, database.DB(context.Background()).Model(previous).Updates(map[string]any{
			"default_hosted_provider": previous.DefaultHostedProvider,
			"default_hosted_model":    previous.DefaultHostedModel,
		}).Error)
	})
	var provider, name *string
	if model != "" {
		anthropic := models.UsageProviderAnthropic
		provider, name = &anthropic, &model
	}
	require.NoError(t, db.Model(&models.InstallationLLMSettings{ID: previous.ID}).Updates(map[string]any{
		"default_hosted_provider": provider,
		"default_hosted_model":    name,
	}).Error)
}

func SetupWithOptions(t require.TestingT, options SetupOptions) *ResourceRegistry {
	ensureBilling(t)
	require.NoError(t, database.TruncateTables())
	restoreSeedUsagePriceBooks(t)

	encryptor := crypto.NewNoOpEncryptor()
	registry, err := registry.NewRegistry(encryptor, registry.HTTPOptions{})
	require.NoError(t, err)

	//
	// Set up initial test resource registry
	//
	r := ResourceRegistry{
		Encryptor:   encryptor,
		Registry:    registry,
		AuthService: AuthService(t),
	}

	//
	// Create organization and user
	//
	tx := database.Conn().Begin()
	organization, err := models.CreateOrganizationInTransaction(tx, RandomName("org"), RandomName("org-display"))
	if !assert.NoError(t, err) {
		tx.Rollback()
		t.FailNow()
	}

	account, err := models.CreateAccountInTransaction(tx, "test@example.com", "test")
	if !assert.NoError(t, err) {
		tx.Rollback()
		t.FailNow()
	}

	accountProvider := &models.AccountProvider{
		AccountID:  account.ID,
		Provider:   "github",
		ProviderID: "testuser",
		Username:   "testuser",
		Email:      account.Email,
		Name:       account.Name,
		AvatarURL:  "https://github.com/testuser.png",
	}

	err = tx.Create(accountProvider).Error
	if !assert.NoError(t, err) {
		tx.Rollback()
		t.FailNow()
	}

	user, err := models.CreateUserInTransaction(tx, organization.ID, account.ID, account.Email, account.Name)
	if !assert.NoError(t, err) {
		tx.Rollback()
		t.FailNow()
	}

	err = r.AuthService.SetupOrganization(tx, organization.ID.String(), user.ID.String())
	if !assert.NoError(t, err) {
		tx.Rollback()
		t.FailNow()
	}

	err = models.SetOrganizationCreatedByAccount(tx, organization.ID, account.ID)
	if !assert.NoError(t, err) {
		tx.Rollback()
		t.FailNow()
	}

	if billing.Enabled() {
		err = billingmodels.GrantWelcomeCredit(tx, organization.ID, account.ID)
		if !assert.NoError(t, err) {
			tx.Rollback()
			t.FailNow()
		}
	}

	organization, err = models.FindOrganizationByIDInTransaction(tx, organization.ID.String())
	if !assert.NoError(t, err) {
		tx.Rollback()
		t.FailNow()
	}

	err = tx.Commit().Error
	if !assert.NoError(t, err) {
		t.FailNow()
	}

	r.Account = account
	r.User = user.ID
	r.UserModel = user
	r.Organization = organization

	return &r
}

func CreateSecret(t *testing.T, r *ResourceRegistry, secretData map[string]string) (*models.Secret, error) {
	data, err := json.Marshal(secretData)
	require.NoError(t, err)
	secret, err := models.CreateSecret(RandomName("secret"), secrets.ProviderLocal, r.User.String(), models.DomainTypeOrganization, r.Organization.ID, data)
	require.NoError(t, err)
	return secret, nil
}

func CreateIntegrationWithCapabilities(
	t require.TestingT,
	organizationID uuid.UUID,
	capabilities []models.CapabilityState,
) *models.Integration {
	integration, err := models.CreateIntegration(
		uuid.New(),
		organizationID,
		"github",
		RandomName("integration"),
		nil,
	)
	require.NoError(t, err)

	require.NoError(t, database.Conn().
		Model(integration).
		Update("capabilities", datatypes.NewJSONSlice(capabilities)).
		Error)

	integration.Capabilities = datatypes.NewJSONSlice(capabilities)
	return integration
}

func RandomName(prefix string) string {
	return prefix + "-" + uuid.New().String()
}

func AuthService(t require.TestingT) *authorization.AuthService {
	authService, err := authorization.NewAuthService()
	require.NoError(t, err)
	return authService
}

func CreateOrganization(t require.TestingT, r *ResourceRegistry, userID uuid.UUID) *models.Organization {
	ensureBilling(t)
	tx := database.Conn().Begin()
	organization, err := models.CreateOrganizationInTransaction(tx, RandomName("org"), RandomName("org-display"))
	if !assert.NoError(t, err) {
		tx.Rollback()
		t.FailNow()
	}

	err = r.AuthService.SetupOrganization(tx, organization.ID.String(), userID.String())
	if !assert.NoError(t, err) {
		tx.Rollback()
		t.FailNow()
	}

	if r.Account != nil {
		err = models.SetOrganizationCreatedByAccount(tx, organization.ID, r.Account.ID)
		if !assert.NoError(t, err) {
			tx.Rollback()
			t.FailNow()
		}
		if billing.Enabled() {
			err = billingmodels.GrantWelcomeCredit(tx, organization.ID, r.Account.ID)
			if !assert.NoError(t, err) {
				tx.Rollback()
				t.FailNow()
			}
		}
	}

	err = tx.Commit().Error
	if !assert.NoError(t, err) {
		t.FailNow()
	}

	return organization
}

func CreateUser(t *testing.T, r *ResourceRegistry, organizationID uuid.UUID) *models.User {
	name := RandomName("user")
	account, err := models.CreateAccount(name, name+"@test.com")
	require.NoError(t, err)
	user, err := models.CreateUser(organizationID, account.ID, account.Name, account.Email)
	require.NoError(t, err)
	err = r.AuthService.AssignRole(user.ID.String(), models.RoleOrgOperator, organizationID.String(), models.DomainTypeOrganization)
	require.NoError(t, err)
	return user
}

// SeedHistoricalInviteLink stores a shared invite link as older releases did.
// SuperPlane no longer creates these links, but stored links stay readable.
func SeedHistoricalInviteLink(t require.TestingT, organizationID uuid.UUID, enabled bool) *models.OrganizationInviteLink {
	link := &models.OrganizationInviteLink{
		OrganizationID: organizationID,
		Token:          uuid.New(),
		Enabled:        enabled,
	}
	require.NoError(t, database.Conn().Create(link).Error)
	return link
}

func EmitCanvasEventForNode(t require.TestingT, canvasID uuid.UUID, nodeID string, channel string, executionID *uuid.UUID) *models.CanvasEvent {
	return EmitCanvasEventForNodeWithData(t, canvasID, nodeID, channel, executionID, map[string]any{"key": "value"})
}

func EmitCanvasEventForNodeWithData(
	t require.TestingT,
	canvasID uuid.UUID,
	nodeID string,
	channel string,
	executionID *uuid.UUID,
	data map[string]any,
) *models.CanvasEvent {
	ensureCanvasNodeExists(t, canvasID, nodeID)

	now := time.Now()
	event := models.CanvasEvent{
		WorkflowID:  canvasID,
		NodeID:      nodeID,
		Channel:     channel,
		Data:        models.NewJSONValue(data),
		State:       models.CanvasEventStatePending,
		ExecutionID: executionID,
		CreatedAt:   &now,
	}
	require.NoError(t, database.Conn().Clauses(clause.Returning{}).Create(&event).Error)
	return &event
}

func CreateQueueItem(t require.TestingT, workflowID uuid.UUID, nodeID string, rootEventID uuid.UUID, eventID uuid.UUID) *models.CanvasNodeQueueItem {
	now := time.Now()

	queueItem := models.CanvasNodeQueueItem{
		ID:          uuid.New(),
		WorkflowID:  workflowID,
		NodeID:      nodeID,
		RootEventID: rootEventID,
		EventID:     eventID,
		CreatedAt:   &now,
	}

	err := database.Conn().Create(&queueItem).Error
	require.NoError(t, err)
	return &queueItem
}

func CreateNodeExecutionWithConfiguration(
	t require.TestingT,
	workflowID uuid.UUID,
	nodeID string,
	rootEventID uuid.UUID,
	eventID uuid.UUID,
	configuration map[string]any,
) *models.CanvasNodeExecution {
	ensureCanvasNodeExists(t, workflowID, nodeID)

	now := time.Now()
	execution := models.CanvasNodeExecution{
		WorkflowID:    workflowID,
		NodeID:        nodeID,
		RootEventID:   rootEventID,
		EventID:       eventID,
		State:         models.CanvasNodeExecutionStatePending,
		Configuration: datatypes.NewJSONType(configuration),
		CreatedAt:     &now,
		UpdatedAt:     &now,
	}

	require.NoError(t, database.Conn().Create(&execution).Error)
	return &execution
}

func CreateCanvasNodeExecution(
	t require.TestingT,
	canvasID uuid.UUID,
	nodeID string,
	rootEventID uuid.UUID,
	eventID uuid.UUID,
) *models.CanvasNodeExecution {
	ensureCanvasNodeExists(t, canvasID, nodeID)

	now := time.Now()
	execution := models.CanvasNodeExecution{
		WorkflowID:    canvasID,
		NodeID:        nodeID,
		RootEventID:   rootEventID,
		EventID:       eventID,
		State:         models.CanvasNodeExecutionStatePending,
		Configuration: datatypes.NewJSONType(map[string]any{}),
		CreatedAt:     &now,
		UpdatedAt:     &now,
	}

	require.NoError(t, database.Conn().Create(&execution).Error)
	return &execution
}

func CreateNextNodeExecution(
	t require.TestingT,
	workflowID uuid.UUID,
	nodeID string,
	rootEventID uuid.UUID,
	eventID uuid.UUID,
	previous *uuid.UUID,
) *models.CanvasNodeExecution {
	ensureCanvasNodeExists(t, workflowID, nodeID)

	now := time.Now()
	execution := models.CanvasNodeExecution{
		WorkflowID:          workflowID,
		NodeID:              nodeID,
		RootEventID:         rootEventID,
		EventID:             eventID,
		PreviousExecutionID: previous,
		State:               models.CanvasNodeExecutionStatePending,
		Configuration:       datatypes.NewJSONType(map[string]any{}),
		CreatedAt:           &now,
		UpdatedAt:           &now,
	}

	require.NoError(t, database.Conn().Create(&execution).Error)
	return &execution
}

// CreateFactoryLineDispatch creates a bare FactoryWorkOrderLineDispatch row
// directly (bypassing FactoryLine.Dispatch/StartStep), for tests that build
// a raw FactoryWorkOrderExecution and just need a valid parent to satisfy
// the line_dispatch_id NOT NULL FK.
func CreateFactoryLineDispatch(
	t require.TestingT,
	orgID, factoryID, workOrderID, lineID uuid.UUID,
	lineName string,
	steps []models.FactoryLineStep,
) *models.FactoryWorkOrderLineDispatch {
	now := time.Now()
	dispatch := models.FactoryWorkOrderLineDispatch{
		ID:             uuid.New(),
		OrganizationID: orgID,
		FactoryID:      factoryID,
		WorkOrderID:    workOrderID,
		LineID:         lineID,
		LineName:       lineName,
		Steps:          datatypes.NewJSONSlice(steps),
		State:          models.FactoryWorkOrderLineDispatchStateActive,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	require.NoError(t, database.Conn().Create(&dispatch).Error)
	return &dispatch
}

// CompleteFactoryOnboarding marks a factory as past the setup wizard so
// workspace pages render instead of redirecting to /setup.
func CompleteFactoryOnboarding(t require.TestingT, factory *models.Factory) {
	vcsID := uuid.New().String()
	agentID := uuid.New().String()
	appRepository := "acme/app"
	backlogRepository := "acme/backlog"
	issuesSource := models.FactoryOnboardingIssuesSourceVCS
	agentHarness := models.FactoryOnboardingAgentHarnessClaudeCode
	appID := uuid.New().String()
	lineID := uuid.New().String()
	require.NoError(t, factory.CompleteOnboarding(database.Conn(), models.FactoryOnboardingPatch{
		VCSIntegrationID:   &vcsID,
		AgentIntegrationID: &agentID,
		AppRepository:      &appRepository,
		BacklogRepository:  &backlogRepository,
		IssuesSource:       &issuesSource,
		AgentHarness:       &agentHarness,
		ProvisionedAppID:   &appID,
		ProvisionedLineID:  &lineID,
	}))
}

// CreateFactoryAppWithOnRunTrigger creates a factory-owned canvas with a
// single onRun-triggered node, ready to be used as a factory line step's
// entrypoint.
func CreateFactoryAppWithOnRunTrigger(
	t require.TestingT,
	r *ResourceRegistry,
	factoryID uuid.UUID,
	name, entrypoint string,
) (*models.Canvas, string) {
	now := time.Now()
	liveVersionID := uuid.New()
	canvas := &models.Canvas{
		ID:             uuid.New(),
		OrganizationID: r.Organization.ID,
		LiveVersionID:  &liveVersionID,
		FactoryID:      &factoryID,
		Name:           RandomName(name),
		CreatedBy:      &r.User,
		CreatedAt:      &now,
		UpdatedAt:      &now,
	}

	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(canvas).Error; err != nil {
			return err
		}

		node := models.CanvasNode{
			WorkflowID: canvas.ID,
			NodeID:     entrypoint,
			Name:       name,
			Type:       models.NodeTypeTrigger,
			State:      models.CanvasNodeStateReady,
			Ref: datatypes.NewJSONType(models.NodeRef{
				Trigger: &models.TriggerRef{Name: "onRun"},
			}),
			CreatedAt: &now,
			UpdatedAt: &now,
		}
		if err := tx.Create(&node).Error; err != nil {
			return err
		}

		version := models.CanvasVersion{
			ID:         liveVersionID,
			WorkflowID: canvas.ID,
			OwnerID:    &r.User,
			Nodes: datatypes.NewJSONSlice([]models.Node{
				{
					ID:   entrypoint,
					Name: name,
					Type: models.NodeTypeTrigger,
					Ref: models.NodeRef{
						Trigger: &models.TriggerRef{Name: "onRun"},
					},
				},
			}),
			Edges:     datatypes.NewJSONSlice([]models.Edge{}),
			CreatedAt: &now,
			UpdatedAt: &now,
		}
		return tx.Create(&version).Error
	}))

	return canvas, entrypoint
}

// CreateFactoryCanvas creates a factory-owned canvas with an empty live
// version. Use it when a test needs a factory app to point at and does not
// care about the graph.
func CreateFactoryCanvas(t require.TestingT, r *ResourceRegistry, factoryID uuid.UUID, name string) *models.Canvas {
	now := time.Now()
	liveVersionID := uuid.New()
	canvas := &models.Canvas{
		ID:             uuid.New(),
		OrganizationID: r.Organization.ID,
		LiveVersionID:  &liveVersionID,
		FactoryID:      &factoryID,
		Name:           RandomName(name),
		CreatedBy:      &r.User,
		CreatedAt:      &now,
		UpdatedAt:      &now,
	}

	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(canvas).Error; err != nil {
			return err
		}

		version := models.CanvasVersion{
			ID:         liveVersionID,
			WorkflowID: canvas.ID,
			OwnerID:    &r.User,
			Nodes:      datatypes.NewJSONSlice([]models.Node{}),
			Edges:      datatypes.NewJSONSlice([]models.Edge{}),
			CreatedAt:  &now,
			UpdatedAt:  &now,
		}
		return tx.Create(&version).Error
	}))

	return canvas
}

func CreateCanvas(t require.TestingT, orgID uuid.UUID, userID uuid.UUID, nodes []models.CanvasNode, edges []models.Edge) (*models.Canvas, []models.CanvasNode) {
	now := time.Now()
	liveVersionID := uuid.New()

	inputNodes := make([]models.Node, len(nodes))
	for i, node := range nodes {
		inputNodes[i] = models.Node{
			ID:            node.NodeID,
			Name:          node.Name,
			Type:          node.Type,
			Ref:           node.Ref.Data(),
			Configuration: node.Configuration.Data(),
			Metadata:      node.Metadata.Data(),
			Position:      node.Position.Data(),
			IsCollapsed:   node.IsCollapsed,
			Concurrency:   node.ConcurrencySpec(),
		}
	}

	//
	// Create canvas
	//
	workflow := &models.Canvas{
		ID:             uuid.New(),
		OrganizationID: orgID,
		LiveVersionID:  &liveVersionID,
		Name:           RandomName("canvas"),
		Description:    "Test canvas",
		CreatedBy:      &userID,
		CreatedAt:      &now,
		UpdatedAt:      &now,
	}

	var createdNodes []models.CanvasNode
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(workflow).Error; err != nil {
			return err
		}

		for _, node := range inputNodes {
			canvasNode := models.CanvasNode{
				WorkflowID:    workflow.ID,
				NodeID:        node.ID,
				Name:          node.Name,
				State:         models.CanvasNodeStateReady,
				Type:          node.Type,
				Ref:           datatypes.NewJSONType(node.Ref),
				Configuration: datatypes.NewJSONType(node.Configuration),
				Position:      datatypes.NewJSONType(node.Position),
				Metadata:      datatypes.NewJSONType(node.Metadata),
				IsCollapsed:   node.IsCollapsed,
				CreatedAt:     &now,
				UpdatedAt:     &now,
			}
			canvasNode.SetConcurrencySpec(node.Concurrency)

			if err := tx.Clauses(clause.Returning{}).Create(&canvasNode).Error; err != nil {
				return err
			}
			createdNodes = append(createdNodes, canvasNode)
		}

		version := models.CanvasVersion{
			ID:         liveVersionID,
			WorkflowID: workflow.ID,
			OwnerID:    &userID,
			Nodes:      datatypes.NewJSONSlice(inputNodes),
			Edges:      datatypes.NewJSONSlice(edges),
			CreatedAt:  &now,
			UpdatedAt:  &now,
		}

		return tx.Create(&version).Error
	}))

	return workflow, createdNodes
}

func VerifyCanvasEventsCount(t require.TestingT, canvasID uuid.UUID, expected int) {
	var actual int64

	err := database.Conn().
		Model(&models.CanvasEvent{}).
		Where("workflow_id = ?", canvasID).
		Count(&actual).
		Error

	require.NoError(t, err)
	require.Equal(t, expected, int(actual))
}

func VerifyCanvasNodeEventsCount(t require.TestingT, canvasID uuid.UUID, nodeID string, expected int) {
	var actual int64

	err := database.Conn().
		Model(&models.CanvasEvent{}).
		Where("workflow_id = ?", canvasID).
		Where("node_id = ?", nodeID).
		Count(&actual).
		Error

	require.NoError(t, err)
	require.Equal(t, expected, int(actual))
}

func VerifyNodeExecutionsCount(t require.TestingT, workflowID uuid.UUID, expected int) {
	var actual int64

	err := database.Conn().
		Model(&models.CanvasNodeExecution{}).
		Where("workflow_id = ?", workflowID).
		Count(&actual).
		Error

	require.NoError(t, err)
	require.Equal(t, expected, int(actual))
}

func VerifyNodeQueueCount(t require.TestingT, workflowID uuid.UUID, expected int) {
	var actual int64

	err := database.Conn().
		Model(&models.CanvasNodeQueueItem{}).
		Where("workflow_id = ?", workflowID).
		Count(&actual).
		Error

	require.NoError(t, err)
	require.Equal(t, expected, int(actual))
}

func VerifyNodeExecutionKVCount(t require.TestingT, workflowID uuid.UUID, expected int) {
	var actual int64

	err := database.Conn().
		Model(&models.CanvasNodeExecutionKV{}).
		Where("workflow_id = ?", workflowID).
		Count(&actual).
		Error

	require.NoError(t, err)
	require.Equal(t, expected, int(actual))
}

func VerifyNodeRequestCount(t require.TestingT, workflowID uuid.UUID, expected int) {
	var actual int64

	err := database.Conn().
		Model(&models.CanvasNodeRequest{}).
		Where("workflow_id = ?", workflowID).
		Count(&actual).
		Error

	require.NoError(t, err)
	require.Equal(t, expected, int(actual))
}

func ensureCanvasNodeExists(t require.TestingT, workflowID uuid.UUID, nodeID string) {
	var existingNode models.CanvasNode
	err := database.Conn().
		Where("workflow_id = ? AND node_id = ?", workflowID, nodeID).
		First(&existingNode).Error

	if err == nil {
		return
	}

	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	now := time.Now()
	node := models.CanvasNode{
		WorkflowID:    workflowID,
		NodeID:        nodeID,
		Name:          "Auto-created node for test",
		State:         models.CanvasNodeStateReady,
		Type:          models.NodeTypeComponent,
		Ref:           datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "noop"}}),
		Configuration: datatypes.NewJSONType(map[string]any{}),
		Position:      datatypes.NewJSONType(models.Position{}),
		Metadata:      datatypes.NewJSONType(map[string]any{}),
		CreatedAt:     &now,
		UpdatedAt:     &now,
	}

	require.NoError(t, database.Conn().Create(&node).Error)
}

func restoreSeedUsagePriceBooks(t require.TestingT) {
	require.NoError(t, billingtestsupport.RestoreSeedUsagePriceBooks(database.Conn()))
}

// AssignOpenSystemTrial stores an open system trial on an organization that
// already has a billing row. New organizations start on None. Tests that need
// an active trial assign one here.
func AssignOpenSystemTrial(t require.TestingT, organizationID uuid.UUID) {
	ensureBilling(t)
	db := database.Conn()
	catalog, err := billingmodels.FindBillingPlan(db, billingmodels.BillingPlanTrial)
	require.NoError(t, err)
	now := time.Now()
	end := now.AddDate(0, 0, catalog.TrialLengthDays)
	result := db.Model(&billingmodels.OrganizationBillingPlan{}).Where("organization_id = ?", organizationID).Updates(map[string]any{
		"plan":             catalog.ResponsePlan(),
		"plan_id":          catalog.ID,
		"plan_source":      billingmodels.BillingPlanSourceSystem,
		"trial_started_at": now,
		"trial_ends_at":    end,
	})
	require.NoError(t, result.Error)
	require.Equal(t, int64(1), result.RowsAffected)
}

func ensureBilling(t require.TestingT) {
	_, err := billing.Current()
	if err == nil {
		return
	}
	require.ErrorIs(t, err, billing.ErrImplementationMissing)
	billing.Bind(eebilling.New(nil))
}

func init() {
	if _, err := billing.Current(); err != nil {
		billing.Bind(eebilling.New(nil))
	}
}

// EnableTaskChat turns on the task chat feature for the test organization.
func EnableTaskChat(t require.TestingT, r *ResourceRegistry) {
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureTaskChat))
}
