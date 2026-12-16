package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/cliauth"
)

func TestWorkspaceSessionSelection(t *testing.T) {
	for _, test := range []struct {
		name      string
		stale     bool
		members   int
		selection string
	}{
		{"new account", false, 0, ""},
		{"one membership", false, 1, "1\n"},
		{"stale selection", true, 2, "2\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupViper(t)
			t.Setenv(EnvURL, "")
			t.Setenv(EnvToken, "")
			stale, first, second := uuid.New(), uuid.New(), uuid.New()
			members := []cliauth.Organization{{ID: first.String(), Name: "Team", Slug: "team"}, {ID: second.String(), Name: "Team", Slug: "team-2"}}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "Bearer "+cliauth.CredentialPrefix+strings.Repeat("x", 43), r.Header.Get("Authorization"))
				switch r.URL.Path {
				case cliauth.OrganizationsPath:
					_ = json.NewEncoder(w).Encode(members[:test.members])
				case cliauth.SessionPath:
					if r.Header.Get(organizationHeader) == "" {
						_ = json.NewEncoder(w).Encode(cliauth.Session{Email: "user@example.com"})
						return
					}
					id := uuid.MustParse(r.Header.Get(organizationHeader))
					if id == stale {
						w.WriteHeader(404)
						_ = json.NewEncoder(w).Encode(cliauth.Error{Code: "organization_unavailable"})
						return
					}
					_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &id, Email: "user@example.com"})
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			}))
			defer server.Close()
			current := ConfigContext{URL: server.URL, Email: "user@example.com"}
			if test.stale {
				current.OrganizationID = stale.String()
			}
			saveDeviceContextForTest(t, current)
			before, _ := GetCurrentContext()
			cmd := &cobra.Command{}
			cmd.SetIn(strings.NewReader(test.selection))
			var output strings.Builder
			cmd.SetErr(&output)
			ctx := core.CommandContext{Context: t.Context(), Cmd: cmd}
			_, err := resolveWorkspaceSession(&ctx, true)
			require.ErrorContains(t, err, "superplane workspace init")
			session, err := resolveWorkspaceSession(&ctx, false)
			require.NoError(t, err)
			require.NotNil(t, session)
			if test.members == 0 {
				require.Empty(t, session.OrganizationID)
				return
			}
			expected := members[test.members-1]
			require.Contains(t, output.String(), expected.Slug)
			require.Equal(t, expected.ID, session.OrganizationID)
			saved, _ := GetCurrentContext()
			require.Equal(t, before.CredentialID, saved.CredentialID)
			require.Equal(t, expected.ID, deviceOrganizationID())
			require.Equal(t, expected.ID, ctx.API.GetConfig().DefaultHeader[organizationHeader])
		})
	}
}
