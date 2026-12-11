package me

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/components/runner/claude"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/me"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
)

// DescribeClaudeConnection returns the caller's own Claude connection. It also
// ends a sign-in whose runner task stopped without a token.
func DescribeClaudeConnection(ctx context.Context, encryptor crypto.Encryptor) (*pb.DescribeClaudeConnectionResponse, error) {
	orgID, callerID, err := claudeCaller(ctx)
	if err != nil {
		return nil, err
	}
	var connection *models.FactoryClaudeConnection
	eligible := true
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := models.ActiveClaudeMember(tx, orgID, callerID); err != nil {
			if claudeIneligible(err) {
				eligible = false
				return nil
			}
			return err
		}
		eligible, err = models.OrganizationHasExperimentalFeatures(tx, orgID, features.FeatureClaudeCodeBYOS)
		if err != nil {
			return err
		}
		connection, err = models.LockClaudeConnection(tx, orgID, callerID)
		if errors.Is(err, models.ErrClaudeConnectionNotFound) {
			connection = nil
			return nil
		}
		if err != nil {
			return err
		}
		return reconcileClaudeLogin(tx, encryptor, connection, time.Now())
	})
	if err != nil {
		return nil, claudeErrorToStatus(err, "failed to describe the Claude connection")
	}
	return &pb.DescribeClaudeConnectionResponse{Connection: SerializeClaudeConnection(connection, eligible, time.Now())}, nil
}

// StartClaudeConnection starts a runner task that runs `claude setup-token`.
// A new start replaces a sign-in that still waits for its code.
func StartClaudeConnection(ctx context.Context, encryptor crypto.Encryptor, refreshCatalog bool) (*pb.StartClaudeConnectionResponse, error) {
	orgID, callerID, err := claudeCaller(ctx)
	if err != nil {
		return nil, err
	}
	var connection *models.FactoryClaudeConnection
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := models.ActiveClaudeMember(tx, orgID, callerID); err != nil {
			return err
		}
		if err := models.RequireClaudeCodeBYOS(tx, orgID); err != nil {
			return err
		}
		if encryptor == nil {
			return grpcerrors.Internal(errors.New("encryptor is required"), "Claude sign-in is not configured")
		}
		secret := strings.TrimSpace(os.Getenv("JWT_SECRET"))
		if secret == "" {
			return grpcerrors.Internal(errors.New("jwt secret is empty"), "Claude sign-in is not configured")
		}
		baseURL := runner.RunnerSuperplaneBaseURL("")
		if baseURL == "" {
			return grpcerrors.Internal(errors.New("base url is empty"), "Claude sign-in is not configured")
		}
		now := time.Now()
		connection, err = models.FindOrCreateClaudeConnection(tx, orgID, callerID, now)
		if err != nil {
			return err
		}
		if err := reconcileClaudeLogin(tx, encryptor, connection, now); err != nil {
			return err
		}
		taskID := uuid.New()
		purpose := runner.ClaudeSubscriptionLoginPurpose
		var generation int64
		if refreshCatalog {
			if connection.CatalogTaskID != nil {
				return nil
			}
			if err := connection.StartCatalog(tx, taskID); err != nil {
				return err
			}
			purpose = runner.ClaudeSubscriptionCatalogPurpose
			generation = connection.CredentialVersion
		} else {
			previous, err := connection.BeginLogin(tx, taskID, now)
			if err != nil {
				return err
			}
			if previous != nil {
				if err := cancelClaudeLoginTask(tx, encryptor, orgID, *previous); err != nil {
					return err
				}
			}
			generation = connection.LoginGeneration
		}
		token, err := runner.MintClaudeSubscriptionToken(jwt.NewSigner(secret), runner.ClaudeSubscriptionScope{
			Purpose:        purpose,
			OrganizationID: orgID,
			ConnectionID:   connection.ID,
			TaskID:         taskID,
			Generation:     generation,
		}, models.ClaudeLoginTimeout)
		if err != nil {
			return err
		}
		return createClaudeConnectionTask(tx, encryptor, orgID, taskID, token, baseURL, refreshCatalog)
	})
	if err != nil {
		return nil, claudeErrorToStatus(err, "failed to start Claude sign-in")
	}
	_ = messages.PublishOrganizationClaudeConnectionUpdated(database.DB(ctx), orgID)
	return &pb.StartClaudeConnectionResponse{Connection: SerializeClaudeConnection(connection, true, time.Now())}, nil
}

