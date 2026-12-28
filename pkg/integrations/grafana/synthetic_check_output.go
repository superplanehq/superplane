package grafana

import "net/url"

// syntheticCheckOutput lists the provider fields that can appear in execution events.
type syntheticCheckOutput struct {
	ID               int64                        `json:"id,omitempty"`
	TenantID         int64                        `json:"tenantId,omitempty"`
	Job              string                       `json:"job"`
	Target           string                       `json:"target"`
	Frequency        int64                        `json:"frequency"`
	Timeout          int64                        `json:"timeout"`
	Enabled          bool                         `json:"enabled"`
	AlertSensitivity string                       `json:"alertSensitivity,omitempty"`
	BasicMetricsOnly bool                         `json:"basicMetricsOnly"`
	Labels           []SyntheticCheckLabel        `json:"labels,omitempty"`
	Probes           []int64                      `json:"probes,omitempty"`
	Created          float64                      `json:"created,omitempty"`
	Modified         float64                      `json:"modified,omitempty"`
	Settings         syntheticCheckSettingsOutput `json:"settings"`
	Alerts           []syntheticCheckAlertOutput  `json:"alerts,omitempty"`
}

type syntheticCheckAlertOutput struct {
	Name      string `json:"name"`
	Threshold int64  `json:"threshold"`
	Period    string `json:"period,omitempty"`
}

type syntheticCheckSettingsOutput struct {
	HTTP *syntheticCheckHTTPOutput `json:"http,omitempty"`
}

type syntheticCheckHTTPOutput struct {
	Method                       string                      `json:"method"`
	IPVersion                    string                      `json:"ipVersion,omitempty"`
	TLSConfig                    *syntheticCheckTLSOutput    `json:"tlsConfig,omitempty"`
	NoFollowRedirects            bool                        `json:"noFollowRedirects,omitempty"`
	Compression                  string                      `json:"compression,omitempty"`
	FailIfSSL                    bool                        `json:"failIfSSL,omitempty"`
	FailIfNotSSL                 bool                        `json:"failIfNotSSL,omitempty"`
	ValidStatusCodes             []int                       `json:"validStatusCodes,omitempty"`
	FailIfBodyMatchesRegexp      []string                    `json:"failIfBodyMatchesRegexp,omitempty"`
	FailIfBodyNotMatchesRegexp   []string                    `json:"failIfBodyNotMatchesRegexp,omitempty"`
	FailIfHeaderMatchesRegexp    []SyntheticCheckHeaderMatch `json:"failIfHeaderMatchesRegexp,omitempty"`
	FailIfHeaderNotMatchesRegexp []SyntheticCheckHeaderMatch `json:"failIfHeaderNotMatchesRegexp,omitempty"`
}

type syntheticCheckTLSOutput struct {
	InsecureSkipVerify bool   `json:"insecureSkipVerify,omitempty"`
	ServerName         string `json:"serverName,omitempty"`
}

func projectSyntheticCheck(check *SyntheticCheck) syntheticCheckOutput {
	return syntheticCheckOutput{
		ID:               check.ID,
		TenantID:         check.TenantID,
		Job:              check.Job,
		Target:           syntheticCheckTargetForOutput(check.Target),
		Frequency:        check.Frequency,
		Timeout:          check.Timeout,
		Enabled:          check.Enabled,
		AlertSensitivity: check.AlertSensitivity,
		BasicMetricsOnly: check.BasicMetricsOnly,
		Labels:           check.Labels,
		Probes:           check.Probes,
		Created:          check.Created,
		Modified:         check.Modified,
		Settings:         syntheticCheckSettingsOutput{HTTP: projectSyntheticCheckHTTP(check.Settings.HTTP)},
		Alerts:           projectSyntheticCheckAlerts(check.Alerts),
	}
}

func projectSyntheticCheckAlerts(alerts []SyntheticCheckAlert) []syntheticCheckAlertOutput {
	if alerts == nil {
		return nil
	}

	output := make([]syntheticCheckAlertOutput, len(alerts))
	for i, alert := range alerts {
		output[i] = syntheticCheckAlertOutput{
			Name:      alert.Name,
			Threshold: alert.Threshold,
			Period:    alert.Period,
		}
	}
	return output
}

func projectSyntheticCheckHTTP(settings *SyntheticCheckHTTPSettings) *syntheticCheckHTTPOutput {
	if settings == nil {
		return nil
	}

	output := &syntheticCheckHTTPOutput{
		Method:                       settings.Method,
		IPVersion:                    settings.IPVersion,
		NoFollowRedirects:            settings.NoFollowRedirects,
		Compression:                  settings.Compression,
		FailIfSSL:                    settings.FailIfSSL,
		FailIfNotSSL:                 settings.FailIfNotSSL,
		ValidStatusCodes:             settings.ValidStatusCodes,
		FailIfBodyMatchesRegexp:      settings.FailIfBodyMatchesRegexp,
		FailIfBodyNotMatchesRegexp:   settings.FailIfBodyNotMatchesRegexp,
		FailIfHeaderMatchesRegexp:    settings.FailIfHeaderMatchesRegexp,
		FailIfHeaderNotMatchesRegexp: settings.FailIfHeaderNotMatchesRegexp,
	}
	if tls := settings.TLSConfig; tls != nil {
		output.TLSConfig = &syntheticCheckTLSOutput{
			InsecureSkipVerify: tls.InsecureSkipVerify,
			ServerName:         tls.ServerName,
		}
	}
	return output
}

func syntheticCheckTargetForOutput(target string) string {
	parsed, err := url.Parse(target)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return ""
	}

	safe := url.URL{Scheme: parsed.Scheme, Host: parsed.Host}
	return safe.String()
}
