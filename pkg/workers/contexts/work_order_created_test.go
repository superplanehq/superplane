package contexts

import (
	"bytes"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/blob/filesystem"
	factorycomp "github.com/superplanehq/superplane/pkg/components/factory"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/storedfiles"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestWorkOrderCreatedPayloadKeepsStoredFileRefs(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("BLOB_STORAGE_SIGNING_KEY", "test-signing-key")
	t.Setenv("BASE_URL", "http://files.test")
	store, err := filesystem.New(t.TempDir())
	require.NoError(t, err)
	blob.SetCurrent(store)
	t.Cleanup(func() { blob.SetCurrent(nil) })

	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	file, err := models.CreatePendingFile(db, models.CreateFileParams{
		Scope:          blob.ScopeWorkspace,
		OrganizationID: r.Organization.ID,
		FactoryID:      factoryModel.ID,
		Filename:       "bridge.png",
		ContentType:    "image/png",
		CreatedByID:    r.User,
	})
	require.NoError(t, err)
	require.NoError(t, storedfiles.CompleteUpload(t.Context(), db, store, file, bytes.NewReader([]byte("png-bytes"))))

	description := "See ![bridge](" + blob.FileRef(file.ID) + ")"
	order, err := factoryModel.CreateWorkOrder(db, "Score this", description, &r.User, nil, nil)
	require.NoError(t, err)

	payload := workOrderCreatedPayload(db, order)
	workOrder, ok := payload["workOrder"].(map[string]any)
	require.True(t, ok)

	rewritten, ok := workOrder["description"].(string)
	require.True(t, ok)
	assert.Equal(t, description, rewritten)
	assert.Contains(t, rewritten, blob.FileRef(file.ID))
	assert.NotContains(t, rewritten, "/api/v1/public/files/"+file.ID.String())

	files, ok := workOrder["files"].([]any)
	require.True(t, ok)
	require.Len(t, files, 1)
	item, ok := files[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, file.ID.String(), item["id"])
	assert.Equal(t, "bridge.png", item["filename"])
	url, ok := item["url"].(string)
	require.True(t, ok)
	assert.Contains(t, url, "/api/v1/public/files/"+file.ID.String())
	assert.Equal(t, description, order.Description)
}

func TestWorkOrderCreatedPayloadIncludesRepository(t *testing.T) {
	r := support.Setup(t)

	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	appRepo := "acme/widgets"
	defaultBranch := "develop"
	require.NoError(t, factoryModel.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		AppRepository: &appRepo,
		DefaultBranch: &defaultBranch,
	}))

	order, err := factoryModel.CreateWorkOrder(db, "Score this", "A ticket", &r.User, nil, nil)
	require.NoError(t, err)

	payload := workOrderCreatedPayload(db, order)
	workOrder, ok := payload["workOrder"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "acme/widgets", workOrder["repository"])
	assert.Equal(t, "https://github.com/acme/widgets.git", workOrder["repository_url"])
	assert.Equal(t, "develop", workOrder["default_branch"])
}

func TestWorkOrderCreatedPayloadUsesFactoryProviderWithoutDefaultBranch(t *testing.T) {
	r := support.Setup(t)

	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	appRepo := "acme/widgets"
	provider := models.ProviderBitbucket
	require.NoError(t, factoryModel.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		AppRepository: &appRepo,
		VCSProvider:   &provider,
	}))

	order, err := factoryModel.CreateWorkOrder(db, "Score this", "A ticket", &r.User, nil, nil)
	require.NoError(t, err)

	workOrder, ok := workOrderCreatedPayload(db, order)["workOrder"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "https://bitbucket.org/acme/widgets.git", workOrder["repository_url"])
	assert.Equal(t, "", workOrder["default_branch"])
}

