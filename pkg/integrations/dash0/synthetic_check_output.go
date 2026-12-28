package dash0

import "net/url"

// sanitizeSyntheticCheckOutput replaces the request in a decoded Dash0 response before emission.
func sanitizeSyntheticCheckOutput(check map[string]any) {
	spec, _ := check["spec"].(map[string]any)
	plugin, _ := spec["plugin"].(map[string]any)
	pluginSpec, _ := plugin["spec"].(map[string]any)
	request, ok := pluginSpec["request"].(map[string]any)
	if !ok || request == nil {
		delete(pluginSpec, "request")
		return
	}

	output := map[string]any{}
	for _, name := range []string{"method", "redirects"} {
		if value, ok := request[name].(string); ok {
			output[name] = value
		}
	}
	rawURL, _ := request["url"].(string)
	if target := syntheticCheckOutputURL(rawURL); target != "" {
		output["url"] = target
	}
	tls, _ := request["tls"].(map[string]any)
	if allowInsecure, ok := tls["allowInsecure"].(bool); ok {
		output["tls"] = map[string]any{"allowInsecure": allowInsecure}
	}
	tracing, _ := request["tracing"].(map[string]any)
	if addTracingHeaders, ok := tracing["addTracingHeaders"].(bool); ok {
		output["tracing"] = map[string]any{"addTracingHeaders": addTracingHeaders}
	}

	pluginSpec["request"] = output
}

func syntheticCheckOutputURL(rawURL string) string {
	target, err := url.Parse(rawURL)
	if err != nil || target.Hostname() == "" || (target.Scheme != "http" && target.Scheme != "https") {
		return ""
	}

	safeURL := url.URL{Scheme: target.Scheme, Host: target.Host, Path: target.Path, RawPath: target.RawPath}
	return safeURL.String()
}
