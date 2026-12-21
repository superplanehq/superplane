package factories

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	canvasyaml "github.com/superplanehq/superplane/pkg/yaml"
	"google.golang.org/grpc/codes"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestFactoryConfigurationExportAdoptsIDsOnce(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	first := resetTestTemplate(t, f.r, f.factory, "risk-score", models.ProviderGitHub, func(*canvasyaml.Canvas) {})
	second := resetTestTemplate(t, f.r, f.factory, "risk-score", models.ProviderGitHub, func(*canvasyaml.Canvas) {})
	require.NoError(t, db.Model(first).Update("name", "Review Task").Error)
	require.NoError(t, db.Model(second).Update("name", "Review-Task").Error)
	// Simulate an existing workspace, including a line whose stages are derived from steps.
	require.NoError(t, db.Where("factory_id = ?", f.factory.ID).Delete(&models.FactoryConfigurationAutomation{}).Error)
	require.NoError(t, db.Model(f.line).Update("stages", datatypes.JSONSlice[models.FactoryLineStage]{}).Error)
	owner := models.FactoryConfigurationAutomation{
		OrganizationID: f.r.Organization.ID, FactoryID: f.factory.ID, LineID: f.line.ID,
		StageKey: "verify", ManifestID: "review-task-2", CanvasID: first.ID,
		Binding: datatypes.JSONMap{"resource_id": "acme/app"},
	}
	require.NoError(t, owner.Save(db))
	secondOwner := owner
	secondOwner.ManifestID = "review-task"
	secondOwner.CanvasID = second.ID
	secondOwner.Binding = datatypes.JSONMap{"resource_id": "acme/backlog"}
	require.NoError(t, secondOwner.Save(db))
	other, err := f.factory.CreateLine(db, "Unexported line", nil)
	require.NoError(t, err)
	beforeVersions := configurationRevisionCount(t, f.canvas)
	invalidStages := datatypes.JSONSlice[models.FactoryLineStage]{{ID: uuid.New(), Key: "backlog", Name: "Backlog", Kind: models.FactoryLineStageBacklog}}
	require.NoError(t, db.Model(f.line).Update("stages", invalidStages).Error)
	_, err = ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{FactoryId: f.factory.Key, LineId: f.line.ID.String()})
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	_, err = models.FindFactoryConfigurationAutomationByCanvas(db, f.canvas.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound, "failed export rolls back ID assignment")
	unchanged, err := f.factory.FindLine(db, f.line.ID)
	require.NoError(t, err)
	require.Equal(t, invalidStages, unchanged.Stages)
	owners, err := models.ListFactoryConfigurationAutomations(db, f.r.Organization.ID, f.factory.ID)
	require.NoError(t, err)
	require.Len(t, owners, 2, "failed export retains saved bindings")
	require.NoError(t, db.Model(f.line).Update("stages", datatypes.JSONSlice[models.FactoryLineStage]{}).Error)
	export := func() *pb.FactoryConfigurationBundle {
		t.Helper()
		response, err := ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{FactoryId: f.factory.Key, LineId: f.line.ID.String()})
		require.NoError(t, err)
		return response.Bundle
	}
	export()
	ids := map[uuid.UUID]string{}
	for _, canvas := range []*models.Canvas{f.canvas, first, second} {
		stored := configurationMapping(t, canvas)
		require.NotEmpty(t, stored.ManifestID)
		ids[canvas.ID] = stored.ManifestID
	}
	require.Equal(t, owner.ManifestID, ids[first.ID])
	require.Equal(t, secondOwner.ManifestID, ids[second.ID])
	line, err := f.factory.FindLine(db, f.line.ID)
	require.NoError(t, err)
	require.Len(t, line.Stages, 4)
	require.Equal(t, f.line.Steps, line.Steps)
	for _, stage := range line.Stages {
		require.NotEmpty(t, stage.ConfigurationID)
	}
	untouched, err := f.factory.FindLine(db, other.ID)
	require.NoError(t, err)
	require.Equal(t, other.Stages, untouched.Stages)
	require.Equal(t, beforeVersions, configurationRevisionCount(t, f.canvas))
	storedOwner, err := models.FindFactoryConfigurationAutomationByCanvas(db, first.ID)
	require.NoError(t, err)
	require.Equal(t, owner.Binding, storedOwner.Binding)
	storedOwner, err = models.FindFactoryConfigurationAutomationByCanvas(db, second.ID)
	require.NoError(t, err)
	require.Equal(t, secondOwner.Binding, storedOwner.Binding)
	owners, err = models.ListFactoryConfigurationAutomations(db, f.r.Organization.ID, f.factory.ID)
	require.NoError(t, err)
	require.Len(t, owners, 3)

	require.NoError(t, db.Model(first).Update("name", "Renamed review").Error)
	stages := line.StagesValue()
	stages[1].Name = "Renamed phase"
	stages[1].ConfigurationID = ""
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
	export()
	for id, expected := range ids {
		stored, err := models.FindFactoryConfigurationAutomationByCanvas(db, id)
		require.NoError(t, err)
		require.Equal(t, expected, stored.ManifestID)
	}
	reloaded, err := f.factory.FindLine(db, line.ID)
	require.NoError(t, err)
	require.Equal(t, line.Stages, reloaded.Stages)
	require.Equal(t, export(), export(), "later exports reuse saved identities")
}

