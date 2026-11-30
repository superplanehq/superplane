package models_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestFactoryConfigurationIDsPersistAcrossRenamesAndLineUpdates(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := createWorkspace(t, r.Organization.ID)
	first := createCanvasNamed(t, r.Organization.ID, r.User, &factory.ID, "Review Task")
	second := createCanvasNamed(t, r.Organization.ID, r.User, &factory.ID, "Review-Task")
	line, err := factory.CreateLine(db, "Delivery", []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: first.ID, Entrypoint: "manual"}})
	require.NoError(t, err)
	const id = "review-task"
	owner := models.FactoryConfigurationAutomation{
		OrganizationID: r.Organization.ID, FactoryID: factory.ID, LineID: line.ID,
		StageKey: "implementation", ManifestID: id, CanvasID: first.ID,
		Binding: datatypes.JSONMap{"integration_id": "pinned"},
	}
	require.NoError(t, owner.Save(db))
	collision := owner
	collision.CanvasID = second.ID
	collision.StageKey = "verify"
	require.ErrorContains(t, collision.Save(db), "already used")
	require.ErrorContains(t, db.Create(&collision).Error, "factory_configuration_automations_manifest_id_key",
		"the database must reject duplicate public IDs across stages")
	name := "Renamed reviewer"
	require.NoError(t, db.Model(first).Update("name", name).Error)
	stored, err := models.FindFactoryConfigurationAutomationByCanvas(db, first.ID)
	require.NoError(t, err)
	require.Equal(t, id, stored.ManifestID)
	stages := line.StagesValue()
	for _, stage := range stages {
		require.Empty(t, stage.ConfigurationID)
	}
	const retained = "implementation"
	stages[1].ConfigurationID = retained
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
	stages[1].Name = "Renamed phase"
	// UI callers know the stage UUID and internal key, not its YAML identity.
	stages[1].ConfigurationID = ""
	custom := models.FactoryLineStage{ID: uuid.New(), Key: "custom-review", Name: stages[0].Name, Kind: models.FactoryLineStagePhase}
	stages = append(stages[:len(stages)-1], custom, stages[len(stages)-1])
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
	require.Equal(t, retained, line.StagesValue()[1].ConfigurationID)
	require.Empty(t, line.Stages[len(line.Stages)-2].ConfigurationID, "UI edits do not assign YAML IDs")
	other := &models.FactoryLine{
		ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: factory.ID,
		Name: "Alternate delivery", Steps: line.Steps,
	}
	require.NoError(t, db.Create(other).Error)
	require.Empty(t, other.Stages, "raw creation retains the existing stage behavior")
	owner.LineID = other.ID
	owner.StageKey = "verify"
	owner.Binding = nil
	require.NoError(t, owner.Save(db))
	stored, err = models.FindFactoryConfigurationAutomationByCanvas(db, first.ID)
	require.NoError(t, err)
	require.Equal(t, id, stored.ManifestID)
	require.Equal(t, other.ID, stored.LineID)
	require.Equal(t, "verify", stored.StageKey)
	require.Equal(t, datatypes.JSONMap{"integration_id": "pinned"}, stored.Binding)
	require.NoError(t, first.SoftDeleteInTransaction(db))
	_, err = models.FindFactoryConfigurationAutomationByCanvas(db, first.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.NoError(t, collision.Save(db), "deleted automations do not reserve public IDs")
}

func TestFactoryConfigurationAutomationSaveRejectsConcurrentIDReuse(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := createWorkspace(t, r.Organization.ID)
	first := createCanvasNamed(t, r.Organization.ID, r.User, &factory.ID, "First reviewer")
	second := createCanvasNamed(t, r.Organization.ID, r.User, &factory.ID, "Second reviewer")
	line, err := factory.CreateLine(db, "Delivery", nil)
	require.NoError(t, err)
	type result struct {
		canvas uuid.UUID
		err    error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for _, canvas := range []*models.Canvas{first, second} {
		go func() {
			<-start
			owner := models.FactoryConfigurationAutomation{
				OrganizationID: r.Organization.ID, FactoryID: factory.ID, LineID: line.ID,
				StageKey: "verify", ManifestID: "reviewer", CanvasID: canvas.ID,
				Binding: datatypes.JSONMap{"resource_id": canvas.ID.String()},
			}
			results <- result{canvas.ID, owner.Save(db)}
		}()
	}
	close(start)
	var winner uuid.UUID
	for range 2 {
		outcome := <-results
		if outcome.err != nil {
			require.ErrorContains(t, outcome.err, "already used")
			continue
		}
		require.Equal(t, uuid.Nil, winner, "only one concurrent writer can claim the ID")
		winner = outcome.canvas
	}
	require.NotEqual(t, uuid.Nil, winner)
	owners, err := models.ListFactoryConfigurationAutomations(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	require.Len(t, owners, 1)
	require.Equal(t, winner, owners[0].CanvasID)
	require.Equal(t, winner.String(), owners[0].Binding["resource_id"])
}
