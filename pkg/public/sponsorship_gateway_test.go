package public

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestSponsorshipGateway(t *testing.T) {
	t.Setenv(billingmodels.BillingEnabledEnv, "yes")
	server, r, cookie := setupAdminTestServer(t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
	db := database.DB(t.Context())
	plan := billingmodels.BillingPlan{
		Key: "sponsor_" + uuid.NewString()[:8], Name: "Community", Category: "paid", Visibility: "private",
		CreditAmountCents: 2500, CreditFrequency: "billing_period", CreditExpiration: "period_end",
	}
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	member := support.CreateUser(t, r, r.Organization.ID)
	account, err := models.FindActiveAccount(db, *member.AccountID)
	require.NoError(t, err)
	other, err := authentication.GenerateAccountToken(server.jwt, account, time.Now(), time.Hour)
	require.NoError(t, err)
	const adminPath = "/admin/api/sponsorships"
	create := requestParams{method: http.MethodPost, path: adminPath, authCookie: other, body: []byte(`{"planId":"` + plan.ID.String() + `","project":"Internal name"}`)}
	require.Equal(t, http.StatusNotFound, execRequest(server, create).Code)
	create.authCookie = cookie
	response := execRequest(server, create)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var created struct {
		Token       string
		Sponsorship struct{ ID string }
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &created))
	require.NotEmpty(t, created.Token)
	require.NotEmpty(t, created.Sponsorship.ID)

	preview := requestParams{method: http.MethodPost, path: "/api/v1/sponsorships/preview", body: []byte(`{"token":"` + created.Token + `"}`)}
	require.Equal(t, http.StatusUnauthorized, execRequest(server, preview).Code)
	preview.authCookie = other
	preview.headers = map[string]string{"x-account-id": r.Account.ID.String()}
	response = execRequest(server, preview)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.NotContains(t, response.Body.String(), r.Organization.ID.String())
	require.NotContains(t, response.Body.String(), "Internal name")
	preview.authCookie = cookie
	response = execRequest(server, preview)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var offer pb.PreviewSponsorshipResponse
	require.NoError(t, protojson.Unmarshal(response.Body.Bytes(), &offer))
	require.Len(t, offer.Organizations, 1)
	require.Equal(t, r.Organization.ID.String(), offer.Organizations[0].Id)
	require.Equal(t, plan.CreditAmountCents, offer.CreditAmountCents)
	require.EqualValues(t, 6, offer.Months)

	redeem := requestParams{
		method: http.MethodPost, path: "/api/v1/organizations/" + r.Organization.ID.String() + "/sponsorships/redeem",
		authCookie: other, body: preview.body, headers: map[string]string{"x-organization-id": r.Organization.ID.String()},
	}
	require.Equal(t, http.StatusNotFound, execRequest(server, redeem).Code)
	// The member can still redeem the same link for a new organization they administer.
	response = execRequest(server, requestParams{
		method: http.MethodPost, path: "/organizations", authCookie: other, contentType: "application/json",
		body: []byte(`{"name":"New community"}`),
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var org struct{ ID string }
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &org))
	require.NotEmpty(t, org.ID)
	redeem.path = "/api/v1/organizations/" + org.ID + "/sponsorships/redeem"
	redeem.headers["x-organization-id"] = org.ID
	response = execRequest(server, redeem)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	response = execRequest(server, requestParams{method: http.MethodGet, path: adminPath, authCookie: cookie})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.NotContains(t, response.Body.String(), created.Token)
	require.Contains(t, response.Body.String(), account.Email)
	require.Contains(t, response.Body.String(), org.ID)

	path := adminPath + "/" + created.Sponsorship.ID
	response = execRequest(server, requestParams{method: http.MethodPost, path: path + "/extend", authCookie: cookie, body: []byte(`{"months":2}`)})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	response = execRequest(server, requestParams{method: http.MethodPost, path: path + "/end", authCookie: cookie, body: []byte(`{}`)})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	response = execRequest(server, requestParams{method: http.MethodGet, path: "/api/v1/organizations/" + org.ID + "/billing", authCookie: other, headers: redeem.headers})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var billing pb.DescribeOrganizationBillingResponse
	require.NoError(t, protojson.Unmarshal(response.Body.Bytes(), &billing))
	require.Equal(t, plan.Key, billing.CatalogKey)
	require.True(t, billing.CreditPurchaseAllowed)
	require.False(t, billing.RequirePaymentMethod)
	require.Equal(t, plan.CreditAmountCents, billing.IncludedRemainingCents)
}