// SubmitClaudeConnectionCode stores the pasted code for the caller's own
// sign-in task. Only that task's runner token can read it, once.
func SubmitClaudeConnectionCode(ctx context.Context, encryptor crypto.Encryptor, rawCode string) (*pb.SubmitClaudeConnectionCodeResponse, error) {
	orgID, callerID, err := claudeCaller(ctx)
	if err != nil {
		return nil, err
	}
	var connection *models.FactoryClaudeConnection
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := models.ActiveClaudeMember(tx, orgID, callerID); err != nil {
			return err
		}
		if err := models.RequireClaudeCodeBYOS(tx, orgID); err != nil {
			return err
		}
		code, err := runner.NormalizeClaudeAuthorizeCode(rawCode)
		if err != nil {
			return grpcerrors.InvalidArgument(err, err.Error())
		}
		if encryptor == nil {
			return grpcerrors.Internal(errors.New("encryptor is required"), "Claude sign-in is not configured")
		}
		connection, err = models.LockClaudeConnection(tx, orgID, callerID)
		if errors.Is(err, models.ErrClaudeConnectionNotFound) {
			return models.ErrClaudeCodeNotExpected
		}
		if err != nil {
			return err
		}
		now := time.Now()
		if err := reconcileClaudeLogin(tx, encryptor, connection, now); err != nil {
			return err
		}
		if !connection.LoginActive() || connection.AuthorizeURL == "" {
			return models.ErrClaudeCodeNotExpected
		}
		ciphertext, err := encryptor.Encrypt(ctx, []byte(code), []byte(connection.ID.String()))
		if err != nil {
			return err
		}
		return connection.SubmitCode(tx, ciphertext, now)
	})
	if err != nil {
		return nil, claudeErrorToStatus(err, "failed to submit the Claude code")
	}
	return &pb.SubmitClaudeConnectionCodeResponse{Connection: SerializeClaudeConnection(connection, true, time.Now())}, nil
}

func CancelClaudeConnection(ctx context.Context, encryptor crypto.Encryptor) (*pb.CancelClaudeConnectionResponse, error) {
	orgID, callerID, err := claudeCaller(ctx)
	if err != nil {
		return nil, err
	}
	var connection *models.FactoryClaudeConnection
	var eligible bool
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := models.ActiveClaudeMember(tx, orgID, callerID); err != nil {
			return err
		}
		eligible, err = models.OrganizationHasExperimentalFeatures(tx, orgID, features.FeatureClaudeCodeBYOS)
		if err != nil {
			return err
		}
		connection, err = models.LockClaudeConnection(tx, orgID, callerID)
		if errors.Is(err, models.ErrClaudeConnectionNotFound) {
			connection = nil
			return nil
		}
		if err != nil {
			return err
		}
		taskID, err := connection.CancelLogin(tx, time.Now())
		if err != nil || taskID == nil {
			return err
		}
		return cancelClaudeLoginTask(tx, encryptor, orgID, *taskID)
	})
	if err != nil {
		return nil, claudeErrorToStatus(err, "failed to cancel Claude sign-in")
	}
	_ = messages.PublishOrganizationClaudeConnectionUpdated(database.DB(ctx), orgID)
	return &pb.CancelClaudeConnectionResponse{Connection: SerializeClaudeConnection(connection, eligible, time.Now())}, nil
}

