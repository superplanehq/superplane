package factories

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/yaml"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	yamlv3 "gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

func TestFactoryConfigurationAddsCustomStagesWithAutomations(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	db := database.DB(t.Context())
	bundle := f.export(t)
	beforeLine, err := f.factory.FindLine(db, f.line.ID)
	require.NoError(t, err)
	manualAdvance := false
	editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
		manifest.Stages = slices.Insert(manifest.Stages, 2,
			factoryConfigurationStage{ID: "security", Name: "Security", Automations: []factoryConfigurationAutomation{}},
			factoryConfigurationStage{ID: "release", Name: "Release", AutoAdvance: &manualAdvance, Automations: []factoryConfigurationAutomation{}},
		)
	})
	addConfigurationLifecycleAutomation(t, bundle, "audit", "Audit")
	audit := bundle.Files[len(bundle.Files)-1]
	audit.Content = strings.Replace(audit.Content, "steps:", "  - uses: pull_request_opened\n    config: {include_drafts: true}\n  - uses: pull_request_updated\nsteps:", 1)
	before := configurationResourceCounts(t)
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.NotEmpty(t, plan.Changes)
	require.Equal(t, before, configurationResourceCounts(t), "planning must not create a stage or automation")
	unchanged, err := f.factory.FindLine(db, f.line.ID)
	require.NoError(t, err)
	require.Equal(t, beforeLine, unchanged)
	result, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.True(t, result.Changed)
	require.Equal(t, plan.Changes, result.Changes)
	line, err := f.factory.FindLine(db, f.line.ID)
	require.NoError(t, err)
	require.Len(t, line.Stages, len(beforeLine.Stages)+2)
	created := line.Stages[2]
	require.Equal(t, "security", created.ConfigurationID)
	require.Equal(t, "Security", created.Name)
	require.Equal(t, models.FactoryLineStagePhase, created.Kind)
	require.Nil(t, created.StepIndex)
	require.True(t, created.AutoAdvanceEnabled())
	require.False(t, line.Stages[3].AutoAdvanceEnabled())
	require.Equal(t, beforeLine.Steps, line.Steps)
	automation := configurationCanvasByName(t, f, "Audit")
	require.Equal(t, "audit", configurationMapping(t, automation).ManifestID)
	require.Equal(t, created.Key, *automation.ColumnKey)
	before = configurationResourceCounts(t)
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	result, err = f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.False(t, result.Changed)
	require.Equal(t, before, configurationResourceCounts(t), "repeat apply must not publish automation revisions")
	reloaded, err := f.factory.FindLine(db, f.line.ID)
	require.NoError(t, err)
	require.Equal(t, line, reloaded)
	exported, err := ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{FactoryId: f.factory.ID.String()})
	require.NoError(t, err)
	plan = f.plan(t, exported.Bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)

	// A copied stage keeps its public ID and creates independent workspace records.
	other, err := models.CreateFactory(db, f.r.Organization.ID, "Copy destination", "", "")
	require.NoError(t, err)
	support.CompleteFactoryOnboarding(t, other)
	other.OnboardingConfig = f.factory.OnboardingConfig
	require.NoError(t, db.Save(other).Error)
	otherLine, err := other.CreateLine(db, "Delivery", nil)
	require.NoError(t, err)
	destination := f
	destination.factory, destination.line = other, otherLine
	destinationExport, err := ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{FactoryId: other.ID.String()})
	require.NoError(t, err)
	var manifest factoryConfigurationManifest
	require.NoError(t, yamlv3.Unmarshal([]byte(exported.Bundle.Files[0].Content), &manifest))
	copyBundle := destinationExport.Bundle
	editConfigurationManifest(t, copyBundle, func(target *factoryConfigurationManifest) {
		target.Stages = slices.Insert(target.Stages, 1, manifest.Stages[2:4]...)
	})
	copyBundle.Files = append(copyBundle.Files, exported.Bundle.Files[1:]...)
	applyConfigurationBundle(t, destination, copyBundle)
	copiedLine, err := other.FindLine(db, otherLine.ID)
	require.NoError(t, err)
	copiedStage := copiedLine.Stages[1]
	require.Equal(t, created.ConfigurationID, copiedStage.ConfigurationID)
	require.NotEqual(t, created.ID, copiedStage.ID)
	require.NotEqual(t, created.Key, copiedStage.Key)
	copiedAutomation := configurationCanvasByName(t, destination, "Audit")
	require.Equal(t, configurationMapping(t, automation).ManifestID, configurationMapping(t, copiedAutomation).ManifestID)
	require.NotEqual(t, automation.ID, copiedAutomation.ID)
	require.Equal(t, copiedStage.Key, *copiedAutomation.ColumnKey)
	originalSource, err := models.FindAutomationSourceByArtifact(db, f.r.Organization.ID, automation.ID.String())
	require.NoError(t, err)
	copiedSource, err := models.FindAutomationSourceByArtifact(db, f.r.Organization.ID, copiedAutomation.ID.String())
	require.NoError(t, err)
	require.NotEqual(t, originalSource.ID, copiedSource.ID)
	require.Contains(t, copiedSource.Source, "pull_request_opened")
	require.Contains(t, copiedSource.Source, "include_drafts: true")
	require.Contains(t, copiedSource.Source, "pull_request_updated")
	before = configurationResourceCounts(t)
	plan = destination.plan(t, copyBundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	result, err = destination.apply(copyBundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.False(t, result.Changed)
	require.Equal(t, before, configurationResourceCounts(t))
	originalLine, err := f.factory.FindLine(db, f.line.ID)
	require.NoError(t, err)
	require.Equal(t, line, originalLine)
}

func TestFactoryConfigurationIncludesEveryStageAndPhase(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	second := resetTestTemplate(t, f.r, f.factory, "line-implementation", models.ProviderGitHub, func(*yaml.Canvas) {})
	steps := append([]models.FactoryLineStep{}, f.line.Steps...)
	maxParallelism := 3
	steps = append(steps, models.FactoryLineStep{MaxParallelism: &maxParallelism, Type: models.FactoryLineStepTypeRunApp, AppID: second.ID, Entrypoint: "onrun-implement"})
	require.NoError(t, f.line.Update(db, nil, steps, nil))
	stages := f.line.StagesValue()
	customID := uuid.New()
	custom := models.FactoryLineStage{ID: customID, Key: "custom-" + customID.String(), Name: "Security", Kind: models.FactoryLineStagePhase}
	byKey := map[string]models.FactoryLineStage{}
	for _, stage := range stages {
		byKey[stage.Key] = stage
	}
	stages = []models.FactoryLineStage{byKey["backlog"], byKey["phase-0"], custom, byKey["phase-1"], byKey["verify"], byKey["done"]}
	require.NoError(t, f.line.UpdateConfiguration(db, nil, nil, nil, stages))
	closure := resetTestTemplate(t, f.r, f.factory, "pr-closure", models.ProviderGitHub, func(*yaml.Canvas) {})
	bundle := f.export(t)
	before := configurationResourceCounts(t)
	var manifest factoryConfigurationManifest
	require.NoError(t, yamlv3.Unmarshal([]byte(bundle.Files[0].Content), &manifest))
	require.Len(t, manifest.Stages, 6)
	// Stage kinds are live state, not exported configuration.
	var document map[string]any
	require.NoError(t, yamlv3.Unmarshal([]byte(bundle.Files[0].Content), &document))
	require.Equal(t, "Factory", document["kind"])
	for _, stage := range document["stages"].([]any) {
		require.NotContains(t, stage.(map[string]any), "kind")
	}
	require.Empty(t, manifest.Stages[2].Automations)
	require.Empty(t, manifest.Stages[2].Run)
	require.Empty(t, manifest.Stages[4].Run)
	require.Len(t, manifest.Stages[5].Automations, 1)
	require.Equal(t, "@superplane/pr-closure", manifest.Stages[5].Automations[0].Uses)
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	result, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.False(t, result.Changed)
	require.Equal(t, before, configurationResourceCounts(t))

	manifest.Stages[2].Name = "Phase"
	autoAdvance := false
	manifest.Stages[2].AutoAdvance = &autoAdvance
	manifest.Stages[2], manifest.Stages[3] = manifest.Stages[3], manifest.Stages[2]
	encoded, err := yamlv3.Marshal(manifest)
	require.NoError(t, err)
	bundle.Files[0].Content = string(encoded)
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.NotEmpty(t, plan.Changes)
	result, err = f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.True(t, result.Changed)
	reloaded, err := f.factory.FindLine(db, f.line.ID)
	require.NoError(t, err)
	require.Equal(t, custom.ID, reloaded.Stages[3].ID)
	require.Equal(t, custom.Key, reloaded.Stages[3].Key)
	require.Equal(t, manifest.Stages[3].ID, reloaded.Stages[3].ConfigurationID)
	require.Equal(t, models.FactoryLineStagePhase, reloaded.Stages[3].Kind)
	require.Equal(t, "Phase", reloaded.Stages[3].Name)
	require.False(t, reloaded.Stages[3].AutoAdvanceEnabled())
	require.Equal(t, f.line.Steps, reloaded.Steps)
	require.Equal(t, 3, reloaded.Steps[1].EffectiveMaxParallelism())
	require.Equal(t, before, configurationResourceCounts(t), "stage edits must not publish automation revisions")
	require.Equal(t, *closure.LiveVersionID, resetTestLiveVersion(t, closure).ID)
	manifest.Stages[3].AutoAdvance = nil
	encoded, err = yamlv3.Marshal(manifest)
	require.NoError(t, err)
	bundle.Files[0].Content = string(encoded)
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes, "omitting auto_advance must preserve the saved value")
	result, err = f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.False(t, result.Changed)
	unchanged, err := f.factory.FindLine(db, f.line.ID)
	require.NoError(t, err)
	require.Equal(t, reloaded, unchanged)
	require.Equal(t, before, configurationResourceCounts(t))
}

