package dash0

import "net/url"

// sanitizeSyntheticCheckOutput projects the plugin spec before emission so new Dash0 fields stay private by default.
func sanitizeSyntheticCheckOutput(check map[string]any) {
	spec, _ := check["spec"].(map[string]any)
	plugin, _ := spec["plugin"].(map[string]any)
	pluginSpec, _ := plugin["spec"].(map[string]any)
	if pluginSpec == nil {
		delete(plugin, "spec")
		return
	}

	output := map[string]any{}
	if request, ok := pluginSpec["request"].(map[string]any); ok && request != nil {
		output["request"] = syntheticCheckRequestOutput(request)
	}
	if assertions, ok := pluginSpec["assertions"].(map[string]any); ok && assertions != nil {
		output["assertions"] = syntheticCheckAssertionsOutput(assertions)
	}
	if retries, ok := pluginSpec["retries"].(map[string]any); ok && retries != nil {
		output["retries"] = syntheticCheckRetriesOutput(retries)
	}
	plugin["spec"] = output
}

func syntheticCheckRequestOutput(request map[string]any) map[string]any {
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

	return output
}

func syntheticCheckAssertionsOutput(assertions map[string]any) map[string]any {
	output := map[string]any{}
	for _, group := range []string{"criticalAssertions", "degradedAssertions"} {
		assertionList, ok := assertions[group].([]any)
		if !ok {
			continue
		}
		safeAssertions := make([]any, 0, len(assertionList))
		for _, entry := range assertionList {
			assertion, _ := entry.(map[string]any)
			kind, _ := assertion["kind"].(string)
			switch kind {
			case "status_code", "timing", "error_type", "ssl_certificate_validity", "response_header", "json_body", "text_body":
			default:
				continue
			}
			spec, _ := assertion["spec"].(map[string]any)
			operator, _ := spec["operator"].(string)
			safeSpec := map[string]any{}
			switch operator {
			case "is", "is_not", "lte", "gte", "lt", "gt", "contains", "not_contains":
				safeSpec["operator"] = operator
			}
			safeAssertions = append(safeAssertions, map[string]any{"kind": kind, "spec": safeSpec})
		}
		output[group] = safeAssertions
	}
	return output
}

func syntheticCheckRetriesOutput(retries map[string]any) map[string]any {
	output := map[string]any{}
	if kind, ok := retries["kind"].(string); ok {
		output["kind"] = kind
	}
	if spec, ok := retries["spec"].(map[string]any); ok && spec != nil {
		safeSpec := map[string]any{}
		if attempts, ok := spec["attempts"].(float64); ok {
			safeSpec["attempts"] = attempts
		}
		if delay, ok := spec["delay"].(string); ok {
			safeSpec["delay"] = delay
		}
		output["spec"] = safeSpec
	}
	return output
}

func syntheticCheckOutputURL(rawURL string) string {
	target, err := url.Parse(rawURL)
	if err != nil || target.Hostname() == "" || (target.Scheme != "http" && target.Scheme != "https") {
		return ""
	}

	safeURL := url.URL{Scheme: target.Scheme, Host: target.Host}
	return safeURL.String()
}