// DisconnectClaudeConnection removes the caller's token once active runs finish.
func DisconnectClaudeConnection(ctx context.Context, encryptor crypto.Encryptor) (*pb.DisconnectClaudeConnectionResponse, error) {
	orgID, callerID, err := claudeCaller(ctx)
	if err != nil {
		return nil, err
	}
	var connection *models.FactoryClaudeConnection
	var eligible bool
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := models.ActiveClaudeConnectionOwner(tx, orgID, callerID); err != nil {
			return err
		}
		eligible, err = models.OrganizationHasExperimentalFeatures(tx, orgID, features.FeatureFactories, features.FeatureClaudeCodeBYOS)
		if err != nil {
			return err
		}
		connection, err = models.LockClaudeConnection(tx, orgID, callerID)
		if errors.Is(err, models.ErrClaudeConnectionNotFound) {
			connection = nil
			return nil
		}
		if err != nil {
			return err
		}
		taskID, err := connection.Disconnect(tx, time.Now())
		if err != nil || taskID == nil {
			return err
		}
		return cancelClaudeLoginTask(tx, encryptor, orgID, *taskID)
	})
	if err != nil {
		return nil, claudeErrorToStatus(err, "failed to disconnect Claude")
	}
	_ = messages.PublishOrganizationClaudeConnectionUpdated(database.DB(ctx), orgID)
	return &pb.DisconnectClaudeConnectionResponse{Connection: SerializeClaudeConnection(connection, eligible, time.Now())}, nil
}

// SerializeClaudeConnection never includes the token or a submitted code.
func SerializeClaudeConnection(connection *models.FactoryClaudeConnection, eligible bool, now time.Time) *pb.ClaudeConnection {
	view := &pb.ClaudeConnection{Status: models.ClaudeConnectionStatusDisconnected, Eligible: eligible}
	if connection == nil {
		return view
	}
	view.Id = connection.ID.String()
	view.Status = connection.Status
	if connection.Status == models.ClaudeConnectionStatusReady && connection.Expired(now) {
		view.Status = models.ClaudeConnectionStatusReconnectRequired
	}
	view.Error = connection.LoginError
	if view.Error == "Claude Code could not load the available models. Refresh models to try again." {
		view.Error = models.ClaudeCatalogLoadErrorMessage
	}
	view.AccountLabel = connection.AccountLabel
	view.CodeSubmitted = connection.CodeSubmitted()
	if connection.LoginTaskID != nil {
		view.ActiveTaskId = connection.LoginTaskID.String()
	}
	if connection.ConnectedAt != nil {
		view.ConnectedAt = timestamppb.New(*connection.ConnectedAt)
	}
	if connection.ExpiresAt != nil {
		view.ExpiresAt = timestamppb.New(*connection.ExpiresAt)
	}
	if !eligible {
		return view
	}
	if connection.CatalogTaskID != nil {
		view.ActiveTaskId = connection.CatalogTaskID.String()
	}
	if connection.CatalogLoadedAt != nil {
		view.ModelsLoadedAt = timestamppb.New(*connection.CatalogLoadedAt)
	}
	choices := connection.CatalogModelChoices()
	view.ModelNames = make(map[string]string, len(choices))
	for _, model := range choices {
		view.ModelNames[model.ID] = model.DisplayName
	}
	view.AuthorizeUrl = connection.AuthorizeURL
	if connection.UsageObservedAt != nil {
		view.UsageObservedAt = timestamppb.New(*connection.UsageObservedAt)
	}
	for _, window := range connection.UsageWindows {
		view.Usage = append(view.Usage, actions.SerializeClaudeUsageWindow(window))
	}
	view.AvailableModels = actions.ClaudeModelIDs(choices)
	return view
}

func createClaudeConnectionTask(tx *gorm.DB, encryptor crypto.Encryptor, organizationID, taskID uuid.UUID, token, baseURL string, refreshCatalog bool) error {
	name, command := "Sign in to Claude", "login"
	if refreshCatalog {
		name, command = "Refresh Claude models", "refresh-models"
	}
	tasks := contexts.NewRunnerTaskContext(tx, encryptor, organizationID)
	_, err := runner.CreateTask(tasks, runner.CreateTaskParams{
		TaskID:      taskID.String(),
		MachineType: runner.MachineTypeE1LargeAMD64,
		Commands: []runner.TaskCommand{{
			Name:    name,
			Command: `node "$SUPERPLANE_TASK_DIR/claude_subscription.js" ` + command,
			Kind:    runner.LiveLogKindSetup,
		}},
		Files: []runner.TaskFile{{
			Path:    "claude_subscription.js",
			Content: claude.SubscriptionScript(),
			Mode:    "0644",
		}},
		Environment: []runner.TaskEnvironmentVariable{
			{Name: runner.EnvClaudeSubscriptionToken, Value: token},
			{Name: runner.EnvSuperplaneBaseURL, Value: baseURL},
		},
		ExecutionMode:  runner.ExecutionModeHost,
		TimeoutSeconds: int(models.ClaudeLoginTimeout / time.Second),
	})
	return err
}