func TestFactoryConfigurationFirstExportIgnoresDeletedOwnership(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	live := resetTestTemplate(t, f.r, f.factory, "risk-score", models.ProviderGitHub, func(*canvasyaml.Canvas) {})
	deleted := resetTestTemplate(t, f.r, f.factory, "risk-score", models.ProviderGitHub, func(*canvasyaml.Canvas) {})
	require.NoError(t, db.Model(live).Update("name", "Review Task").Error)
	require.NoError(t, db.Where("factory_id = ?", f.factory.ID).Delete(&models.FactoryConfigurationAutomation{}).Error)
	owner := models.FactoryConfigurationAutomation{
		OrganizationID: f.r.Organization.ID, FactoryID: f.factory.ID, LineID: f.line.ID,
		StageKey: "verify", ManifestID: "legacy-review", CanvasID: live.ID,
		Binding: datatypes.JSONMap{"resource_id": "acme/app"},
	}
	require.NoError(t, owner.Save(db))
	stale := owner
	stale.CanvasID = deleted.ID
	stale.ManifestID = "review-task"
	stale.Binding = datatypes.JSONMap{"resource_id": "acme/retired"}
	require.NoError(t, stale.Save(db))
	// Legacy deletion paths left mappings behind.
	require.NoError(t, db.Model(deleted).Update("deleted_at", time.Now()).Error)
	unmapped := resetTestTemplate(t, f.r, f.factory, "risk-score", models.ProviderGitHub, func(*canvasyaml.Canvas) {})
	require.NoError(t, db.Model(unmapped).Update("name", "Review-Task").Error)
	revisions := configurationRevisionCount(t, live)

	first := f.export(t)
	owners, err := models.ListFactoryConfigurationAutomations(db, f.r.Organization.ID, f.factory.ID)
	require.NoError(t, err)
	require.Len(t, owners, 3)
	stored := configurationMapping(t, live)
	require.Equal(t, owner.ManifestID, stored.ManifestID)
	require.Equal(t, owner.Binding, stored.Binding)
	_, err = models.FindFactoryConfigurationAutomationByCanvas(db, deleted.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Equal(t, stale.ManifestID, configurationMapping(t, unmapped).ManifestID)
	require.Equal(t, revisions, configurationRevisionCount(t, live))
	require.Equal(t, first, f.export(t))

	require.NoError(t, live.SoftDeleteInTransaction(db))
	f.export(t)
	owners, err = models.ListFactoryConfigurationAutomations(db, f.r.Organization.ID, f.factory.ID)
	require.NoError(t, err)
	require.Len(t, owners, 2)
	_, err = models.FindFactoryConfigurationAutomationByCanvas(db, live.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestFactoryConfigurationPlanRequiresExportWithoutCreatingMappings(t *testing.T) {
	f := newConfigurationFixture(t)
	bundle := f.export(t)
	db := database.DB(t.Context())
	require.NoError(t, db.Where("factory_id = ?", f.factory.ID).Delete(&models.FactoryConfigurationAutomation{}).Error)
	before := configurationResourceCounts(t)
	_, err := PlanFactoryConfiguration(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), &pb.PlanFactoryConfigurationRequest{
		FactoryId: f.factory.ID.String(), LineId: f.line.ID.String(), Bundle: bundle,
	})
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	require.Contains(t, err.Error(), "Export this workspace")
	require.Equal(t, before, configurationResourceCounts(t))
}

func TestFactoryConfigurationSharedRunnerRetainsMappingAcrossLines(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	before := configurationMapping(t, f.canvas)
	line, err := f.factory.CreateLine(db, "Another line", f.line.Steps)
	require.NoError(t, err)
	for _, selected := range []*models.FactoryLine{line, f.line, line} {
		_, err := ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{
			FactoryId: f.factory.ID.String(), LineId: selected.ID.String(),
		})
		require.NoError(t, err)
		require.Equal(t, before, configurationMapping(t, f.canvas))
	}
	owners, err := models.ListFactoryConfigurationAutomations(db, f.r.Organization.ID, f.factory.ID)
	require.NoError(t, err)
	require.Len(t, owners, 1)
}

func TestFactoryConfigurationExportReadsMappingsAfterWorkspaceLock(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	owner := configurationMapping(t, f.canvas)
	require.NoError(t, db.Where("canvas_id = ?", f.canvas.ID).Delete(&models.FactoryConfigurationAutomation{}).Error)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, f.factory.LockForUpdate(tx))
	type exportWaitKey struct{}
	ctx := context.WithValue(f.ctx, exportWaitKey{}, true)
	waiting := make(chan struct{}, 1)
	const callback = "test:export_waits_for_workspace"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(query *gorm.DB) {
		if query.Statement.Table != "factories" || query.Statement.Context.Value(exportWaitKey{}) != true {
			return
		}
		if _, locks := query.Statement.Clauses["FOR"]; locks {
			select {
			case waiting <- struct{}{}:
			default:
			}
		}
	}))
	defer db.Callback().Query().Remove(callback)
	type result struct {
		response *pb.ExportFactoryConfigurationResponse
		err      error
	}
	finished := make(chan result, 1)
	go func() {
		response, err := ExportFactoryConfiguration(ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{FactoryId: f.factory.ID.String(), LineId: f.line.ID.String()})
		finished <- result{response, err}
	}()
	select {
	case <-waiting:
	case <-time.After(10 * time.Second):
		t.Fatal("export did not request the workspace lock")
	}
	owner.ManifestID = "saved-while-export-waits"
	require.NoError(t, owner.Save(tx))
	require.NoError(t, tx.Commit().Error)
	outcome := <-finished
	require.NoError(t, outcome.err)
	require.Contains(t, outcome.response.Bundle.Files[0].Content, "id: saved-while-export-waits")
	require.Equal(t, owner, configurationMapping(t, f.canvas))
}

func TestFactoryConfigurationConcurrentExportAndApplyRetainMapping(t *testing.T) {
	f := newConfigurationFixture(t)
	bundle := f.export(t)
	bundle.Files[0].Content = strings.ReplaceAll(bundle.Files[0].Content, "Original instructions", "Concurrent update")
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	before := configurationMapping(t, f.canvas)
	revisions := configurationRevisionCount(t, f.canvas)
	start := make(chan struct{})
	errors := make(chan error, 2)
	go func() {
		<-start
		_, err := ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{FactoryId: f.factory.ID.String(), LineId: f.line.ID.String()})
		errors <- err
	}()
	go func() {
		<-start
		_, err := f.apply(bundle, plan.BaseStateToken)
		errors <- err
	}()
	close(start)
	for range 2 {
		require.NoError(t, <-errors)
	}
	require.Equal(t, before, configurationMapping(t, f.canvas))
	require.Equal(t, revisions+1, configurationRevisionCount(t, f.canvas))
}
