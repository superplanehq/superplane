package me

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestCursorUsageSharesOnlyCurrentPlansWithTheWorkspace(t *testing.T) {
	r := support.Setup(t)
	ctx := meContext(r)
	db := database.DB(ctx)
	orgID := r.Organization.ID
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureCursor))
	factory, err := models.CreateFactory(db, orgID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	req := &pb.ListFactoryCursorUsageRequest{FactoryId: factory.ID.String()}
	members := func() map[string]*pb.CursorMemberUsage {
		t.Helper()
		response, err := factories.ListFactoryCursorUsage(ctx, orgID.String(), req)
		require.NoError(t, err)
		byID := map[string]*pb.CursorMemberUsage{}
		for _, member := range response.Members {
			byID[member.UserId] = member
		}
		return byID
	}

	connectCursorCatalogMember(t, r, r.User)
	other := support.CreateUser(t, r, orgID)
	connection := connectCursorCatalogMember(t, r, other.ID)
	otherCtx := cursorCatalogMemberContext(ctx, orgID, other.ID)
	service := NewCursorUsage(r.Encryptor)
	end := time.Now().Add(time.Hour).Truncate(time.Millisecond)
	service.readPlan = func(context.Context, string, string) (*cursor.PlanUsage, error) {
		return &cursor.PlanUsage{GrokModelsUsedPercent: new(0.0), OtherModelsUsedPercent: new(42.5), PeriodEnd: end}, nil
	}
	personal, err := service.Describe(otherCtx)
	require.NoError(t, err)
	require.Equal(t, new(0.0), personal.GrokModelsUsedPercent)
	require.Equal(t, new(42.5), personal.OtherModelsUsedPercent)
	plans := members()
	require.Len(t, plans, 2)
	require.Nil(t, plans[r.User.String()].PlanUsedPercent)
	member := plans[other.ID.String()]
	require.Equal(t, other.Name, member.DisplayName)
	require.Equal(t, other.GetEmail(), member.Email)
	require.Nil(t, member.PlanUsedPercent)
	require.Equal(t, personal.GrokModelsUsedPercent, member.GrokModelsUsedPercent)
	require.Equal(t, personal.OtherModelsUsedPercent, member.OtherModelsUsedPercent)
	require.True(t, end.Equal(member.PlanPeriodEnd.AsTime()))
	require.NotNil(t, member.ObservedAt)
	logins := NewCursorLogins()
	status, err := logins.Describe(otherCtx)
	require.NoError(t, err)
	require.NotNil(t, status.Usage)
	require.Equal(t, personal.GrokModelsUsedPercent, status.Usage.GrokModelsUsedPercent)
	require.Equal(t, personal.OtherModelsUsedPercent, status.Usage.OtherModelsUsedPercent)
	require.True(t, end.Equal(status.Usage.PlanPeriodEnd.AsTime()))

	// An older API instance can replace the credential without clearing usage.
	current, err := models.FindCursorConnection(db, orgID, other.ID)
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).UpdateColumn("credential_ciphertext", []byte("replacement")).Error)
	usage, err := models.ListCursorMemberUsage(db, orgID)
	require.NoError(t, err)
	for _, plan := range usage {
		require.Nil(t, plan.PlanUsedPercent)
		require.Nil(t, plan.PlanPeriodEnd)
		require.Nil(t, plan.UsageObservedAt)
	}
	require.Len(t, usage, 2)
	require.NoError(t, db.Model(connection).UpdateColumn("credential_ciphertext", current.CredentialCiphertext).Error)

	// A billing period can end before the member checks usage again.
	require.NoError(t, db.Model(connection).UpdateColumn("plan_period_end", time.Now().Add(-time.Minute)).Error)
	expired := members()[other.ID.String()]
	require.NotNil(t, expired)
	require.Nil(t, expired.PlanUsedPercent)
	require.Nil(t, expired.GrokModelsUsedPercent)
	require.Nil(t, expired.OtherModelsUsedPercent)
	require.Nil(t, expired.PlanPeriodEnd)
	require.Nil(t, expired.ObservedAt)
	status, err = logins.Describe(otherCtx)
	require.NoError(t, err)
	require.Nil(t, status.Usage)

	// An older API instance can update the aggregate after the billing period ends.
	nextEnd := end.Add(time.Hour)
	require.NoError(t, db.Model(connection).UpdateColumns(map[string]any{
		"plan_used_percent": 10.0,
		"plan_period_end":   nextEnd,
		"usage_observed_at": time.Now(),
	}).Error)
	legacy := members()[other.ID.String()]
	require.Equal(t, new(10.0), legacy.PlanUsedPercent)
	require.True(t, nextEnd.Equal(legacy.PlanPeriodEnd.AsTime()))
	require.Nil(t, legacy.GrokModelsUsedPercent)
	require.Nil(t, legacy.OtherModelsUsedPercent)
	status, err = logins.Describe(otherCtx)
	require.NoError(t, err)
	require.NotNil(t, status.Usage)
	require.Equal(t, new(10.0), status.Usage.PlanUsedPercent)
	require.Nil(t, status.Usage.GrokModelsUsedPercent)
	require.Nil(t, status.Usage.OtherModelsUsedPercent)

	// A fresh total-only reading must replace both previous allowances.
	service.readPlan = func(context.Context, string, string) (*cursor.PlanUsage, error) {
		return &cursor.PlanUsage{PercentUsed: new(0.0), PeriodEnd: end}, nil
	}
	_, err = service.Describe(otherCtx)
	require.NoError(t, err)
	overall := members()[other.ID.String()]
	require.Equal(t, new(0.0), overall.PlanUsedPercent)
	require.Nil(t, overall.GrokModelsUsedPercent)
	require.Nil(t, overall.OtherModelsUsedPercent)

	// A connection updated by an older API can still have the previous account's usage.
	require.NoError(t, db.Model(connection).UpdateColumn("usage_credential_version", []byte("previous")).Error)
	status, err = logins.Describe(otherCtx)
	require.NoError(t, err)
	require.Nil(t, status.Usage)

	// A delayed response for the old account must not populate a new connection.
	service.readPlan = func(context.Context, string, string) (*cursor.PlanUsage, error) {
		require.NoError(t, connection.Disconnect(db, time.Now()))
		require.Len(t, members(), 1)
		login, started, err := models.BeginCursorLogin(db, orgID, other.ID, time.Now())
		require.NoError(t, err)
		require.True(t, started)
		require.NoError(t, login.CompleteLogin(db, []byte("another-account"), end, time.Now()))
		return &cursor.PlanUsage{PercentUsed: new(80.0), PeriodEnd: end}, nil
	}
	stale, err := service.Describe(otherCtx)
	require.NoError(t, err)
	require.Nil(t, stale.PlanUsedPercent)
	require.Nil(t, stale.PlanPeriodEnd)
	reconnected := members()[other.ID.String()]
	require.NotNil(t, reconnected)
	require.Nil(t, reconnected.PlanUsedPercent)
	require.Nil(t, reconnected.ObservedAt)

	foreign, err := models.CreateOrganization(support.RandomName("foreign"), "")
	require.NoError(t, err)
	require.NoError(t, models.EnableExperimentalFeature(foreign.ID, features.FeatureCursor))
	_, err = factories.ListFactoryCursorUsage(ctx, foreign.ID.String(), req)
	require.Error(t, err)
	support.SetHostedDefaultModel(t, "hosted-model")
	require.NoError(t, models.DisableExperimentalFeature(orgID, features.FeatureCursor))
	_, err = factories.ListFactoryCursorUsage(ctx, orgID.String(), req)
	require.ErrorIs(t, err, models.ErrCursorFeatureDisabled)
}