func cancelClaudeLoginTask(tx *gorm.DB, encryptor crypto.Encryptor, organizationID, taskID uuid.UUID) error {
	tasks := contexts.NewRunnerTaskContext(tx, encryptor, organizationID)
	err := tasks.RequestCancel(taskID.String())
	if err != nil && !errors.Is(err, models.ErrRunnerTaskNotFound) {
		return err
	}
	return nil
}

// reconcileClaudeLogin ends a sign-in whose task stopped or timed out.
func reconcileClaudeLogin(tx *gorm.DB, encryptor crypto.Encryptor, connection *models.FactoryClaudeConnection, now time.Time) error {
	taskID := connection.LoginTaskID
	if connection.CatalogTaskID != nil {
		taskID = connection.CatalogTaskID
	}
	if taskID == nil {
		return nil
	}
	task, err := models.FindRunnerTask(tx, *taskID)
	terminal := errors.Is(err, models.ErrRunnerTaskNotFound)
	if err != nil && !terminal {
		return err
	}
	if err == nil {
		terminal = task.IsTerminal()
	}
	if connection.CatalogTaskID != nil {
		expired := !terminal && now.After(task.CreatedAt.Add(models.ClaudeLoginTimeout))
		if !terminal && !expired {
			return nil
		}
		if expired {
			if err := cancelClaudeLoginTask(tx, encryptor, connection.OrganizationID, *taskID); err != nil {
				return err
			}
		}
		return connection.FinishCatalog(tx, nil, now)
	}
	expired := connection.LoginExpired(now)
	if err := connection.ReconcileLogin(tx, terminal, now); err != nil {
		return err
	}
	if expired && !terminal {
		return cancelClaudeLoginTask(tx, encryptor, connection.OrganizationID, *taskID)
	}
	return nil
}

func claudeCaller(ctx context.Context) (uuid.UUID, uuid.UUID, error) {
	orgID, err := currentOrganizationID(ctx)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	userID, err := currentUserID(ctx)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	return orgID, userID, nil
}

func claudeIneligible(err error) bool {
	return errors.Is(err, models.ErrClaudeConnectionNotEligible) || errors.Is(err, models.ErrClaudeConnectionUnavailable)
}

func claudeErrorToStatus(err error, internalMessage string) error {
	if _, _, ok := grpcerrors.HandlerStatus(err); ok {
		return err
	}
	switch {
	case errors.Is(err, billing.ErrHostedCreditEmpty):
		return grpcerrors.FailedPrecondition(err, models.SuperPlaneRunnerNoCreditMessage+" Add hosted credit to continue.")
	case errors.Is(err, models.ErrClaudeConnectionNotReady), errors.Is(err, models.ErrClaudeConnectionActive), errors.Is(err, models.ErrClaudeConnectionUnavailable):
		return grpcerrors.FailedPrecondition(err, err.Error())
	case errors.Is(err, models.ErrClaudeConnectionNotEligible), errors.Is(err, models.ErrClaudeCodeBYOSDisabled):
		return grpcerrors.PermissionDenied(err, err.Error())
	case errors.Is(err, models.ErrClaudeConnectionBusy):
		return grpcerrors.Conflict(err, "Claude is verifying your code. Wait for sign-in to finish.")
	case errors.Is(err, models.ErrClaudeCodeNotExpected), errors.Is(err, models.ErrClaudeConnectionStale):
		return grpcerrors.FailedPrecondition(err, err.Error())
	default:
		return grpcerrors.Internal(err, internalMessage)
	}
}