func TestFactoryConfigurationTracksEveryAutomationRevision(t *testing.T) {
	f := newConfigurationFixture(t)
	verify := resetTestTemplate(t, f.r, f.factory, "risk-score", models.ProviderGitHub, func(*yaml.Canvas) {})
	bundle := f.export(t)
	bundle.Files[0].Content = strings.Replace(bundle.Files[0].Content, "Original instructions", "Requested instructions", 1)
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Len(t, plan.Changes, 1)
	live := resetTestLiveVersion(t, verify)
	// A UI save on another stage must invalidate a plan for Implement.
	findIntakeNode(live.Nodes, "assess-risk").Configuration["workingDirectory"] = "src"
	require.NoError(t, canvases.PublishGeneratedCanvasNodes(f.ctx, database.DB(t.Context()), verify, f.r.User,
		"UI save", live.Nodes, live.Edges, intakePublisherOptions(testIntakeDependencies(f.r), f.r.Organization.ID)))
	before := configurationResourceCounts(t)
	_, err := f.apply(bundle, plan.BaseStateToken)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	require.Equal(t, before, configurationResourceCounts(t))
	require.Equal(t, "Original instructions", findIntakeNode(resetTestLiveVersion(t, f.canvas).Nodes, implementationAgentNodeID).Configuration["additionalInstructions"])
}

