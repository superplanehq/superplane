package sentry

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var sentryCursor = regexp.MustCompile(`^[A-Za-z0-9_:+.=-]{1,256}$`)

func (c *Client) organizationPath() string {
	return "/api/0/organizations/" + url.PathEscape(c.orgSlug)
}

func (c *Client) projectPath(slug string) string {
	return "/api/0/projects/" + url.PathEscape(c.orgSlug) + "/" + url.PathEscape(slug)
}

func readAllPages[T any](c *Client, path string) ([]T, error) {
	items := []T{}
	query := url.Values{}
	seen := map[string]bool{}
	for {
		page, next, err := readPage[T](c, path, query)
		if err != nil {
			return nil, err
		}
		items = append(items, page...)
		if next == "" {
			return items, nil
		}
		if seen[next] {
			return nil, fmt.Errorf("Sentry returned a repeated pagination cursor")
		}
		seen[next] = true
		query.Set("cursor", next)
	}
}

func readPage[T any](c *Client, path string, query url.Values) ([]T, string, error) {
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	body, headers, err := c.doJSONResponse(http.MethodGet, path, nil)
	if err != nil {
		return nil, "", err
	}
	items := []T{}
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, "", err
	}
	if items == nil {
		return nil, "", fmt.Errorf("Sentry returned no result list")
	}
	return items, nextPageCursor(strings.Join(headers.Values("Link"), ",")), nil
}

// Take only the cursor. Neither the host, path, nor filters in Link are trusted.
func nextPageCursor(link string) string {
	for _, section := range strings.Split(link, ",") {
		_, parameters, ok := strings.Cut(section, ">")
		if !ok {
			continue
		}
		var relation, results, cursor string
		for _, parameter := range strings.Split(parameters, ";") {
			key, value, _ := strings.Cut(strings.TrimSpace(parameter), "=")
			value = strings.Trim(value, `"`)
			switch key {
			case "rel":
				relation = value
			case "results":
				results = value
			case "cursor":
				cursor = value
			}
		}
		if relation == "next" && results == "true" && sentryCursor.MatchString(cursor) {
			return cursor
		}
	}
	return ""
}

func (c *Client) getProject(slug string) (*Project, error) {
	project := &Project{}
	err := c.getResource(c.projectPath(slug)+"/", project)
	return project, err
}

func (c *Client) getRelease(version string) (*Release, error) {
	release := &Release{}
	err := c.getResource(c.organizationPath()+"/releases/"+url.PathEscape(version)+"/", release)
	return release, wrapReleaseScopeError(err)
}

func (c *Client) getResource(path string, result any) error {
	body, err := c.doJSON(http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, result)
}

func (c *Client) integrationHasRepository(integrationID, repository string) (bool, error) {
	var result struct {
		Repos []struct{ Identifier string }
	}
	query := url.Values{"search": {repository}, "accessibleOnly": {"true"}}
	path := c.organizationPath() + "/integrations/" + url.PathEscape(integrationID) + "/repos/?" + query.Encode()
	if err := c.getResource(path, &result); err != nil {
		return false, err
	}
	for _, repo := range result.Repos {
		if strings.EqualFold(repo.Identifier, repository) {
			return true, nil
		}
	}
	return false, nil
}

func (c *Client) getOrganizationIntegration(id string) (*OrganizationIntegration, error) {
	integration := &OrganizationIntegration{}
	err := c.getResource(c.organizationPath()+"/integrations/"+url.PathEscape(id)+"/", integration)
	return integration, err
}
