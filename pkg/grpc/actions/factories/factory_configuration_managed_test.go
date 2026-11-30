package factories

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automations"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	canvaspb "github.com/superplanehq/superplane/pkg/protos/canvases"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"gorm.io/datatypes"
)

func enableManagedConfiguration(t *testing.T, f configurationFixture) *models.FactoryConfigurationSource {
	t.Helper()
	source := &models.FactoryConfigurationSource{
		OrganizationID: f.factory.OrganizationID, FactoryID: f.factory.ID, LineID: f.line.ID,
		IntegrationID: uuid.New(), InstallationID: 101, RepositoryID: 201, Repository: "acme/config",
		Branch: "main", ManifestPath: ".superplane/main.yml",
	}
	require.NoError(t, source.SaveConfiguration(database.DB(t.Context()), time.Now()))
	return source
}

func requireManagedConfigurationRefusal(t *testing.T, err error) {
	t.Helper()
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	for _, detail := range status.Convert(err).Details() {
		if reason, ok := detail.(*errdetails.ErrorInfo); ok && reason.Reason == "WORKSPACE_CONFIGURATION_MANAGED" {
			return
		}
	}
	t.Fatalf("expected a managed configuration refusal, got %v", err)
}

func TestFactoryConfigurationManagedMutationBoundaries(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*testing.T, configurationFixture) error
	}{
		{"workspace name and unrelated settings", func(t *testing.T, f configurationFixture) error {
			_, err := UpdateFactory(f.ctx, f.factory.OrganizationID.String(), &pb.UpdateFactoryRequest{
				Id: f.factory.ID.String(), Name: proto.String("Changed name"), Description: proto.String("Must roll back"),
			})
			return err
		}},
		{"stage name and colors", func(t *testing.T, f configurationFixture) error {
			stages := serializeFactoryLineStages(f.line.StagesValue())
			stages[1].Name = "Changed stage"
			_, err := UpdateFactoryLine(f.ctx, testIntakeDependencies(f.r), f.factory.OrganizationID.String(), &pb.UpdateFactoryLineRequest{
				FactoryId: f.factory.ID.String(), LineId: f.line.ID.String(), ColumnColors: map[string]string{"backlog": "lime"},
				StageConfiguration: &pb.FactoryLine_StageConfiguration{Stages: stages},
			})
			return err
		}},
		{"automation creation", func(t *testing.T, f configurationFixture) error {
			_, err := CreateFactoryAutomation(f.ctx, testIntakeDependencies(f.r), f.factory.OrganizationID.String(), &pb.CreateFactoryAutomationRequest{
				FactoryId: f.factory.ID.String(), Name: "Added automation", ColumnKey: "done",
			})
			return err
		}},
		{"automation removal", func(t *testing.T, f configurationFixture) error {
			_, err := DeleteFactoryAutomation(f.ctx, f.factory.OrganizationID.String(), &pb.DeleteFactoryAutomationRequest{
				FactoryId: f.factory.ID.String(), AutomationId: f.canvas.ID.String(),
			})
			return err
		}},
		{"direct canvas metadata", func(t *testing.T, f configurationFixture) error {
			_, err := canvases.UpdateCanvas(f.ctx, database.DB(t.Context()), f.canvas, proto.String("Raw rename"), proto.String("Must roll back"))
			return err
		}},
		{"direct canvas creation", func(t *testing.T, f configurationFixture) error {
			_, err := canvases.CreateCanvas(f.ctx, f.r.Registry, f.r.Encryptor, f.r.AuthService, "", f.factory.OrganizationID,
				"Raw automation", "", &f.factory.ID, nil, nil)
			return err
		}},
		{"direct canvas removal", func(t *testing.T, f configurationFixture) error {
			_, err := canvases.DeleteCanvas(f.ctx, database.DB(t.Context()), f.canvas)
			return err
		}},
		{"direct staged source", func(t *testing.T, f configurationFixture) error {
			_, err := canvases.PutCanvasStaging(f.ctx, database.DB(t.Context()), f.canvas, []*canvaspb.CanvasRepositoryFileOperation{
				{Path: canvases.CanvasYAMLRepositoryPath, Content: []byte("invalid: source")},
			})
			return err
		}},
		{"template placement", func(t *testing.T, f configurationFixture) error {
			_, err := MaterializeFactoryAppTemplate(f.ctx, f.factory.OrganizationID.String(), &pb.MaterializeFactoryAppTemplateRequest{
				FactoryId: f.factory.ID.String(), AppId: f.canvas.ID.String(), TemplateId: "risk-score",
				InstallParams: map[string]string{"appRepository": "acme/app", "defaultBranch": "main"},
			})
			return err
		}},
		{"manual apply", func(t *testing.T, f configurationFixture) error {
			bundle := f.export(t)
			plan := f.plan(t, bundle)
			_, err := f.apply(bundle, plan.BaseStateToken)
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newConfigurationFixture(t)
			enableManagedConfiguration(t, f)
			before := configurationResourceCounts(t)
			factory, err := models.FindFactory(database.DB(t.Context()), f.factory.OrganizationID, f.factory.ID)
			require.NoError(t, err)
			line, err := f.factory.FindLine(database.DB(t.Context()), f.line.ID)
			require.NoError(t, err)
			canvas, err := models.FindCanvasInTransaction(database.DB(t.Context()), f.factory.OrganizationID, f.canvas.ID)
			require.NoError(t, err)
			requireManagedConfigurationRefusal(t, tc.mutate(t, f))
			require.Equal(t, before, configurationResourceCounts(t))
			afterFactory, err := models.FindFactory(database.DB(t.Context()), f.factory.OrganizationID, f.factory.ID)
			require.NoError(t, err)
			require.Equal(t, factory.Name, afterFactory.Name)
			require.Equal(t, factory.Description, afterFactory.Description)
			afterLine, err := f.factory.FindLine(database.DB(t.Context()), f.line.ID)
			require.NoError(t, err)
			require.Equal(t, line.Stages, afterLine.Stages)
			require.Equal(t, line.ColumnColors, afterLine.ColumnColors)
			afterCanvas, err := models.FindCanvasInTransaction(database.DB(t.Context()), f.factory.OrganizationID, f.canvas.ID)
			require.NoError(t, err)
			require.Equal(t, canvas.Name, afterCanvas.Name)
			require.Equal(t, canvas.Description, afterCanvas.Description)
			require.Equal(t, canvas.ColumnKey, afterCanvas.ColumnKey)
		})
	}
}