func TestFactoryConfigurationRemovesCustomStageAtomically(t *testing.T) {
	f := newConfigurationLifecycleFixture(t)
	db := database.DB(t.Context())
	id := uuid.New()
	stage := models.FactoryLineStage{ID: id, ConfigurationID: "security", Key: "custom-" + id.String(), Name: "Security", Kind: models.FactoryLineStagePhase}
	stages := slices.Insert(f.line.StagesValue(), 2, stage)
	require.NoError(t, f.line.UpdateConfiguration(db, nil, nil, map[string]string{stage.Key: "purple"}, stages))
	displayOnly := resetTestTemplate(t, f.r, f.factory, "risk-score", models.ProviderGitHub, func(*yaml.Canvas) {})
	require.NoError(t, displayOnly.SetDisplayColumn(db, stage.Key))
	bundle := f.export(t)
	addConfigurationLifecycleAutomation(t, bundle, "audit", "Audit")
	addConfigurationLifecycleAutomation(t, bundle, "retained-audit", "Retained audit")
	editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
		manifest.Stages[2].Automations = append(manifest.Stages[2].Automations, factoryConfigurationAutomation{
			ID: "security-implementation", Name: "Security implementation", Uses: "@superplane/implement",
		})
	})
	applyConfigurationBundle(t, f, bundle)
	removed := configurationCanvasByName(t, f, "Audit")
	moved := configurationCanvasByName(t, f, "Retained audit")
	builtIn := configurationCanvasByName(t, f, "Security implementation")
	owner, err := models.FindFactoryConfigurationAutomationByCanvas(db, builtIn.ID)
	require.NoError(t, err)
	removedOwner := configurationMapping(t, removed)
	movedOwner := configurationMapping(t, moved)
	displayOwner := configurationMapping(t, displayOnly)
	source, err := models.FindAutomationSourceByArtifact(db, f.r.Organization.ID, removed.ID.String())
	require.NoError(t, err)
	version := resetTestLiveVersion(t, removed)
	trigger := slices.IndexFunc(version.Nodes, func(node models.Node) bool { return node.Type == models.NodeTypeTrigger })
	require.NotEqual(t, -1, trigger)
	run, err := models.CreateCanvasRunInTransaction(db, removed.ID, version.Nodes[trigger].ID, models.CanvasRunStateStarted, "")
	require.NoError(t, err)

	editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
		manifest.Stages[3].Automations = append(manifest.Stages[3].Automations, manifest.Stages[2].Automations[1])
		manifest.Stages = slices.Delete(manifest.Stages, 2, 3)
	})
	bundle.Files = slices.DeleteFunc(bundle.Files, func(file *pb.FactoryConfigurationFile) bool {
		return file.Path == ".superplane/automations/audit.yaml"
	})
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.NotEmpty(t, plan.Changes)
	displayChange := slices.IndexFunc(plan.Changes, func(change *pb.FactoryConfigurationChange) bool {
		return change.FieldPath == "display_stage"
	})
	require.NotEqual(t, -1, displayChange)
	require.Equal(t, "automations."+displayOwner.ManifestID, plan.Changes[displayChange].Resource)
	stages[2].Name = "Security saved in UI"
	require.NoError(t, f.line.UpdateConfiguration(db, nil, nil, nil, stages))
	beforeLine, err := f.factory.FindLine(db, f.line.ID)
	require.NoError(t, err)
	before := configurationResourceCounts(t)
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	require.Equal(t, before, configurationResourceCounts(t))
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.NoError(t, displayOnly.SetDisplayColumn(db, "done"))
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err), "a display-only move must invalidate the removal plan")
	require.Equal(t, before, configurationResourceCounts(t))
	require.NoError(t, displayOnly.SetDisplayColumn(db, stage.Key))
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)

	child, err := models.CreateCanvasRunInTransaction(db, f.canvas.ID, "onrun-implement", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, db.Model(child).Updates(map[string]any{"parent_run_id": run.ID, "parent_workflow_id": removed.ID}).Error)
	for _, lockedRun := range []*models.CanvasRun{run, child} {
		// A finalizer can hold a run lock while waiting for apply's line lock.
		finalizer := db.Begin()
		require.NoError(t, finalizer.Error)
		t.Cleanup(func() { _ = finalizer.Rollback().Error })
		_, err = models.LockCanvasRunInTransaction(finalizer, lockedRun.ID)
		require.NoError(t, err)
		busy := f
		busyContext, cancel := context.WithTimeout(f.ctx, 5*time.Second)
		busy.ctx = busyContext
		_, err = busy.apply(bundle, plan.BaseStateToken)
		cancel()
		require.Equal(t, codes.Aborted, grpcerrors.Code(err))
		require.NoError(t, finalizer.Rollback().Error)
		require.Equal(t, before, configurationResourceCounts(t))
	}

	for _, expected := range []*models.CanvasRun{run, child} {
		retained, err := models.FindCanvasRunInTransaction(db, expected.WorkflowID, expected.ID)
		require.NoError(t, err)
		require.Equal(t, models.CanvasRunStateStarted, retained.State)
	}

	const callback = "factory_configuration_stage_publication_failure"
	publicationReached := false
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "workflow_nodes" {
			publicationReached = true
			tx.AddError(errors.New("publication failed"))
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Update().Remove(callback) })
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.Error(t, err)
	require.True(t, publicationReached, "failure must occur after stage removal reaches automation publication")
	require.NoError(t, db.Callback().Update().Remove(callback))
	require.Equal(t, before, configurationResourceCounts(t))
	unchanged, err := f.factory.FindLine(db, f.line.ID)
	require.NoError(t, err)
	require.Equal(t, beforeLine, unchanged)
	retainedSource, err := models.FindAutomationSourceByArtifact(db, f.r.Organization.ID, removed.ID.String())
	require.NoError(t, err)
	require.Equal(t, source, retainedSource)
	retainedOwner, err := models.FindFactoryConfigurationAutomationByCanvas(db, builtIn.ID)
	require.NoError(t, err)
	require.Equal(t, owner, retainedOwner)
	require.Equal(t, removedOwner, configurationMapping(t, removed))
	require.Equal(t, movedOwner, configurationMapping(t, moved))
	retainedRun, err := models.FindCanvasRunInTransaction(db, removed.ID, run.ID)
	require.NoError(t, err)
	require.Equal(t, models.CanvasRunStateStarted, retainedRun.State)
	for _, canvas := range []*models.Canvas{removed, moved, displayOnly, builtIn} {
		retained, err := models.FindCanvasInTransaction(db, f.r.Organization.ID, canvas.ID)
		require.NoError(t, err)
		require.Equal(t, canvas.ColumnKey, retained.ColumnKey)
		require.Equal(t, canvas.DisplayColumnKey, retained.DisplayColumnKey)
		require.Equal(t, canvas.LiveVersionID, retained.LiveVersionID)
	}

	result, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.True(t, result.Changed)
	require.Equal(t, plan.Changes, result.Changes)
	line, err := f.factory.FindLine(db, f.line.ID)
	require.NoError(t, err)
	require.Len(t, line.Stages, len(beforeLine.Stages)-1)
	require.Equal(t, beforeLine.Steps, line.Steps)
	require.NotContains(t, line.ColumnColorsValue(), stage.Key)
	_, err = models.FindCanvasInTransaction(db, f.r.Organization.ID, removed.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = models.FindAutomationSourceByArtifact(db, f.r.Organization.ID, removed.ID.String())
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = models.FindFactoryConfigurationAutomationByCanvas(db, removed.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = models.FindCanvasInTransaction(db, f.r.Organization.ID, builtIn.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = models.FindFactoryConfigurationAutomationByCanvas(db, builtIn.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	cancelled, err := models.FindCanvasRunInTransaction(db, removed.ID, run.ID)
	require.NoError(t, err)
	require.Equal(t, models.CanvasRunStateCancelling, cancelled.State)
	cancelledChild, err := models.FindCanvasRunInTransaction(db, child.WorkflowID, child.ID)
	require.NoError(t, err)
	require.Equal(t, models.CanvasRunStateCancelling, cancelledChild.State)
	retained, err := models.FindCanvasInTransaction(db, f.r.Organization.ID, moved.ID)
	require.NoError(t, err)
	require.Equal(t, models.CanvasColumnKeyVerify, *retained.ColumnKey)
	retainedOwner = configurationMapping(t, retained)
	require.Equal(t, movedOwner.ManifestID, retainedOwner.ManifestID)
	require.Equal(t, models.CanvasColumnKeyVerify, retainedOwner.StageKey)
	retained, err = models.FindCanvasInTransaction(db, f.r.Organization.ID, displayOnly.ID)
	require.NoError(t, err)
	require.Equal(t, displayOnly.ColumnKey, retained.ColumnKey)
	require.Empty(t, retained.DisplayColumnKey)
	require.Equal(t, displayOnly.LiveVersionID, retained.LiveVersionID)
	before = configurationResourceCounts(t)
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	result, err = f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.False(t, result.Changed)
	require.Equal(t, before, configurationResourceCounts(t))

	addConfigurationLifecycleAutomation(t, bundle, "replacement-audit", "Audit")
	applyConfigurationBundle(t, f, bundle)
	replacement := configurationCanvasByName(t, f, "Audit")
	require.NotEqual(t, removed.ID, replacement.ID)
}

func TestFactoryConfigurationPreservesStageRestrictionsWithoutKinds(t *testing.T) {
	f := newConfigurationFixture(t)
	for _, tc := range []struct {
		name   string
		change func(*factoryConfigurationManifest)
		field  string
	}{
		{"new stage with runner", func(m *factoryConfigurationManifest) {
			m.Stages = slices.Insert(m.Stages, 2, factoryConfigurationStage{
				ID: "security", Name: "Security", Run: m.Stages[1].Run, Automations: []factoryConfigurationAutomation{},
			})
		}, "stages[2].run"},
		{"duplicate stage name", func(m *factoryConfigurationManifest) {
			m.Stages = slices.Insert(m.Stages, 2, factoryConfigurationStage{
				ID: "security", Name: strings.ToUpper(m.Stages[1].Name), Automations: []factoryConfigurationAutomation{},
			})
		}, "stages[2].name"},
		{"too many stages", func(m *factoryConfigurationManifest) {
			for index := len(m.Stages); index < 65; index++ {
				m.Stages = slices.Insert(m.Stages, len(m.Stages)-1, factoryConfigurationStage{
					ID: fmt.Sprintf("review-%d", index), Name: fmt.Sprintf("Review %d", index), Automations: []factoryConfigurationAutomation{},
				})
			}
		}, "stages"},
		{"removed backlog", func(m *factoryConfigurationManifest) {
			m.Stages = m.Stages[1:]
		}, "stages"},
		{"removed execution phase", func(m *factoryConfigurationManifest) {
			m.Stages = slices.Delete(m.Stages, 1, 2)
		}, "stages"},
		{"removed verify", func(m *factoryConfigurationManifest) {
			m.Stages = slices.Delete(m.Stages, 2, 3)
		}, "stages"},
		{"removed done", func(m *factoryConfigurationManifest) {
			m.Stages = m.Stages[:len(m.Stages)-1]
		}, "stages"},
		{"removed all stages", func(m *factoryConfigurationManifest) {
			m.Stages = []factoryConfigurationStage{}
		}, "stages"},
		{"duplicate ID", func(m *factoryConfigurationManifest) {
			m.Stages[1].ID = m.Stages[0].ID
		}, "stages[1].id"},
		{"backlog moved", func(m *factoryConfigurationManifest) {
			m.Stages[0], m.Stages[1] = m.Stages[1], m.Stages[0]
		}, "stages[0]"},
		{"done moved", func(m *factoryConfigurationManifest) {
			last := len(m.Stages) - 1
			m.Stages[last], m.Stages[last-1] = m.Stages[last-1], m.Stages[last]
		}, "stages"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bundle := f.export(t)
			var manifest factoryConfigurationManifest
			require.NoError(t, yamlv3.Unmarshal([]byte(bundle.Files[0].Content), &manifest))
			tc.change(&manifest)
			encoded, err := yamlv3.Marshal(manifest)
			require.NoError(t, err)
			bundle.Files[0].Content = string(encoded)
			plan := f.plan(t, bundle)
			require.Len(t, plan.Diagnostics, 1)
			require.Equal(t, tc.field, plan.Diagnostics[0].Field)
			require.Empty(t, plan.BaseStateToken)
			before := configurationResourceCounts(t)
			_, err = f.apply(bundle, "invalid")
			require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
			require.Equal(t, before, configurationResourceCounts(t))
		})
	}
}

func TestFactoryConfigurationRequiresBooleanAutoAdvance(t *testing.T) {
	f := newConfigurationFixture(t)
	for _, value := range []string{"\"false\"", "null", "1"} {
		t.Run(value, func(t *testing.T) {
			bundle := f.export(t)
			bundle.Files[0].Content = strings.Replace(bundle.Files[0].Content, "auto_advance: false", "auto_advance: "+value, 1)
			plan := f.plan(t, bundle)
			require.Len(t, plan.Diagnostics, 1)
			require.Equal(t, "stages[2].auto_advance", plan.Diagnostics[0].Field)
			require.Empty(t, plan.BaseStateToken)
		})
	}
}
