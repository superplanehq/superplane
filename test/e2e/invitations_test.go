package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	pw "github.com/mxschmitt/playwright-go"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/licensing"
	"github.com/superplanehq/superplane/pkg/models"
	q "github.com/superplanehq/superplane/test/e2e/queries"
	"github.com/superplanehq/superplane/test/e2e/session"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func TestEmailInvitationWithAnotherOrganizationsSSODomain(t *testing.T) {
	steps := &invitationSteps{t: t}
	steps.startLoggedOut()
	const email, password = "guest@superplane.local", "TestPassword123!"
	orgSlug, connectionID := steps.givenInviteeBelongsToSSOOrganization(email, password)
	steps.followInvitationPathToLogin(steps.createEmailInvitation(email))
	steps.signInWithPassword(email, password)
	steps.waitForOrganizationRedirect()
	steps.session.AssertHidden(q.TestID("sso-organization-prompt"))
	_, err := models.FindActiveUserByEmail(steps.session.OrgID.String(), email)
	require.NoError(t, err)
	steps.assertOrganizationRequiresSSO(orgSlug, connectionID)
}

func TestInvitations(t *testing.T) {
	t.Run("existing member can open an enabled invite link", func(t *testing.T) {
		steps := &invitationSteps{t: t}
		steps.startLoggedIn()
		token := steps.seedInviteLink(true)
		steps.acceptInvite(token)
	})

	t.Run("new account cannot join through an invite link", func(t *testing.T) {
		steps := &invitationSteps{t: t}
		steps.startLoggedIn()
		token := steps.seedInviteLink(true)
		invitee := steps.createInviteeAccount()
		steps.loginAs(invitee)
		steps.visitInviteLink(token)
		steps.assertEmailInvitationRequired()
		steps.assertNotOrganizationMember(invitee.Email)
	})

	t.Run("password signup from an invite link does not join the organization", func(t *testing.T) {
		steps := &invitationSteps{t: t}
		steps.startLoggedOut()
		token := steps.seedInviteLink(true)

		steps.followInviteLinkToLogin(token)
		steps.openSignupForm()

		firstName := "Invite"
		lastName := "User"
		email := support.RandomName("invitee") + "@superplane.local"
		password := "TestPassword123!"

		steps.fillSignupForm(firstName, lastName, email, password)
		steps.submitSignup()
		steps.assertEmailInvitationRequired()
		steps.assertNotOrganizationMember(email)
	})

	t.Run("disabled invite link no longer works", func(t *testing.T) {
		steps := &invitationSteps{t: t}
		steps.startLoggedIn()
		token := steps.seedInviteLink(false)
		steps.visitInviteLink(token)
		steps.assertInviteLinkDisabled()
	})

	t.Run("operator cannot invite members", func(t *testing.T) {
		steps := &invitationSteps{t: t}
		steps.startLoggedIn()
		require.NoError(t, models.EnableExperimentalFeature(steps.session.OrgID, features.FeatureFactories))
		loginAsOperator(steps.t, steps.session)
		steps.visitMembersSettings()
		steps.assertMemberVisible(steps.session.Account.Email)
		steps.assertInviteMemberHidden()
	})
}

type invitationSteps struct {
	t       *testing.T
	session *session.TestSession
}

func (s *invitationSteps) startLoggedIn() {
	s.session = ctx.NewSession(s.t)
	s.session.Start()
	s.session.Login()
}

func (s *invitationSteps) startLoggedOut() {
	s.session = ctx.NewSession(s.t)
	s.session.Start()
}

func (s *invitationSteps) seedInviteLink(enabled bool) string {
	return support.SeedHistoricalInviteLink(s.t, s.session.OrgID, enabled).Token.String()
}

func (s *invitationSteps) createInviteeAccount() *models.Account {
	account, err := models.CreateAccount("Invitee User", support.RandomName("invitee")+"@superplane.local")
	require.NoError(s.t, err)
	return account
}

func (s *invitationSteps) loginAs(account *models.Account) {
	s.session.Account = account
	s.session.Login()
}

func (s *invitationSteps) acceptInvite(token string) {
	s.session.Visit("/invite/" + token)
	s.waitForOrganizationRedirect()
}

func (s *invitationSteps) waitForOrganizationRedirect() {
	waitErr := s.session.Page().WaitForURL("**/"+s.session.OrgSlug+"*", pw.PageWaitForURLOptions{
		Timeout: pw.Float(30000),
	})
	require.NoError(s.t, waitErr)
}

func (s *invitationSteps) visitInviteLink(token string) {
	s.session.Visit("/invite/" + token)
}

func (s *invitationSteps) visitMembersSettings() {
	s.session.Visit(fmt.Sprintf("/%s/settings/members", s.session.OrgID.String()))
}

func (s *invitationSteps) followInviteLinkToLogin(token string) {
	s.followInvitationPathToLogin("/invite/" + token)
}

func (s *invitationSteps) followInvitationPathToLogin(path string) {
	s.session.Visit(path)
	waitErr := s.session.Page().WaitForURL("**/login?redirect=**", pw.PageWaitForURLOptions{
		Timeout: pw.Float(30000),
	})
	require.NoError(s.t, waitErr)
}

