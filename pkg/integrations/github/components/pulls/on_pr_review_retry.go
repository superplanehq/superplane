package pulls

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/datatypes"
)

const retryReviewHook = "retrySubmittedReview"

// Use the signed review identity. GitHub can redeliver the same review under
// a new delivery header, and several reviews can wait on the same node.
func reviewRetryID(ctx core.WebhookRequestContext, data map[string]any) (uuid.UUID, error) {
	if ctx.WorkflowID == "" || ctx.Integration == nil {
		return uuid.Nil, nil
	}
	workflowID, err := uuid.Parse(ctx.WorkflowID)
	if err != nil {
		return uuid.Nil, err
	}
	review, _ := data["review"].(map[string]any)
	id, ok := int64FromJSON(review["id"])
	if !ok {
		return uuid.Nil, nil
	}
	integration := ctx.Integration.ID().String()
	key := fmt.Sprintf("%s:%s:%s:%d", retryReviewHook, ctx.NodeID, integration, id)
	return uuid.NewSHA1(workflowID, []byte(key)), nil
}

func queueReview(ctx core.WebhookRequestContext, id uuid.UUID, repository string, data map[string]any, runAt time.Time) error {
	request := models.CanvasNodeRequest{
		ID: id, WorkflowID: uuid.MustParse(ctx.WorkflowID), NodeID: ctx.NodeID, RunAt: runAt,
		State: models.NodeExecutionRequestStatePending, Type: models.NodeRequestTypeInvokeAction,
		Spec: datatypes.NewJSONType(models.NodeExecutionRequestSpec{
			InvokeAction: &models.InvokeAction{
				ActionName: retryReviewHook,
				Parameters: map[string]any{"integration": ctx.Integration.ID().String(), "data": data, "repository": repository},
			},
		}),
	}
	return request.CreateOnce(common.SetupDB(ctx.HTTP))
}

func (p *OnPRReview) HandleHook(ctx core.TriggerHookContext) (map[string]any, error) {
	if ctx.Name != retryReviewHook {
		return nil, fmt.Errorf("unknown review hook %q", ctx.Name)
	}
	if ctx.Integration == nil || ctx.Parameters["integration"] != ctx.Integration.ID().String() {
		return nil, nil
	}
	config, err := decodePRCommentConfiguration(ctx.Configuration)
	if err != nil {
		return nil, err
	}
	if ctx.Parameters["repository"] != config.Repository {
		return nil, nil
	}
	data, ok := ctx.Parameters["data"].(map[string]any)
	if !ok {
		return nil, errors.New("missing submitted review")
	}
	_, _, err = processSubmittedReview(core.WebhookRequestContext{
		Logger: ctx.Logger, Integration: ctx.Integration, HTTP: ctx.HTTP, Events: ctx.Events,
	}, config, data)
	return nil, err
}

func reviewRateLimit(err error) *core.RetryTriggerHook {
	var primary *github.RateLimitError
	var secondary *github.AbuseRateLimitError
	now := time.Now()
	runAt := now.Add(time.Minute)
	switch {
	case errors.As(err, &primary):
		if primary.Rate.Reset.After(now) {
			runAt = primary.Rate.Reset.Time.Add(time.Second)
		}
	case errors.As(err, &secondary):
		if secondary.RetryAfter != nil && *secondary.RetryAfter > 0 {
			runAt = now.Add(*secondary.RetryAfter)
		}
	default:
		return nil
	}
	return &core.RetryTriggerHook{RunAt: runAt}
}
