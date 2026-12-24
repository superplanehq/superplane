package spending

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
)

const modelRateUnits = "USD cents per million tokens"

type modelRate struct {
	Provider                  string `json:"provider"`
	MatchKey                  string `json:"match_key"`
	MatchMode                 string `json:"match_mode"`
	InputCentsPerMillion      int64  `json:"input_cents_per_million"`
	OutputCentsPerMillion     int64  `json:"output_cents_per_million"`
	CacheReadCentsPerMillion  int64  `json:"cache_read_cents_per_million"`
	CacheWriteCentsPerMillion int64  `json:"cache_write_cents_per_million"`
	ReasoningCentsPerMillion  int64  `json:"reasoning_cents_per_million"`
}

type modelRateList struct {
	Version     string      `json:"version"`
	EffectiveAt string      `json:"effective_at"`
	Units       string      `json:"units"`
	Models      []modelRate `json:"models"`
}

type listRatesCommand struct {
	version  string
	provider string
	model    string
}

func newListRatesCommand(options core.BindOptions) *cobra.Command {
	command := &listRatesCommand{}
	cmd := &cobra.Command{
		Use:   "list-rates --installation",
		Short: "List stored model rates from a price book",
		Long:  "List stored model rates in USD cents per million tokens. Pass a version from a usage event with --version.",
		Args:  requireInstallation,
	}
	cmd.Flags().StringVar(&command.version, "version", "", "price book version (defaults to the current version)")
	cmd.Flags().StringVar(&command.provider, "provider", "", "filter by provider")
	cmd.Flags().StringVar(&command.model, "model", "", "show the best rate match for this model from each provider")
	core.Bind(cmd, command, options)
	return cmd
}

func (c *listRatesCommand) Execute(ctx core.CommandContext) error {
	query := url.Values{"stored_only": {"true"}}
	if ctx.Cmd.Flags().Changed("version") {
		version := basePriceBookVersion(c.version)
		if version == "" {
			return fmt.Errorf("--version must include a price book version")
		}
		query.Set("version", version)
	}
	if c.provider != "" {
		query.Set("provider", c.provider)
	}
	if c.model != "" {
		query.Set("model", c.model)
	}

	result, err := fetchModelRates(ctx, query)
	if err != nil {
		return err
	}
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(result)
	}
	return ctx.Renderer.RenderText(result.renderText)
}

func basePriceBookVersion(version string) string {
	version = strings.TrimSpace(version)
	for _, suffix := range []string{"+provider", "+subscription"} {
		if base, ok := strings.CutSuffix(version, suffix); ok {
			return strings.TrimSpace(base)
		}
	}
	return version
}

func fetchModelRates(ctx core.CommandContext, query url.Values) (modelRateList, error) {
	config := ctx.API.GetConfig()
	baseURL, err := config.ServerURLWithContext(ctx.Context, "SpendingAPIService.ListRates")
	if err != nil {
		return modelRateList{}, err
	}
	if strings.TrimSpace(baseURL) == "" {
		return modelRateList{}, fmt.Errorf("api_url is required")
	}
	endpoint := strings.TrimRight(baseURL, "/") + "/admin/api/price-books?" + query.Encode()
	request, err := http.NewRequestWithContext(ctx.Context, http.MethodGet, endpoint, nil)
	if err != nil {
		return modelRateList{}, err
	}
	request.Header.Set("Accept", "application/json")
	if authorization := strings.TrimSpace(config.DefaultHeader["Authorization"]); authorization != "" {
		request.Header.Set("Authorization", authorization)
	}

	client := http.Client{Timeout: 30 * time.Second}
	if config.HTTPClient != nil {
		client = *config.HTTPClient
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return modelRateList{}, err
	}
	defer response.Body.Close()
	version := query.Get("version")
	if response.StatusCode != http.StatusOK {
		if version != "" {
			return modelRateList{}, fmt.Errorf("could not load price book version %q (%s)", version, response.Status)
		}
		return modelRateList{}, fmt.Errorf("could not load the current price book (%s)", response.Status)
	}

	payload := struct {
		modelRateList
		StoredOnly bool `json:"stored_only"`
	}{}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		return modelRateList{}, fmt.Errorf("could not read price book rates: %w", err)
	}
	if version != "" && payload.Version != version {
		return modelRateList{}, fmt.Errorf("price book version %q is unavailable (server returned %q)", version, payload.Version)
	}
	if payload.Version == "" {
		return modelRateList{}, fmt.Errorf("no current price book is available")
	}
	// Older servers can ignore the stored-only query and include synthetic rates.
	if !payload.StoredOnly {
		return modelRateList{}, fmt.Errorf("the server did not return stored price book rates")
	}
	payload.Units = modelRateUnits
	if payload.Models == nil {
		payload.Models = []modelRate{}
	}
	return payload.modelRateList, nil
}

func (r modelRateList) renderText(stdout io.Writer) error {
	if _, err := fmt.Fprintf(stdout, "Price book version %s\nEffective at %s\nUnits %s\n", r.Version, r.EffectiveAt, r.Units); err != nil {
		return err
	}
	if len(r.Models) == 0 {
		_, err := fmt.Fprintln(stdout, "No matching model rates.")
		return err
	}

	writer := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(writer, "PROVIDER\tMATCH_KEY\tMATCH_MODE\tINPUT\tOUTPUT\tCACHE_READ\tCACHE_WRITE\tREASONING"); err != nil {
		return err
	}
	for _, rate := range r.Models {
		if _, err := fmt.Fprintf(writer, "%s\t%s\t%s\t%d\t%d\t%d\t%d\t%d\n",
			rate.Provider, rate.MatchKey, rate.MatchMode, rate.InputCentsPerMillion, rate.OutputCentsPerMillion,
			rate.CacheReadCentsPerMillion, rate.CacheWriteCentsPerMillion, rate.ReasoningCentsPerMillion); err != nil {
			return err
		}
	}
	return writer.Flush()
}