func TestFactoryConfigurationManagedAllowsOperationalSettings(t *testing.T) {
	f := newConfigurationFixture(t)
	source := enableManagedConfiguration(t, f)
	db := database.DB(t.Context())
	_, err := UpdateFactory(f.ctx, f.factory.OrganizationID.String(), &pb.UpdateFactoryRequest{
		Id: f.factory.ID.String(), Description: proto.String("Operational description"), HostedSpendBudgetCents: proto.Int64(2000),
	})
	require.NoError(t, err)
	request := &pb.UpdateFactoryLineRequest{
		FactoryId: f.factory.ID.String(), LineId: f.line.ID.String(),
		Steps: serializeFactoryLine(f.line).Steps, ColumnColors: map[string]string{"backlog": "lime"},
	}
	request.Steps[0].MaxParallelism = proto.Int32(17)
	_, err = UpdateFactoryLine(f.ctx, testIntakeDependencies(f.r), f.factory.OrganizationID.String(), request)
	require.NoError(t, err)
	line, err := f.factory.FindLine(db, f.line.ID)
	require.NoError(t, err)
	require.Equal(t, 17, line.Steps[0].EffectiveMaxParallelism())
	require.Equal(t, "lime", line.ColumnColorsValue()["backlog"])
	require.Equal(t, f.line.Stages, line.Stages)
	_, err = ExportFactoryConfiguration(f.ctx, f.factory.OrganizationID.String(), &pb.ExportFactoryConfigurationRequest{FactoryId: f.factory.ID.String()})
	require.NoError(t, err)
	name := "Managed rename"
	_, err = UpdateFactory(f.ctx, f.factory.OrganizationID.String(), &pb.UpdateFactoryRequest{Id: f.factory.ID.String(), Name: &name})
	requireManagedConfigurationRefusal(t, err)
	require.NoError(t, source.Disable(db, time.Now()))
	_, err = UpdateFactory(f.ctx, f.factory.OrganizationID.String(), &pb.UpdateFactoryRequest{Id: f.factory.ID.String(), Name: &name})
	require.NoError(t, err)
}

