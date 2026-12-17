package cursor

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

const (
	Catalog   = "/v1/models"
	Exchange  = "/auth/exchange_user_api_key"
	Privacy   = "/aiserver.v1.DashboardService/GetUserPrivacyMode"
	Config    = "/aiserver.v1.ServerConfigService/GetServerConfig"
	Team      = "/aiserver.v1.DashboardService/GetTeamAdminSettingsOrEmptyIfNotInTeam"
	TeamRepos = "/aiserver.v1.DashboardService/GetTeamReposOrEmptyIfNotInTeam"
	Stream    = "/agent.v1.AgentService/RunSSE"
	Bidi      = "/aiserver.v1.BidiService/BidiAppend"
)

func Method(path string) string {
	switch path {
	case Catalog:
		return http.MethodGet
	case Exchange, Privacy, Config, Team, TeamRepos, Stream, Bidi:
		return http.MethodPost
	}
	return ""
}

type Provider struct {
	Transport http.RoundTripper
	exchanges singleflight.Group
	mu        sync.Mutex
	tokens    map[string]cachedToken
}

type cachedToken struct {
	value string
	until time.Time
}

var ErrRateLimited = errors.New("Cursor rate limit reached")
var ErrSelectionUnavailable = errors.New("Cursor model or variant is no longer available")
var errProvider = errors.New("Cursor request failed")

// Only the catalog and exchange accept the member key. Never follow redirects
// or forward caller-supplied authentication, destinations or cookies.
func (p *Provider) request(ctx context.Context, method, path, token string, body []byte, headers http.Header) (*http.Response, error) {
	host := "https://api2.cursor.sh"
	if path == Catalog {
		host = "https://api.cursor.com"
	}
	if method == "" {
		return nil, errProvider
	}
	r, err := http.NewRequestWithContext(ctx, method, host+path, bytes.NewReader(body))
	if err != nil {
		return nil, errProvider
	}
	for _, name := range []string{"Content-Type", "Connect-Protocol-Version", "X-Request-Id", "X-Cursor-Timezone", "X-Cursor-Streaming", "X-Blob-Encryption-Key", "X-Cursor-Agent-Allowed-Tools", "X-Original-Request-Id"} {
		if v := headers.Get(name); v != "" {
			r.Header.Set(name, v)
		}
	}
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-Cursor-Client-Type", "sdk")
	r.Header.Set("X-Cursor-Client-Version", "sdk-1.5.3")
	r.Header.Set("X-Ghost-Mode", "true")
	resp, err := p.Transport.RoundTrip(r)
	if err != nil {
		return nil, errProvider
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			return nil, ErrRateLimited
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, ErrCatalogAccessDenied
		}
		return nil, errProvider
	}
	return resp, nil
}

func (p *Provider) Access(ctx context.Context, version, key string) (string, error) {
	ch := p.exchanges.DoChan(version, func() (any, error) {
		p.mu.Lock()
		cached := p.tokens[version]
		p.mu.Unlock()
		if cached.until.After(time.Now()) {
			return cached.value, nil
		}
		ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
		defer cancel()
		resp, err := p.request(ctx, http.MethodPost, Exchange, key, []byte("{}"), http.Header{"Content-Type": {"application/json"}})
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		var exchange struct{ AccessToken string }
		if json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&exchange) != nil || exchange.AccessToken == "" || exchange.AccessToken == key {
			return nil, errProvider
		}
		// Provider metadata only limits cache lifetime. It never grants access.
		parts := bytes.Split([]byte(exchange.AccessToken), []byte("."))
		if len(parts) != 3 {
			return nil, errProvider
		}
		raw, err := base64.RawURLEncoding.DecodeString(string(parts[1]))
		var claims struct{ Exp int64 }
		if err != nil || json.Unmarshal(raw, &claims) != nil || claims.Exp <= time.Now().Unix()+60 {
			return nil, errProvider
		}
		until := time.Unix(claims.Exp-60, 0)
		p.mu.Lock()
		if p.tokens == nil {
			p.tokens = make(map[string]cachedToken)
		}
		p.tokens[version] = cachedToken{exchange.AccessToken, until}
		p.mu.Unlock()
		time.AfterFunc(time.Until(until), func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.tokens[version].until == until {
				delete(p.tokens, version)
			}
		})
		return exchange.AccessToken, nil
	})
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case result := <-ch:
		if result.Err != nil {
			return "", result.Err
		}
		return result.Val.(string), nil
	}
}

