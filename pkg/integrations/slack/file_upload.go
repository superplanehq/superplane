package slack

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

const (
	maxFileBytes                = 128 << 10
	uploadCompletionUnconfirmed = "upload_completion_unconfirmed"
	// Allow more time than the runner action's request and storage timeouts.
	uploadCompletionClaimTimeout = 2 * time.Minute
)

func uploadFields() []configuration.Field {
	return []configuration.Field{
		textField("filename", "File name", true),
		textField("contentBase64", "Base64 file content", true),
		numberField("length", "Decoded byte count", true, 1, maxFileBytes),
	}
}

func uploadFile(ctx core.ActionCallContext) (any, error) {
	var input struct{ Filename, ContentBase64 string }
	values := ctx.Configuration.(map[string]any)
	if err := mapstructure.Decode(values, &input); err != nil || strings.ContainsAny(input.Filename, "/\\\r\n\x00") {
		return nil, actionInputError("Enter a file name without path separators.")
	}
	length, err := strconv.Atoi(fmt.Sprint(values["length"]))
	if err != nil || length < 1 || length > maxFileBytes || len(input.ContentBase64) > base64.StdEncoding.EncodedLen(maxFileBytes) {
		return nil, actionInputError("Enter a file length from 1 to 131072 bytes.")
	}
	content, err := base64.StdEncoding.Strict().DecodeString(input.ContentBase64)
	if err != nil || len(content) != length {
		return nil, actionInputError("Enter Base64 content that matches the declared byte count.")
	}
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	store, op, err := newOperation(ctx, uploadKind, time.Hour)
	if err != nil {
		return nil, err
	}
	if err := createOperation(store, op); err != nil {
		return nil, err
	}
	fileID, stage, uploadErr := client.uploadBytes(input.Filename, content)
	return changeOperation(store, op.OperationID, uploadKind, ctx.Execution, func(saved *operation) (bool, error) {
		if saved.State != pending {
			return false, nil
		}
		saved.FileID = fileID
		if uploadErr != nil {
			saved.State, saved.Failure = failed, operationFailure(stage, uploadErr)
		}
		return true, nil
	})
}

func (c *Client) uploadBytes(filename string, content []byte) (string, string, error) {
	params := url.Values{"filename": {filename}, "length": {strconv.Itoa(len(content))}}
	response, err := c.request(http.MethodPost, "https://slack.com/api/files.getUploadURLExternal", strings.NewReader(params.Encode()), "application/x-www-form-urlencoded", c.botToken)
	if err != nil {
		return "", "upload_allocation_failed", err
	}
	var allocation struct {
		ID  string `json:"file_id"`
		URL string `json:"upload_url"`
	}
	if err := decodeAPIResponse(response, &allocation); err != nil {
		return "", "upload_allocation_failed", err
	}
	address, err := url.Parse(allocation.URL)
	if err != nil || address.Scheme != "https" || address.Host != "files.slack.com" || address.User != nil || allocation.ID == "" {
		return "", "upload_allocation_invalid", &APIError{StatusCode: http.StatusBadGateway}
	}
	_, err = c.request(http.MethodPost, address.String(), bytes.NewReader(content), "application/octet-stream", "")
	return allocation.ID, "upload_content_unconfirmed", err
}

func completeFileUpload(ctx core.ActionCallContext) (any, error) {
	var input struct{ Title, Channel, ThreadTS string }
	if err := mapstructure.Decode(ctx.Configuration, &input); err != nil || (input.ThreadTS != "" && input.Channel == "") {
		return nil, actionInputError("Select a channel to share a file in a thread.")
	}
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	var claimed bool
	result, err := operationForCall(ctx, uploadKind, func(op *operation) (bool, error) {
		if op.State != pending || op.InFlight || op.FileID == "" {
			return false, &APIError{StatusCode: http.StatusConflict}
		}
		claimed, op.InFlight = true, true
		startedAt := time.Now().UTC()
		op.CompletionStartedAt = &startedAt
		return true, nil
	})
	if err != nil || !claimed {
		return result, err
	}
	file := map[string]string{"id": result.FileID}
	if input.Title != "" {
		file["title"] = input.Title
	}
	body := map[string]any{"files": []map[string]string{file}}
	if input.Channel != "" {
		body["channel_id"] = input.Channel
	}
	if input.ThreadTS != "" {
		body["thread_ts"] = input.ThreadTS
	}
	var confirmed struct{ Files []struct{ ID string } }
	completeErr := client.api(http.MethodPost, "files.completeUploadExternal", nil, body, &confirmed)
	return operationForCall(ctx, uploadKind, func(op *operation) (bool, error) {
		op.InFlight, op.CompletionStartedAt = false, nil
		if completeErr != nil || len(confirmed.Files) != 1 || confirmed.Files[0].ID != result.FileID {
			op.State, op.Failure = failed, operationFailure(uploadCompletionUnconfirmed, completeErr)
			return true, nil
		}
		op.State, op.Channel = completed, input.Channel
		return true, nil
	})
}
