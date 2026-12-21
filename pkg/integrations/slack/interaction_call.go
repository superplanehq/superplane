package slack

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/core"
)

func (*WaitForButtonClick) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{
		Description:               "Post a message with buttons and return an operation ID. Use getInteraction to check the result.",
		OutputSchema:              operationSchema(),
		RequiresExecutionDeadline: true,
	}
}

func (*WaitForButtonClick) Call(ctx core.ActionCallContext) (any, error) {
	var input WaitForButtonClickConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &input); err != nil || validateButtons(input.Buttons) != nil {
		return nil, actionInputError("Enter one to four buttons with names and distinct values.")
	}
	timeout := time.Hour
	if raw, set := ctx.Configuration.(map[string]any)["timeout"]; set {
		seconds, err := strconv.ParseInt(fmt.Sprint(raw), 10, 32)
		if err != nil || seconds <= 0 {
			return nil, actionInputError("Enter a positive whole number of seconds.")
		}
		timeout = time.Duration(seconds) * time.Second
	}
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	store, op, err := newOperation(ctx, interactionKind, timeout)
	if err != nil {
		return nil, err
	}
	for _, button := range input.Buttons {
		if strings.TrimSpace(button.Name) == "" || strings.TrimSpace(button.Value) == "" || utf8.RuneCountInString(button.Name) > 75 || utf8.RuneCountInString(button.Value) > 2000 {
			return nil, actionInputError("Enter a name of up to 75 characters and a value of up to 2000 characters for each button.")
		}
		op.Values = append(op.Values, button.Value)
	}
	if err := createOperation(store, op); err != nil {
		return nil, err
	}
	response, postErr := client.PostMessage(buttonMessage(input, func(i int) string {
		return buttonPrefix + op.OperationID.String() + ":" + strconv.Itoa(i)
	}))
	return changeOperation(store, op.OperationID, interactionKind, ctx.Execution, func(saved *operation) (bool, error) {
		if saved.State != pending {
			return false, nil
		}
		click := saved.EarlyClick
		saved.EarlyClick = nil
		if postErr != nil || response.Channel == "" || response.TS == "" {
			saved.State, saved.Failure = failed, operationFailure("message_post_unconfirmed", postErr)
			return true, nil
		}
		saved.Channel, saved.TS = response.Channel, response.TS
		if click != nil && click.Channel == saved.Channel && click.TS == saved.TS {
			saved.completeClick(*click)
		}
		return true, nil
	})
}

type buttonClick struct {
	Channel, TS, Value, User, At string
}

func (op *operation) completeClick(click buttonClick) {
	op.State, op.Value, op.ClickedBy, op.ClickedAt = completed, click.Value, click.User, click.At
}

func completeRunnerInteraction(ctx core.HTTPRequestContext, action InteractionAction, click buttonClick) error {
	ref := strings.TrimPrefix(action.ActionID, buttonPrefix)
	rawID, rawIndex, found := strings.Cut(ref, ":")
	id, idErr := uuid.Parse(rawID)
	index, indexErr := strconv.Atoi(rawIndex)
	if !found || idErr != nil || indexErr != nil || index < 0 || click.Channel == "" || click.TS == "" || click.User == "" {
		return nil
	}
	store, err := publicationStore(ctx.Integration)
	if err != nil {
		return err
	}
	_, err = changeOperation(store, id, interactionKind, nil, func(op *operation) (bool, error) {
		if op.State != pending || index >= len(op.Values) || op.Values[index] != action.Value {
			return false, nil
		}
		if op.Channel == "" && op.EarlyClick == nil {
			// Slack can deliver the click before the post response reaches us.
			// Do not accept it until that response confirms the channel and timestamp.
			op.EarlyClick = &click
			return true, nil
		}
		if op.Channel != click.Channel || op.TS != click.TS {
			return false, nil
		}
		op.completeClick(click)
		return true, nil
	})
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
		return nil
	}
	return err
}
