package pagerduty

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/superplanehq/superplane/pkg/core"
)

type Client struct {
	AuthType string
	Token    string
	BaseURL  string
	http     core.HTTPContext
}

type APIError struct{ StatusCode int }

func (e *APIError) Error() string { return fmt.Sprintf("PagerDuty returned HTTP %d", e.StatusCode) }

func NewClient(http core.HTTPContext, ctx core.IntegrationContext) (*Client, error) {
	baseURL := "https://api.pagerduty.com"
	if region, _ := ctx.GetConfig("region"); string(region) == "eu" {
		baseURL = "https://api.eu.pagerduty.com"
	}
	authType, err := ctx.GetConfig("authType")
	if err != nil {
		return nil, fmt.Errorf("error finding auth type: %v", err)
	}

	switch string(authType) {
	case AuthTypeAPIToken:
		apiToken, err := ctx.GetConfig("apiToken")
		if err != nil {
			return nil, err
		}

		return &Client{
			Token:    string(apiToken),
			AuthType: AuthTypeAPIToken,
			BaseURL:  baseURL,
			http:     http,
		}, nil

	case AuthTypeAppOAuth:
		secrets, err := ctx.GetSecrets()
		if err != nil {
			return nil, fmt.Errorf("failed to get secrets: %v", err)
		}

		var accessToken string
		for _, secret := range secrets {
			if secret.Name == AppAccessToken {
				accessToken = string(secret.Value)
				break
			}
		}

		if accessToken == "" {
			return nil, fmt.Errorf("app OAuth access token not found")
		}

		return &Client{
			Token:    accessToken,
			AuthType: AuthTypeAppOAuth,
			BaseURL:  baseURL,
			http:     http,
		}, nil
	}

	return nil, fmt.Errorf("unknown auth type %s", authType)
}

func (c *Client) execRequest(method, url string, body io.Reader) ([]byte, error) {
	return c.execRequestAs(method, url, "", body)
}

func (c *Client) execRequestAs(method, url, actor string, body io.Reader) ([]byte, error) {
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return nil, fmt.Errorf("error building request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/vnd.pagerduty+json;version=2")
	if actor != "" {
		req.Header.Set("From", actor)
	}

	if c.AuthType == AuthTypeAppOAuth {
		req.Header.Set("Authorization", fmt.Sprintf("Bearer %s", c.Token))
	} else {
		req.Header.Set("Authorization", fmt.Sprintf("Token token=%s", c.Token))
	}

	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("error executing PagerDuty request: %w", err)
	}
	defer res.Body.Close()

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, &APIError{StatusCode: res.StatusCode}
	}

	return io.ReadAll(res.Body)
}

func (c *Client) requestJSON(method, path, actor string, payload, result any) error {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		// Leave GetBody unset so HTTP redirects cannot replay a mutation body.
		body = struct{ io.Reader }{bytes.NewReader(encoded)}
	}
	response, err := c.execRequestAs(method, c.BaseURL+path, actor, body)
	if err != nil || result == nil {
		return err
	}
	if err := json.Unmarshal(response, result); err != nil {
		return fmt.Errorf("PagerDuty returned invalid JSON")
	}
	return nil
}

func incidentPath(id string) string { return "/incidents/" + url.PathEscape(id) }

type CreateIncidentRequest struct {
	Incident IncidentPayload `json:"incident"`
}

type IncidentPayload struct {
	Type    string           `json:"type"` // "incident"
	Title   string           `json:"title"`
	Service ServiceReference `json:"service"`
	Urgency string           `json:"urgency,omitempty"` // "high" or "low"
	Body    *IncidentBody    `json:"body,omitempty"`
}

type ServiceReference struct {
	ID   string `json:"id"`
	Type string `json:"type"` // "service_reference"
}

type IncidentBody struct {
	Type    string `json:"type"` // "incident_body"
	Details string `json:"details"`
}

func (c *Client) CreateIncident(title, service, urgency, description, fromEmail string) (map[string]any, error) {
	request := CreateIncidentRequest{
		Incident: IncidentPayload{
			Type:    "incident",
			Title:   title,
			Urgency: urgency,
			Service: ServiceReference{
				ID:   service,
				Type: "service_reference",
			},
		},
	}

	if description != "" {
		request.Incident.Body = &IncidentBody{
			Type:    "incident_body",
			Details: description,
		}
	}

	var response map[string]any
	err := c.requestJSON(http.MethodPost, "/incidents", fromEmail, request, &response)
	return response, err
}