func TestWorkOrderCreatedPayloadKeepsRepositoryHost(t *testing.T) {
	r := support.Setup(t)

	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	appRepo := "acme/widgets"
	defaultBranch := "main"
	require.NoError(t, factoryModel.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		AppRepository: &appRepo,
		DefaultBranch: &defaultBranch,
	}))

	githubOrder, err := factoryModel.CreateWorkOrder(db, "Score this", "A ticket", &r.User, nil, nil)
	require.NoError(t, err)

	bitbucket := models.ProviderBitbucket
	require.NoError(t, factoryModel.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSProvider: &bitbucket,
	}))

	githubOrder, err = factoryModel.FindWorkOrder(db, githubOrder.ID)
	require.NoError(t, err)
	githubPayload, ok := workOrderCreatedPayload(db, githubOrder)["workOrder"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "acme/widgets", githubPayload["repository"])
	assert.Equal(t, "https://github.com/acme/widgets.git", githubPayload["repository_url"])

	bitbucketOrder, err := factoryModel.CreateWorkOrder(db, "Score that", "A ticket", &r.User, nil, nil)
	require.NoError(t, err)

	github := models.ProviderGitHub
	require.NoError(t, factoryModel.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSProvider: &github,
	}))

	bitbucketOrder, err = factoryModel.FindWorkOrder(db, bitbucketOrder.ID)
	require.NoError(t, err)
	bitbucketPayload, ok := workOrderCreatedPayload(db, bitbucketOrder)["workOrder"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "https://bitbucket.org/acme/widgets.git", bitbucketPayload["repository_url"])

	githubOrder, err = factoryModel.FindWorkOrder(db, githubOrder.ID)
	require.NoError(t, err)
	githubPayload, ok = workOrderCreatedPayload(db, githubOrder)["workOrder"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "https://github.com/acme/widgets.git", githubPayload["repository_url"])
}

func TestWorkOrderCreatedPayloadSnapshotsTaskRefinementFeature(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Score this", "A ticket", &r.User, nil, nil)
	require.NoError(t, err)

	assert.Equal(t, true, workOrderCreatedPayload(db, order)[models.WorkOrderCreatedRefinementEnabledDataKey])
	require.NoError(t, factoryModel.UpdatePlanning(db, models.FactoryPlanning{Enabled: false, Clarity: true, Confidence: true}))
	assert.Equal(t, false, workOrderCreatedPayload(db, order)[models.WorkOrderCreatedRefinementEnabledDataKey])
}

func TestEmitWorkOrderCreatedSkipsBacklogWhenPlanningOff(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	require.NoError(t, factoryModel.UpdatePlanning(db, models.FactoryPlanning{Enabled: false, Clarity: true, Confidence: true}))

	backlog, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{{
			NodeID: models.FactoryAppBacklogTriggerID,
			Name:   "On Task",
			Type:   models.NodeTypeTrigger,
			Ref: datatypes.NewJSONType(models.NodeRef{
				Trigger: &models.TriggerRef{Name: factorycomp.OnWorkOrderTriggerName},
			}),
			Metadata: datatypes.NewJSONType(models.FactoryAppTemplateMetadata(models.FactoryAppTemplateBacklogID, 3)),
		}},
		nil,
	)
	require.NoError(t, db.Model(backlog).Update("factory_id", factoryModel.ID).Error)

	custom, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{{
			NodeID: "on-work-order",
			Type:   models.NodeTypeTrigger,
			Ref: datatypes.NewJSONType(models.NodeRef{
				Trigger: &models.TriggerRef{Name: factorycomp.OnWorkOrderTriggerName},
			}),
		}},
		nil,
	)
	require.NoError(t, db.Model(custom).Update("factory_id", factoryModel.ID).Error)

	order, err := factoryModel.CreateWorkOrder(db, "Skip analysis", "A ticket", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = emitWorkOrderCreated(db, factoryModel, order, uuid.Nil, nil, false)
	require.NoError(t, err)

	backlogEvents, err := models.ListCanvasEvents(db, backlog.ID, models.FactoryAppBacklogTriggerID, 10, nil)
	require.NoError(t, err)
	assert.Empty(t, backlogEvents)

	customEvents, err := models.ListCanvasEvents(db, custom.ID, "on-work-order", 10, nil)
	require.NoError(t, err)
	require.Len(t, customEvents, 1)
}

func TestEmitWorkOrderCreatedSkipsTheAssistantCanvas(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	assistant, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{{
			NodeID: "on-task",
			Name:   "On Task",
			Type:   models.NodeTypeTrigger,
			Ref: datatypes.NewJSONType(models.NodeRef{
				Trigger: &models.TriggerRef{Name: factorycomp.OnWorkOrderTriggerName},
			}),
		}},
		nil,
	)
	require.NoError(t, db.Model(assistant).Update("factory_id", factoryModel.ID).Error)
	require.NoError(t, db.Model(factoryModel).Update("assistant_canvas_id", assistant.ID).Error)
	factoryModel.AssistantCanvasID = &assistant.ID

	other, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{{
			NodeID: "on-work-order",
			Type:   models.NodeTypeTrigger,
			Ref: datatypes.NewJSONType(models.NodeRef{
				Trigger: &models.TriggerRef{Name: factorycomp.OnWorkOrderTriggerName},
			}),
		}},
		nil,
	)
	require.NoError(t, db.Model(other).Update("factory_id", factoryModel.ID).Error)

	order, err := factoryModel.CreateWorkOrder(db, "Do not wake the assistant", "A ticket", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = emitWorkOrderCreated(db, factoryModel, order, uuid.Nil, nil, false)
	require.NoError(t, err)

	assistantEvents, err := models.ListCanvasEvents(db, assistant.ID, "on-task", 10, nil)
	require.NoError(t, err)
	assert.Empty(t, assistantEvents)

	otherEvents, err := models.ListCanvasEvents(db, other.ID, "on-work-order", 10, nil)
	require.NoError(t, err)
	require.Len(t, otherEvents, 1)
}

