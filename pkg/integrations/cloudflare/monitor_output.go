package cloudflare

type monitorOutput struct {
	ID              string `json:"id,omitempty"`
	AllowInsecure   *bool  `json:"allow_insecure,omitempty"`
	ConsecutiveDown *int   `json:"consecutive_down,omitempty"`
	ConsecutiveUp   *int   `json:"consecutive_up,omitempty"`
	CreatedOn       string `json:"created_on,omitempty"`
	Description     string `json:"description,omitempty"`
	ExpectedBody    string `json:"expected_body,omitempty"`
	ExpectedCodes   string `json:"expected_codes,omitempty"`
	FollowRedirects *bool  `json:"follow_redirects,omitempty"`
	Interval        *int   `json:"interval,omitempty"`
	Method          string `json:"method,omitempty"`
	ModifiedOn      string `json:"modified_on,omitempty"`
	Path            string `json:"path,omitempty"`
	Port            *int   `json:"port,omitempty"`
	ProbeZone       string `json:"probe_zone,omitempty"`
	Retries         *int   `json:"retries,omitempty"`
	Timeout         *int   `json:"timeout,omitempty"`
	Type            string `json:"type,omitempty"`
}

// formatMonitorOutput keeps probe headers in the provider model for updates and out of run events.
func formatMonitorOutput(monitor *Monitor) monitorOutput {
	return monitorOutput{
		ID:              monitor.ID,
		AllowInsecure:   monitor.AllowInsecure,
		ConsecutiveDown: monitor.ConsecutiveDown,
		ConsecutiveUp:   monitor.ConsecutiveUp,
		CreatedOn:       monitor.CreatedOn,
		Description:     monitor.Description,
		ExpectedBody:    monitor.ExpectedBody,
		ExpectedCodes:   monitor.ExpectedCodes,
		FollowRedirects: monitor.FollowRedirects,
		Interval:        monitor.Interval,
		Method:          monitor.Method,
		ModifiedOn:      monitor.ModifiedOn,
		Path:            monitor.Path,
		Port:            monitor.Port,
		ProbeZone:       monitor.ProbeZone,
		Retries:         monitor.Retries,
		Timeout:         monitor.Timeout,
		Type:            monitor.Type,
	}
}