type UpdateIncidentRequest struct {
	Incident UpdateIncidentPayload `json:"incident"`
}

type UpdateIncidentPayload struct {
	Type             string               `json:"type"` // "incident_reference"
	Status           string               `json:"status,omitempty"`
	Resolution       *string              `json:"resolution,omitempty"`
	Title            string               `json:"title,omitempty"`
	Urgency          string               `json:"urgency,omitempty"`
	Priority         *PriorityReference   `json:"priority,omitempty"`
	EscalationPolicy *EscalationPolicyRef `json:"escalation_policy,omitempty"`
	EscalationLevel  *int                 `json:"escalation_level,omitempty"`
	Assignments      *[]AssignmentPayload `json:"assignments,omitempty"`
	Body             *IncidentBody        `json:"body,omitempty"`
}

type PriorityReference struct {
	ID   string `json:"id"`
	Type string `json:"type"` // "priority_reference"
}

type EscalationPolicyRef struct {
	ID   string `json:"id"`
	Type string `json:"type"` // "escalation_policy_reference"
}

type AssignmentPayload struct {
	Assignee UserReference `json:"assignee"`
}

type UserReference struct {
	ID   string `json:"id"`
	Type string `json:"type"` // "user_reference"
}

func (c *Client) UpdateIncident(
	incidentID string,
	fromEmail string,
	status string,
	priority string,
	title string,
	description string,
	escalationPolicy string,
	escalationLevel int,
	assignees []string,
) (any, error) {
	request := UpdateIncidentRequest{
		Incident: UpdateIncidentPayload{
			Type: "incident_reference",
		},
	}

	// Only include fields that are provided
	if status != "" {
		request.Incident.Status = status
	}

	if priority != "" {
		request.Incident.Priority = &PriorityReference{
			ID:   priority,
			Type: "priority_reference",
		}
	}

	if title != "" {
		request.Incident.Title = title
	}

	if description != "" {
		request.Incident.Body = &IncidentBody{
			Type:    "incident_body",
			Details: description,
		}
	}

	if escalationPolicy != "" {
		request.Incident.EscalationPolicy = &EscalationPolicyRef{
			ID:   escalationPolicy,
			Type: "escalation_policy_reference",
		}
	}

	if escalationLevel > 0 {
		request.Incident.EscalationLevel = &escalationLevel
	}

	if len(assignees) > 0 {
		request.Incident.Assignments = incidentAssignments(assignees)
	}

	return c.updateIncident(incidentID, fromEmail, request.Incident)
}

func (c *Client) updateIncident(id, actor string, payload UpdateIncidentPayload) (map[string]any, error) {
	payload.Type = "incident_reference"
	var response map[string]any
	err := c.requestJSON(http.MethodPut, incidentPath(id), actor, UpdateIncidentRequest{Incident: payload}, &response)
	return response, err
}

func incidentAssignments(ids []string) *[]AssignmentPayload {
	assignments := make([]AssignmentPayload, 0, len(ids))
	for _, id := range ids {
		assignments = append(assignments, AssignmentPayload{Assignee: UserReference{ID: id, Type: "user_reference"}})
	}
	return &assignments
}

type AddNoteRequest struct {
	Note NotePayload `json:"note"`
}

type NotePayload struct {
	Content string `json:"content"`
}

func (c *Client) AddIncidentNote(incidentID string, fromEmail string, content string) error {
	request := AddNoteRequest{
		Note: NotePayload{
			Content: content,
		},
	}

	return c.requestJSON(http.MethodPost, incidentPath(incidentID)+"/notes", fromEmail, request, nil)
}

func (c *Client) GetIncident(incidentID string) (map[string]any, error) {
	var response map[string]any
	err := c.requestJSON(http.MethodGet, incidentPath(incidentID), "", nil, &response)
	return response, err
}

type WebhookSubscription struct {
	ID             string         `json:"id"`
	Events         []string       `json:"events"`
	DeliveryMethod DeliveryMethod `json:"delivery_method"`
}

type DeliveryMethod struct {
	Type   string `json:"type"`
	URL    string `json:"url"`
	Secret string `json:"secret"`
}