func TestFactoryConfigurationManagedProtectsAutomationSource(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	agentID := createReadyOnboardingIntegration(t, f.factory.OrganizationID, "claude")
	require.NoError(t, f.factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{AgentIntegrationID: &agentID}))
	require.NoError(t, models.EnableExperimentalFeature(f.factory.OrganizationID, features.FeatureOrganizationBYOK))
	support.AssignOpenSystemTrial(t, f.factory.OrganizationID)
	_, err := models.UpsertOrganizationBYOKModelAllowlist(db, f.factory.OrganizationID, models.UsageProviderAnthropic, datatypes.JSONSlice[string]{"claude-opus-5-5"})
	require.NoError(t, err)
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: testIntakeDependencies(f.r)}}
	const definition = "apiVersion: v2\nkind: Automation\nname: Protected check\ntriggers:\n  - uses: manual\nsteps:\n  - name: Check\n    bash: echo ready\n"
	placement := automations.Placement{OrganizationID: f.factory.OrganizationID, FactoryID: f.factory.ID, Stage: "done"}
	automation, err := service.Create(f.ctx, placement, f.r.User, definition)
	require.NoError(t, err)
	enableManagedConfiguration(t, f)
	_, err = service.Create(f.ctx, placement, f.r.User, strings.ReplaceAll(definition, "Protected check", "New check"))
	requireManagedConfigurationRefusal(t, err)
	_, err = service.Update(f.ctx, f.factory.OrganizationID, automation.ID, f.r.User, strings.ReplaceAll(definition, "echo ready", "echo changed"))
	requireManagedConfigurationRefusal(t, err)
	err = service.Delete(f.ctx, f.factory.OrganizationID, automation.ID)
	requireManagedConfigurationRefusal(t, err)
	after, err := service.Read(f.ctx, f.factory.OrganizationID, automation.ID)
	require.NoError(t, err)
	require.Equal(t, automation, after)
}

func TestFactoryConfigurationManagedRenameRejectsStaleMetadata(t *testing.T) {
	f := newConfigurationFixture(t)
	enableManagedConfiguration(t, f)
	db := database.DB(t.Context())
	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	require.NoError(t, f.factory.LockForUpdate(tx))
	_, err := models.LockCanvasForUpdate(tx, f.factory.OrganizationID, f.canvas.ID)
	require.NoError(t, err)
	newName := "Name from GitHub"
	require.NoError(t, canvases.UpdateCanvasInTransaction(tx, f.canvas, &newName, nil))
	started := make(chan struct{})
	result := make(chan error, 1)
	finished := make(chan struct{})
	t.Cleanup(func() {
		tx.Rollback()
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Error("metadata mutation did not stop")
		}
	})
	go func() {
		defer close(finished)
		close(started)
		_, err := canvases.UpdateCanvas(f.ctx, db, f.canvas, &f.canvas.Name, proto.String("Unrelated metadata"))
		result <- err
	}()
	<-started
	select {
	case err := <-result:
		t.Fatalf("metadata mutation did not wait for the active sync: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	require.NoError(t, tx.Commit().Error)
	select {
	case err := <-result:
		requireManagedConfigurationRefusal(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("metadata mutation did not finish after sync committed")
	}
	current, err := models.FindCanvasInTransaction(db, f.factory.OrganizationID, f.canvas.ID)
	require.NoError(t, err)
	require.Equal(t, newName, current.Name)
	require.Equal(t, f.canvas.Description, current.Description)
}

func TestFactoryConfigurationManagedProtectsAutomationForms(t *testing.T) {
	f := newConfigurationFixture(t)
	deps := testIntakeDependencies(f.r)
	orgID := f.factory.OrganizationID.String()
	intake, err := CreateFactoryIntake(f.ctx, deps, orgID, &pb.CreateFactoryIntakeRequest{
		FactoryId: f.factory.ID.String(), Source: pb.FactoryIntake_SOURCE_GITHUB_ISSUES, SkipInitialImport: true,
	})
	require.NoError(t, err)
	handler, err := CreateFactoryPRFeedbackHandler(f.ctx, deps, orgID, &pb.CreateFactoryPRFeedbackHandlerRequest{
		FactoryId: f.factory.ID.String(), Settings: &pb.FactoryPRFeedbackHandler_Settings{
			Subject: &pb.FactoryPRFeedbackHandler_SubjectSettings{Repository: "acme/app"},
		},
	})
	require.NoError(t, err)
	settings := &pb.FactoryCustomAutomation_Settings{
		StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL,
		Agent:     &pb.FactoryAppTemplateAgent{Component: models.SuperPlaneRunnerComponent},
		Steps:     []*pb.FactoryCustomAutomation_Step{{Name: "Check", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "echo ready"}},
	}
	custom, err := CreateFactoryCustomAutomation(f.ctx, deps, orgID, &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: f.factory.ID.String(), Name: "Protected form", ColumnKey: "done", Settings: settings,
	})
	require.NoError(t, err)
	source := enableManagedConfiguration(t, f)
	// Invalid sources keep ownership until an explicit disable.
	require.NoError(t, database.DB(t.Context()).Model(source).Update("status", models.FactoryConfigurationSyncStatusFailed).Error)
	before := configurationResourceCounts(t)
	checks := []struct {
		name   string
		mutate func() error
	}{
		{"intake pause", func() error {
			_, err := UpdateFactoryIntake(f.ctx, deps, orgID, &pb.UpdateFactoryIntakeRequest{
				FactoryId: f.factory.ID.String(), IntakeId: intake.Intake.Id, Paused: proto.Bool(true), Name: proto.String("Changed intake"),
			})
			return err
		}},
		{"intake removal", func() error {
			_, err := DeleteFactoryIntake(f.ctx, orgID, &pb.DeleteFactoryIntakeRequest{FactoryId: f.factory.ID.String(), IntakeId: intake.Intake.Id})
			return err
		}},
		{"PR feedback settings", func() error {
			_, err := UpdateFactoryPRFeedbackHandler(f.ctx, deps, orgID, &pb.UpdateFactoryPRFeedbackHandlerRequest{
				FactoryId: f.factory.ID.String(), HandlerId: handler.Handler.Id, Name: proto.String("Changed feedback"),
				Settings: handler.Handler.Settings,
			})
			return err
		}},
		{"PR feedback removal", func() error {
			_, err := DeleteFactoryPRFeedbackHandler(f.ctx, orgID, &pb.DeleteFactoryPRFeedbackHandlerRequest{FactoryId: f.factory.ID.String(), HandlerId: handler.Handler.Id})
			return err
		}},
		{"custom settings", func() error {
			_, err := UpdateFactoryCustomAutomation(f.ctx, deps, orgID, &pb.UpdateFactoryCustomAutomationRequest{
				FactoryId: f.factory.ID.String(), AutomationId: custom.CustomAutomation.Automation.Id, Name: "Changed form", Settings: settings,
			})
			return err
		}},
		{"custom creation", func() error {
			_, err := CreateFactoryCustomAutomation(f.ctx, deps, orgID, &pb.CreateFactoryCustomAutomationRequest{
				FactoryId: f.factory.ID.String(), Name: "Added form", ColumnKey: "done", Settings: settings,
			})
			return err
		}},
		{"restored built-in", func() error {
			_, err := CreateFactoryAutomation(f.ctx, deps, orgID, &pb.CreateFactoryAutomationRequest{
				FactoryId: f.factory.ID.String(), TemplateId: models.FactoryAppTemplateBacklogID,
			})
			return err
		}},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			requireManagedConfigurationRefusal(t, check.mutate())
		})
	}
	require.Equal(t, before, configurationResourceCounts(t))
}

