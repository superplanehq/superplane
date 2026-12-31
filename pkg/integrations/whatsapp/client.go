package whatsapp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/superplanehq/superplane/pkg/core"
)

const (
	defaultBaseURL  = "https://graph.facebook.com"
	graphAPIVersion = "v22.0"
)

type Client struct {
	PhoneNumberID string
	AccessToken   string
	BaseURL       string
	http          core.HTTPContext
}

// APIError is an error response returned by the WhatsApp Cloud API.
type APIError struct {
	StatusCode int
	Message    string
	Body       string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("WhatsApp API error (%d): %s", e.StatusCode, e.Message)
	}

	return fmt.Sprintf("WhatsApp API request failed with status %d: %s", e.StatusCode, e.Body)
}

func NewClient(httpClient core.HTTPContext, ctx core.IntegrationContext) (*Client, error) {
	if ctx == nil {
		return nil, fmt.Errorf("no integration context")
	}

	phoneNumberID, err := ctx.GetConfig("phoneNumberId")
	if err != nil {
		return nil, fmt.Errorf("phoneNumberId is required: %w", err)
	}

	accessToken, err := ctx.GetConfig("accessToken")
	if err != nil {
		return nil, fmt.Errorf("accessToken is required: %w", err)
	}

	if strings.TrimSpace(string(phoneNumberID)) == "" {
		return nil, fmt.Errorf("phoneNumberId is required")
	}

	if strings.TrimSpace(string(accessToken)) == "" {
		return nil, fmt.Errorf("accessToken is required")
	}

	return &Client{
		PhoneNumberID: strings.TrimSpace(string(phoneNumberID)),
		AccessToken:   strings.TrimSpace(string(accessToken)),
		BaseURL:       defaultBaseURL,
		http:          httpClient,
	}, nil
}

type PhoneNumber struct {
	DisplayPhoneNumber string `json:"display_phone_number"`
	VerifiedName       string `json:"verified_name"`
}

func (c *Client) GetPhoneNumber() (*PhoneNumber, error) {
	endpoint := fmt.Sprintf("%s/%s/%s?fields=display_phone_number,verified_name", strings.TrimSuffix(c.BaseURL, "/"), graphAPIVersion, c.PhoneNumberID)
	responseBody, err := c.doRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	phoneNumber := PhoneNumber{}
	if err := json.Unmarshal(responseBody, &phoneNumber); err != nil {
		return nil, fmt.Errorf("failed to parse phone number response: %w", err)
	}

	return &phoneNumber, nil
}

type SendMessageRequest struct {
	MessagingProduct string           `json:"messaging_product"`
	RecipientType    string           `json:"recipient_type,omitempty"`
	To               string           `json:"to"`
	Type             string           `json:"type"`
	Text             *TextMessage     `json:"text,omitempty"`
	Template         *TemplateMessage `json:"template,omitempty"`
}

type TextMessage struct {
	Body string `json:"body"`
}

type TemplateMessage struct {
	Name       string              `json:"name"`
	Language   TemplateLanguage    `json:"language"`
	Components []TemplateComponent `json:"components,omitempty"`
}

type TemplateLanguage struct {
	Code string `json:"code"`
}

type TemplateComponent struct {
	Type       string              `json:"type"`
	Parameters []TemplateParameter `json:"parameters,omitempty"`
}

type TemplateParameter struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type SendMessageResponse struct {
	MessagingProduct string `json:"messaging_product"`
	Contacts         []struct {
		Input string `json:"input"`
		WaID  string `json:"wa_id"`
	} `json:"contacts"`
	Messages []struct {
		ID string `json:"id"`
	} `json:"messages"`
}

func (c *Client) SendMessage(request SendMessageRequest) (*SendMessageResponse, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal message request: %w", err)
	}

	endpoint := fmt.Sprintf("%s/%s/%s/messages", strings.TrimSuffix(c.BaseURL, "/"), graphAPIVersion, c.PhoneNumberID)
	responseBody, err := c.doRequest(http.MethodPost, endpoint, body)
	if err != nil {
		return nil, err
	}

	response := SendMessageResponse{}
	if err := json.Unmarshal(responseBody, &response); err != nil {
		return nil, fmt.Errorf("failed to parse message response: %w", err)
	}

	return &response, nil
}

func (c *Client) doRequest(method, endpoint string, body []byte) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}

	req, err := http.NewRequest(method, endpoint, reader)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", c.AccessToken))
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAPIError(resp.StatusCode, responseBody)
	}

	return responseBody, nil
}

type apiErrorResponse struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    int    `json:"code"`
	} `json:"error"`
}

func parseAPIError(statusCode int, body []byte) *APIError {
	apiError := &APIError{
		StatusCode: statusCode,
		Body:       strings.TrimSpace(string(body)),
	}

	parsed := apiErrorResponse{}
	if err := json.Unmarshal(body, &parsed); err == nil {
		apiError.Message = strings.TrimSpace(parsed.Error.Message)
	}

	return apiError
}
