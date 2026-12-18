package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
)

const (
	TaskChatTokenPurpose           = "task_chat"
	EnvSuperplaneTaskChatID        = "SUPERPLANE_TASK_CHAT_ID"
	EnvSuperplaneConversationToken = "SUPERPLANE_CONVERSATION_TOKEN"
	EnvSuperplaneConversationWait  = "SUPERPLANE_CONVERSATION_WAIT_PATH"
	taskChatWaitPath               = "/api/v1/runner/task-chats/wait"
)

type TaskChatScope struct {
	OrganizationID uuid.UUID
	FactoryID      uuid.UUID
	ChatID         uuid.UUID
	CanvasRunID    uuid.UUID
}

func HasTaskChatToken(environment []TaskEnvironmentVariable) bool {
	for _, item := range environment {
		if item.Name == EnvSuperplaneTaskChatID && strings.TrimSpace(item.Value) != "" {
			return true
		}
	}
	return false
}

func HasConversationWait(environment []TaskEnvironmentVariable) bool {
	return HasPlanningSessionToken(environment) || HasTaskChatToken(environment)
}

func MintTaskChatToken(signer *jwt.Signer, scope TaskChatScope, ttl time.Duration) (string, error) {
	if signer == nil {
		return "", fmt.Errorf("jwt signer is required")
	}
	if ttl <= 0 {
		ttl = time.Duration(DefaultExecutionTimeoutSeconds) * time.Second
	}
	if scope.OrganizationID == uuid.Nil || scope.FactoryID == uuid.Nil || scope.ChatID == uuid.Nil || scope.CanvasRunID == uuid.Nil {
		return "", fmt.Errorf("task chat scope is incomplete")
	}
	return signer.GenerateWithClaims(ttl, map[string]string{
		"purpose":       TaskChatTokenPurpose,
		"org_id":        scope.OrganizationID.String(),
		"factory_id":    scope.FactoryID.String(),
		"chat_id":       scope.ChatID.String(),
		"canvas_run_id": scope.CanvasRunID.String(),
	})
}

func ParseTaskChatToken(signer *jwt.Signer, token string) (*TaskChatScope, error) {
	if signer == nil {
		return nil, fmt.Errorf("jwt signer is required")
	}
	claims, err := signer.ValidateAndGetClaims(token)
	if err != nil {
		return nil, err
	}
	purpose, _ := claims["purpose"].(string)
	if purpose != TaskChatTokenPurpose {
		return nil, fmt.Errorf("invalid task chat token purpose")
	}
	scope := TaskChatScope{}
	scope.OrganizationID, err = parsePlanningClaimUUID(claims, "org_id")
	if err != nil {
		return nil, err
	}
	scope.FactoryID, err = parsePlanningClaimUUID(claims, "factory_id")
	if err != nil {
		return nil, err
	}
	scope.ChatID, err = parsePlanningClaimUUID(claims, "chat_id")
	if err != nil {
		return nil, err
	}
	scope.CanvasRunID, err = parsePlanningClaimUUID(claims, "canvas_run_id")
	if err != nil {
		return nil, err
	}
	return &scope, nil
}

// AttachTaskChatEnv gives an assistant run a wait token. Other runs are unchanged.
func AttachTaskChatEnv(ctx core.ExecutionContext, environment []TaskEnvironmentVariable, timeoutSeconds int) ([]TaskEnvironmentVariable, error) {
	if ctx.RunID == uuid.Nil {
		return environment, nil
	}
	chat, err := models.FindTaskChatByRun(database.DB(context.Background()), ctx.RunID)
	if errors.Is(err, models.ErrTaskChatNotFound) {
		return environment, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find assistant task chat: %w", err)
	}
	baseURL := RunnerSuperplaneBaseURL(ctx.BaseURL)
	secret := strings.TrimSpace(os.Getenv("JWT_SECRET"))
	if baseURL == "" || secret == "" || chat.CanvasRunID == nil {
		return nil, errors.New("assistant task chat credentials are unavailable")
	}
	signer := jwt.NewSigner(secret)
	ttl := time.Duration(timeoutSeconds) * time.Second
	token, err := MintTaskChatToken(signer, TaskChatScope{
		OrganizationID: chat.OrganizationID,
		FactoryID:      chat.FactoryID,
		ChatID:         chat.ID,
		CanvasRunID:    *chat.CanvasRunID,
	}, ttl)
	if err != nil {
		return nil, fmt.Errorf("mint assistant task chat token: %w", err)
	}
	return append(environment,
		TaskEnvironmentVariable{Name: EnvSuperplaneTaskChatID, Value: chat.ID.String()},
		TaskEnvironmentVariable{Name: EnvSuperplaneConversationToken, Value: token},
		TaskEnvironmentVariable{Name: EnvSuperplaneConversationWait, Value: taskChatWaitPath},
	), nil
}