func TestFactoryConfigurationManagedRejectsStagingFromBeforeEnable(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	version := resetTestLiveVersion(t, f.canvas)
	_, err := models.UpsertStagedFile(db, f.canvas.ID, f.r.User, version.ID, f.factory.OrganizationID,
		canvases.CanvasYAMLRepositoryPath, "invalid: source")
	require.NoError(t, err)
	enableManagedConfiguration(t, f)
	_, err = canvases.CommitCanvasStaging(f.ctx, db, f.r.Encryptor, f.r.Registry, f.canvas, "Old staged write", "", f.r.AuthService)
	requireManagedConfigurationRefusal(t, err)
	require.Equal(t, version.ID, resetTestLiveVersion(t, f.canvas).ID)
}

func TestFactoryConfigurationManagedPreservesSettingsDuringReset(t *testing.T) {
	f := newConfigurationFixture(t)
	bundle := f.export(t)
	enableManagedConfiguration(t, f)
	_, err := ResetOrganizationBuiltInAutomations(f.ctx, f.factory.OrganizationID, testIntakeDependencies(f.r))
	require.NoError(t, err)
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
}

func TestFactoryConfigurationManagedEnableFencesManualChange(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	require.NoError(t, f.factory.LockForUpdate(tx))
	started := make(chan struct{})
	result := make(chan error, 1)
	finished := make(chan struct{})
	t.Cleanup(func() {
		tx.Rollback()
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Error("manual mutation did not stop")
		}
	})
	go func() {
		defer close(finished)
		close(started)
		_, err := UpdateFactory(f.ctx, f.factory.OrganizationID.String(), &pb.UpdateFactoryRequest{
			Id: f.factory.ID.String(), Name: proto.String("Racing manual change"),
		})
		result <- err
	}()
	<-started
	select {
	case err := <-result:
		t.Fatalf("manual mutation did not wait for the workspace lock: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	source := &models.FactoryConfigurationSource{
		OrganizationID: f.factory.OrganizationID, FactoryID: f.factory.ID, LineID: f.line.ID,
		IntegrationID: uuid.New(), InstallationID: 101, RepositoryID: 201, Repository: "acme/config",
		Branch: "main", ManifestPath: ".superplane/main.yml",
	}
	require.NoError(t, source.SaveConfiguration(tx, time.Now()))
	require.NoError(t, tx.Commit().Error)
	select {
	case err := <-result:
		requireManagedConfigurationRefusal(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("manual mutation did not finish after enable committed")
	}
	current, err := models.FindFactory(db, f.factory.OrganizationID, f.factory.ID)
	require.NoError(t, err)
	require.Equal(t, f.factory.Name, current.Name)
}