func (s *invitationSteps) createEmailInvitation(email string) string {
	response := postJSON(s.t, s.session, authenticatedClient(s.t, s.session),
		"/api/v1/organizations/"+s.session.OrgID.String()+"/invitations", map[string]string{"email": email})
	defer response.Body.Close()
	require.Equal(s.t, http.StatusOK, response.StatusCode)
	var payload struct {
		AcceptanceURL string `json:"acceptanceUrl"`
	}
	require.NoError(s.t, json.NewDecoder(response.Body).Decode(&payload))
	link, err := url.Parse(payload.AcceptanceURL)
	require.NoError(s.t, err)
	token, ok := strings.CutPrefix(link.Path, "/invitations/")
	require.True(s.t, ok && token != "", "expected an email invitation link")
	return link.Path
}

func (s *invitationSteps) givenInviteeBelongsToSSOOrganization(email, password string) (string, uuid.UUID) {
	org, err := models.CreateOrganization("SSO Organization", "")
	require.NoError(s.t, err)
	account, err := models.CreateAccount("Invited Member", email)
	require.NoError(s.t, err)
	hash, err := crypto.HashPassword(password)
	require.NoError(s.t, err)
	_, err = models.CreateAccountPasswordAuth(account.ID, hash)
	require.NoError(s.t, err)
	user, err := models.CreateUser(org.ID, account.ID, email, account.Name)
	require.NoError(s.t, err)
	db := database.Conn()
	auth := support.AuthService(s.t)
	owner, err := models.CreateUser(org.ID, s.session.Account.ID, s.session.Account.Email, s.session.Account.Name)
	require.NoError(s.t, err)
	require.NoError(s.t, db.Transaction(func(tx *gorm.DB) error {
		return auth.SetupOrganization(tx, org.ID.String(), owner.ID.String())
	}))
	require.NoError(s.t, auth.AssignRole(user.ID.String(), models.RoleOrgOperator, org.ID.String(), models.DomainTypeOrganization))
	_, err = models.GrantEnterpriseFeatures(db, org.ID, []string{string(licensing.FeatureSSO)}, models.EnterpriseFeatureSourceAdmin, nil)
	require.NoError(s.t, err)
	verifiedAt, method := time.Now(), models.DomainVerificationDNS
	require.NoError(s.t, db.Create(&models.OrganizationDomain{
		OrganizationID: org.ID, Domain: "superplane.local", VerificationToken: "test-verification",
		VerifiedAt: &verifiedAt, VerificationMethod: &method,
	}).Error)
	connection := &models.SSOConnection{
		OrganizationID: org.ID, Protocol: models.SSOProtocolOIDC, Preset: models.SSOPresetGeneric,
		DisplayName: "OIDC", Status: models.SSOStatusActive, Enforcement: models.SSOEnforcementRequired,
		DefaultRole: models.RoleOrgOperator, MaxSessionAgeSeconds: 86400,
		Config: []byte(`{"issuer":"https://idp.example.com","client_id":"client-1"}`),
	}
	require.NoError(s.t, db.Create(connection).Error)
	return org.Slug, connection.ID
}

func (s *invitationSteps) signInWithPassword(email, password string) {
	s.session.Click(q.Text("Log in with password instead"))
	s.session.FillIn(q.Locator(`input[placeholder="Email"]`), email)
	s.session.FillIn(q.Locator(`input[placeholder="Password"]`), password)
	s.session.Click(q.Locator(`button:text-is("Log in")`))
}

func (s *invitationSteps) assertOrganizationRequiresSSO(orgSlug string, connectionID uuid.UUID) {
	start := "**/auth/sso/" + connectionID.String() + "/start?**"
	page := s.session.Page()
	// The browser must reach the SSO start route. The identity provider is outside this test.
	require.NoError(s.t, page.Route(start, func(route pw.Route) {
		_ = route.Fulfill(pw.RouteFulfillOptions{ContentType: pw.String("text/html"), Body: "<p>SSO challenge</p>"})
	}))
	s.session.Visit("/" + orgSlug)
	s.session.AssertText("SSO challenge")
}

func (s *invitationSteps) openSignupForm() {
	s.session.AssertVisible(q.Text("Continue with email"))
	s.session.Click(q.Text("Log in with password instead"))
	s.session.Click(q.Locator(`a:text-is("Sign up")`))
}

func (s *invitationSteps) fillSignupForm(firstName, lastName, email, password string) {
	s.session.FillIn(q.Locator(`input[placeholder="First name"]`), firstName)
	s.session.FillIn(q.Locator(`input[placeholder="Last name"]`), lastName)
	s.session.FillIn(q.Locator(`input[placeholder="Email"]`), email)
	s.session.FillIn(q.Locator(`input[placeholder="Password"]`), password)
	s.session.FillIn(q.Locator(`input[placeholder="Repeat password"]`), password)
}

func (s *invitationSteps) submitSignup() {
	s.session.Click(q.Locator(`button:text-is("Sign up")`))
}

func (s *invitationSteps) assertInviteLinkDisabled() {
	s.session.AssertText("Invitation unavailable")
	s.session.AssertText("invite link disabled")
}

func (s *invitationSteps) assertEmailInvitationRequired() {
	s.session.AssertText("Invitation unavailable")
	s.session.AssertText("This organization uses email invitations. Ask an organization admin for an invitation.")
}

func (s *invitationSteps) assertInviteMemberHidden() {
	s.session.AssertHidden(q.Text("Invite member"))
}

func (s *invitationSteps) assertMemberVisible(email string) {
	s.session.AssertText(email)
}

func (s *invitationSteps) assertNotOrganizationMember(email string) {
	_, err := models.FindActiveUserByEmail(s.session.OrgID.String(), email)
	require.ErrorIs(s.t, err, gorm.ErrRecordNotFound)
}