func TestCreateWorkOrderEventsOnCanvasStartsBacklogWhenPlanningOff(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	require.NoError(t, factoryModel.UpdatePlanning(db, models.FactoryPlanning{Enabled: false, Clarity: true, Confidence: true}))

	backlog, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{{
			NodeID: models.FactoryAppBacklogTriggerID,
			Name:   "On Task",
			Type:   models.NodeTypeTrigger,
			Ref: datatypes.NewJSONType(models.NodeRef{
				Trigger: &models.TriggerRef{Name: factorycomp.OnWorkOrderTriggerName},
			}),
			Metadata: datatypes.NewJSONType(models.FactoryAppTemplateMetadata(models.FactoryAppTemplateBacklogID, 3)),
		}},
		nil,
	)
	require.NoError(t, db.Model(backlog).Update("factory_id", factoryModel.ID).Error)

	order, err := factoryModel.CreateWorkOrder(db, "Retry plan", "A ticket", &r.User, nil, nil)
	require.NoError(t, err)
	created, err := CreateWorkOrderEventsOnCanvas(db, factoryModel, order, backlog.ID)
	require.NoError(t, err)

	events, err := models.ListCanvasEvents(db, backlog.ID, models.FactoryAppBacklogTriggerID, 10, nil)
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Len(t, created, 1)
	assert.Equal(t, events[0].ID, created[0].ID)
}

func TestEmitWorkOrderCreatedContinuesAfterCustomAutomationFailure(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvases := make([]*models.Canvas, 0, 3)
	for i, name := range []string{"A broken automation", "B healthy automation", "C task analysis"} {
		nodeID := "on-task"
		metadata := models.FactoryAppTemplateMetadata(models.FactoryAppTemplateCustomAutomationID, 1)
		metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)["startMode"] = "automatic"
		if i == 0 {
			nodeID = "missing-on-task"
		}
		if i == 2 {
			metadata = models.FactoryAppTemplateMetadata(models.FactoryAppTemplateBacklogID, 3)
		}
		var edges []models.Edge
		if i == 1 {
			edges = []models.Edge{{SourceID: nodeID, TargetID: "run", Channel: "default"}}
		}
		canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
			{
				NodeID: nodeID, Type: models.NodeTypeTrigger,
				Ref:      datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: factorycomp.OnWorkOrderTriggerName}}),
				Metadata: datatypes.NewJSONType(metadata),
			},
			{NodeID: "run", Type: models.NodeTypeComponent, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: models.SuperPlaneRunnerComponent}})},
		}, edges)
		require.NoError(t, db.Model(canvas).Updates(map[string]any{"name": name, "factory_id": factoryModel.ID, "column_key": models.CanvasColumnKeyBacklog}).Error)
		canvases = append(canvases, canvas)
	}
	order, err := factoryModel.CreateWorkOrder(db, "Run every subscriber", "Task context", &r.User, nil, nil)
	require.NoError(t, err)
	EmitWorkOrderCreated(db, factoryModel, order)
	for i, canvas := range canvases {
		nodeID := "on-task"
		if i == 0 {
			nodeID = "missing-on-task"
		}
		events, err := models.ListCanvasEvents(db, canvas.ID, nodeID, 10, nil)
		require.NoError(t, err)
		if i == 0 {
			assert.Empty(t, events)
			continue
		}
		assert.Len(t, events, 1, "a broken custom automation must not block %s", canvas.Name)
	}
}

func TestWorkOrderCreatedPayloadKeepsRawDescriptionWhenMintFails(t *testing.T) {
	r := support.Setup(t)
	blob.SetCurrent(nil)

	db := database.Conn()
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	fileID := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	description := "See ![bridge](sp-file://" + fileID + ")"
	order, err := factoryModel.CreateWorkOrder(db, "Score this", description, &r.User, nil, nil)
	require.NoError(t, err)

	payload := workOrderCreatedPayload(db, order)
	workOrder, ok := payload["workOrder"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, description, workOrder["description"])
	assert.Equal(t, []any{}, workOrder["files"])
}