func (c *Client) CreateWebhookSubscription(url string, events []string, filter WebhookFilter) (*WebhookSubscription, error) {
	apiURL := fmt.Sprintf("%s/webhook_subscriptions", c.BaseURL)
	subscription := map[string]any{
		"webhook_subscription": map[string]any{
			"type": "webhook_subscription",
			"delivery_method": map[string]any{
				"type": "http_delivery_method",
				"url":  url,
			},
			"events": events,
			"filter": filter,
		},
	}

	body, err := json.Marshal(subscription)
	if err != nil {
		return nil, fmt.Errorf("error marshaling request: %v", err)
	}

	responseBody, err := c.execRequest(http.MethodPost, apiURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	var response struct {
		WebhookSubscription WebhookSubscription `json:"webhook_subscription"`
	}

	err = json.Unmarshal(responseBody, &response)
	if err != nil {
		return nil, fmt.Errorf("error parsing response: %v", err)
	}

	return &response.WebhookSubscription, nil
}

func (c *Client) DeleteWebhookSubscription(id string) error {
	url := fmt.Sprintf("%s/webhook_subscriptions/%s", c.BaseURL, id)
	_, err := c.execRequest(http.MethodDelete, url, nil)
	return err
}

type Service struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	HTMLURL string `json:"html_url"`
}

func (c *Client) ListServices() ([]Service, error) {
	apiURL := fmt.Sprintf("%s/services", c.BaseURL)
	responseBody, err := c.execRequest(http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}

	var response struct {
		Services []Service `json:"services"`
	}

	err = json.Unmarshal(responseBody, &response)
	if err != nil {
		return nil, fmt.Errorf("error parsing response: %v", err)
	}

	return response.Services, nil
}

func (c *Client) GetService(id string) (*Service, error) {
	apiURL := fmt.Sprintf("%s/services/%s", c.BaseURL, id)
	responseBody, err := c.execRequest(http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}

	var response struct {
		Service Service `json:"service"`
	}

	err = json.Unmarshal(responseBody, &response)
	if err != nil {
		return nil, fmt.Errorf("error parsing response: %v", err)
	}

	return &response.Service, nil
}

type Priority struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (c *Client) ListPriorities() ([]Priority, error) {
	apiURL := fmt.Sprintf("%s/priorities", c.BaseURL)
	responseBody, err := c.execRequest(http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}

	var response struct {
		Priorities []Priority `json:"priorities"`
	}

	err = json.Unmarshal(responseBody, &response)
	if err != nil {
		return nil, fmt.Errorf("error parsing response: %v", err)
	}

	return response.Priorities, nil
}

type User struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Email   string `json:"email"`
	HTMLURL string `json:"html_url"`
}

func (c *Client) ListUsers() ([]User, error) {
	apiURL := fmt.Sprintf("%s/users", c.BaseURL)
	responseBody, err := c.execRequest(http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}

	var response struct {
		Users []User `json:"users"`
	}

	err = json.Unmarshal(responseBody, &response)
	if err != nil {
		return nil, fmt.Errorf("error parsing response: %v", err)
	}

	return response.Users, nil
}

type EscalationPolicy struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	HTMLURL string `json:"html_url"`
}

func (c *Client) ListEscalationPolicies() ([]EscalationPolicy, error) {
	apiURL := fmt.Sprintf("%s/escalation_policies", c.BaseURL)
	responseBody, err := c.execRequest(http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}

	var response struct {
		EscalationPolicies []EscalationPolicy `json:"escalation_policies"`
	}

	err = json.Unmarshal(responseBody, &response)
	if err != nil {
		return nil, fmt.Errorf("error parsing response: %v", err)
	}

	return response.EscalationPolicies, nil
}

// Incident represents a PagerDuty incident returned from the API
type Incident struct {
	ID               string            `json:"id"`
	IncidentNumber   int               `json:"incident_number"`
	Title            string            `json:"title"`
	Description      string            `json:"description"`
	Status           string            `json:"status"`
	Urgency          string            `json:"urgency"`
	HTMLURL          string            `json:"html_url"`
	CreatedAt        string            `json:"created_at"`
	UpdatedAt        string            `json:"updated_at"`
	Service          *ServiceRef       `json:"service"`
	EscalationPolicy *ServiceRef       `json:"escalation_policy"`
	Assignments      []Assignment      `json:"assignments"`
	Acknowledgements []Acknowledgement `json:"acknowledgements"`
	Priority         *PriorityRef      `json:"priority"`
}