func TestCursorUsageReadsOnlyTheCurrentMembersActivePlan(t *testing.T) {
	r := support.Setup(t)
	ctx := meContext(r)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
	connectCursorCatalogMember(t, r, r.User)
	other := support.CreateUser(t, r, r.Organization.ID)
	connectCursorCatalogMember(t, r, other.ID)
	service := NewCursorUsage(r.Encryptor)
	end := time.Now().Add(time.Hour)
	calls := 0
	service.readPlan = func(_ context.Context, _, key string) (*cursor.PlanUsage, error) {
		calls++
		require.Equal(t, cursorFixtureCredential+"-"+r.User.String(), key)
		return &cursor.PlanUsage{PercentUsed: new(0.0), PeriodEnd: end}, nil
	}
	usage, err := service.Describe(ctx)
	require.NoError(t, err)
	require.NotNil(t, usage.PlanUsedPercent)
	require.Zero(t, *usage.PlanUsedPercent)
	require.Equal(t, end.UTC(), usage.PlanPeriodEnd.AsTime())

	support.SetHostedDefaultModel(t, "hosted-model")
	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
	usage, err = service.Describe(ctx)
	require.NoError(t, err)
	require.Nil(t, usage.PlanUsedPercent)
	require.Nil(t, usage.PlanPeriodEnd)
	require.Equal(t, 1, calls)
}

func TestCursorUsageKeepsOnlyTheLatestMembersFailureWhenTheProviderIsUnavailable(t *testing.T) {
	r := support.Setup(t)
	service := NewCursorUsage(r.Encryptor)
	ctx := meContext(r)
	db := database.DB(ctx)
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas, node := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "usage", "start")
	other := support.CreateUser(t, r, r.Organization.ID)
	now := time.Now().UTC()
	record := func(member uuid.UUID, age time.Duration, reason string) {
		t.Helper()
		run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, node, models.CanvasRunStateFinished, models.CanvasRunResultPassed)
		require.NoError(t, err)
		at := now.Add(-age)
		execution := models.CanvasNodeExecution{
			WorkflowID: canvas.ID, NodeID: node, RunID: run.ID, State: models.CanvasNodeExecutionStateFinished,
			CreatedAt: &at, UpdatedAt: &at,
			Metadata: datatypes.NewJSONType(map[string]any{
				models.CursorFundingOwnerKey: member.String(), models.CursorResultKey: models.CursorExecutionResult{FailureReason: reason},
			}),
		}
		require.NoError(t, db.Omit("RootEventID", "EventID").Create(&execution).Error)
	}

	// An older failure and another member's latest failure must not prompt recovery.
	record(r.User, 31*24*time.Hour, "cursor_retry")
	record(other.ID, time.Minute, "cursor_connection")
	usage, err := service.Describe(ctx)
	require.NoError(t, err)
	require.Empty(t, usage.LastFailureReason)

	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
	connectCursorCatalogMember(t, r, r.User)
	service.readPlan = func(context.Context, string, string) (*cursor.PlanUsage, error) {
		return nil, cursor.ErrRateLimited
	}
	record(r.User, 2*time.Hour, "cursor_quota")
	usage, err = service.Describe(ctx)
	require.NoError(t, err)
	require.Nil(t, usage.PlanUsedPercent)
	require.Equal(t, "cursor_quota", usage.LastFailureReason)

	record(r.User, time.Hour, "")
	usage, err = service.Describe(ctx)
	require.NoError(t, err)
	require.Empty(t, usage.LastFailureReason)
}