func (p *Provider) RPC(ctx context.Context, path, version, token string, body []byte, headers http.Header) (*http.Response, error) {
	if path == Exchange || Method(path) != http.MethodPost {
		return nil, errProvider
	}
	return p.postRPC(ctx, path, version, token, body, headers)
}

func (p *Provider) postRPC(ctx context.Context, path, version, token string, body []byte, headers http.Header) (*http.Response, error) {
	resp, err := p.request(ctx, http.MethodPost, path, token, body, headers)
	if errors.Is(err, ErrCatalogAccessDenied) {
		p.mu.Lock()
		if p.tokens[version].value == token {
			delete(p.tokens, version)
		}
		p.mu.Unlock()
	}
	return resp, err
}

// Select the same native variant as run.js and return only the lease model.
func (p *Provider) Selection(ctx context.Context, key, model string, variantID *string) (Selection, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()
	resp, err := p.request(ctx, http.MethodGet, Catalog, key, nil, nil)
	if err != nil {
		return Selection{}, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogBytes+1))
	var catalog struct {
		Items []json.RawMessage `json:"items"`
	}
	if err != nil || len(raw) > maxCatalogBytes || json.Unmarshal(raw, &catalog) != nil {
		return Selection{}, nil, errProvider
	}
	for _, rawItem := range catalog.Items {
		var item struct {
			Model
			Parameters json.RawMessage `json:"parameters"`
		}
		if json.Unmarshal(rawItem, &item) != nil {
			return Selection{}, nil, errProvider
		}
		if item.ID != model {
			continue
		}
		selected := Selection{ID: model}
		if variantID != nil && *variantID == "" {
			// Embedded scripts from before explicit empty selection still use
			// the default when no variant argument was passed.
			var entry map[string]json.RawMessage
			if err := json.Unmarshal(rawItem, &entry); err != nil {
				return Selection{}, nil, errProvider
			}
			delete(entry, "variants")
			delete(entry, "parameters")
			rawItem, err = json.Marshal(entry)
			if err != nil {
				return Selection{}, nil, err
			}
			item.Variants = nil
		}
		found := false
		for _, v := range item.Variants {
			if (variantID == nil && v.Default) || (variantID != nil && v.Key() == *variantID) {
				selected.Params, selected.MaxMode = v.Params, v.MaxMode
				found = true
				break
			}
		}
		if variantID != nil && *variantID != "" && !found {
			return Selection{}, nil, ErrSelectionUnavailable
		}
		if variantID == nil && !found {
			if len(item.Variants) > 0 {
				selected.Params, selected.MaxMode = item.Variants[0].Params, item.Variants[0].MaxMode
			} else if len(item.Parameters) > 0 {
				var parameters []struct {
					ID     string `json:"id"`
					Values []struct {
						Value string `json:"value"`
					} `json:"values"`
				}
				if json.Unmarshal(item.Parameters, &parameters) != nil {
					return Selection{}, nil, errProvider
				}
				for _, param := range parameters {
					if len(param.Values) == 0 {
						return Selection{}, nil, errProvider
					}
					selected.Params = append(selected.Params, Parameter{ID: param.ID, Value: param.Values[0].Value})
				}
			}
		}
		catalog.Items = []json.RawMessage{rawItem}
		data, err := json.Marshal(catalog)
		return selected, data, err
	}
	return Selection{}, nil, ErrSelectionUnavailable
}