// ServiceRef represents a reference to a service in incident responses
type ServiceRef struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Summary string `json:"summary"`
	HTMLURL string `json:"html_url"`
}

// Assignment represents an incident assignment
type Assignment struct {
	At       string      `json:"at"`
	Assignee *ServiceRef `json:"assignee"`
}

// Acknowledgement represents an incident acknowledgement
type Acknowledgement struct {
	At           string      `json:"at"`
	Acknowledger *ServiceRef `json:"acknowledger"`
}

// PriorityRef represents a reference to a priority
type PriorityRef struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Summary string `json:"summary"`
}

// ListIncidents retrieves incidents from PagerDuty filtered by status and optionally by service IDs.
// By default, it returns open incidents (triggered and acknowledged).
func (c *Client) ListIncidents(serviceIDs []string) ([]Incident, error) {
	apiURL := fmt.Sprintf("%s/incidents?statuses[]=triggered&statuses[]=acknowledged", c.BaseURL)

	// Add service ID filters if provided
	for _, serviceID := range serviceIDs {
		apiURL += fmt.Sprintf("&service_ids[]=%s", serviceID)
	}

	responseBody, err := c.execRequest(http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}

	var response struct {
		Incidents []Incident `json:"incidents"`
	}

	err = json.Unmarshal(responseBody, &response)
	if err != nil {
		return nil, fmt.Errorf("error parsing response: %v", err)
	}

	return response.Incidents, nil
}

type SnoozeIncidentRequest struct {
	Duration int `json:"duration"` // duration in seconds
}

func (c *Client) SnoozeIncident(incidentID string, fromEmail string, duration int) (map[string]any, error) {
	var response map[string]any
	err := c.requestJSON(http.MethodPost, incidentPath(incidentID)+"/snooze", fromEmail, SnoozeIncidentRequest{Duration: duration}, &response)
	return response, err
}

// Note represents a note on a PagerDuty incident
type Note struct {
	ID        string       `json:"id"`
	User      *ServiceRef  `json:"user"`
	Channel   *NoteChannel `json:"channel"`
	Content   string       `json:"content"`
	CreatedAt string       `json:"created_at"`
}

// NoteChannel represents the channel through which a note was created
type NoteChannel struct {
	Type string `json:"type"`
}

// ListIncidentNotes retrieves all notes for a given incident
func (c *Client) ListIncidentNotes(incidentID string) ([]Note, error) {
	var response struct {
		Notes []Note `json:"notes"`
	}
	err := c.requestJSON(http.MethodGet, incidentPath(incidentID)+"/notes", "", nil, &response)
	return response.Notes, err
}

func (c *Client) listIncidentNotes(incidentID string) ([]map[string]any, error) {
	var response struct {
		Notes []map[string]any `json:"notes"`
	}
	if err := c.requestJSON(http.MethodGet, incidentPath(incidentID)+"/notes", "", nil, &response); err != nil {
		return nil, err
	}
	if response.Notes == nil {
		return nil, fmt.Errorf("PagerDuty returned no notes list")
	}
	return response.Notes, nil
}

// LogEntry represents a log entry for a PagerDuty incident
type LogEntry struct {
	ID        string      `json:"id"`
	Type      string      `json:"type"`
	Summary   string      `json:"summary"`
	CreatedAt string      `json:"created_at"`
	Agent     *ServiceRef `json:"agent"`
	Channel   *LogChannel `json:"channel"`
}

// LogChannel represents the channel through which a log entry was created
type LogChannel struct {
	Type string `json:"type"`
}

// ListIncidentLogEntries retrieves log entries for a given incident
func (c *Client) ListIncidentLogEntries(incidentID string, limit int) ([]LogEntry, error) {
	apiURL := fmt.Sprintf("%s/incidents/%s/log_entries?limit=%d", c.BaseURL, incidentID, limit)
	responseBody, err := c.execRequest(http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}

	var response struct {
		LogEntries []LogEntry `json:"log_entries"`
	}

	err = json.Unmarshal(responseBody, &response)
	if err != nil {
		return nil, fmt.Errorf("error parsing response: %v", err)
	}

	return response.LogEntries, nil
}
