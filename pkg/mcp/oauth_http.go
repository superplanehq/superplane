package mcp

import (
	"context"
	"fmt"
	"net/http"

	"github.com/superplanehq/superplane/pkg/core"
)

// oauthPOSTRedirects restricts POST replay to the original HTTPS origin and,
// for resource requests, to the advertised OAuth resource.
func oauthPOSTRedirects(ctx context.Context, client HTTPDoer, resource string) (context.Context, HTTPDoer) {
	return withRedirectCheck(ctx, client, func(req *http.Request, via []*http.Request) error {
		if req.Method != http.MethodPost || !sameHTTPSOrigin(via[0].URL, req.URL) {
			return http.ErrUseLastResponse
		}
		if resource != "" && !ResourceMatchesEndpoint(resource, req.URL.String()) {
			return http.ErrUseLastResponse
		}
		return nil
	})
}

func withRedirectCheck(ctx context.Context, client HTTPDoer, check func(*http.Request, []*http.Request) error) (context.Context, HTTPDoer) {
	ctx = core.WithRedirectCheck(ctx, check)
	if client == nil {
		client = http.DefaultClient
	}
	if httpClient, ok := client.(*http.Client); ok {
		copy := *httpClient
		copy.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("stopped after 10 redirects")
			}
			if err := core.CheckRequestRedirect(req, via); err != nil {
				return err
			}
			if httpClient.CheckRedirect != nil {
				return httpClient.CheckRedirect(req, via)
			}
			return nil
		}
		client = &copy
	}
	return ctx, client
}
