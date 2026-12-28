package e2e

import (
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	pw "github.com/mxschmitt/playwright-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	q "github.com/superplanehq/superplane/test/e2e/queries"
	"github.com/superplanehq/superplane/test/e2e/session"
	"github.com/superplanehq/superplane/test/support"
)

func TestMagicLinkBrowserHandoff(t *testing.T) {
	t.Run("rejected link keeps credentials out of telemetry", func(t *testing.T) {
		steps := &magicCodeSteps{t: t}
		steps.start()
		steps.assertRejectedLinkDoesNotLeak()
	})
	t.Run("valid link retries on reload after a network failure", func(t *testing.T) {
		steps := &magicCodeSteps{t: t}
		steps.start()
		steps.followLegacyMagicLinkWithNetworkFailure("e2e@superplane.local")
		steps.reloadLoginAfterVerificationFailure()
		steps.assertRedirectedToOrganization()
	})
	t.Run("new account reaches welcome destination", func(t *testing.T) {
		steps := &magicCodeSteps{t: t}
		steps.start()
		email := support.RandomName("magic") + "@superplane.local"
		steps.followSignupMagicLink(email, "")
		steps.session.WaitForBrowserPath("/onboarding")
		steps.assertAccountCreated(email)
	})
	t.Run("new account keeps its invitation destination", func(t *testing.T) {
		steps := &magicCodeSteps{t: t}
		steps.start()
		email := support.RandomName("magic") + "@superplane.local"
		invitations := &invitationSteps{t: t, session: steps.session}
		destination := invitations.createEmailInvitation(email)
		steps.followSignupMagicLink(email, destination)
		steps.assertRedirectedToOrganization()
		_, err := models.FindActiveUserByEmail(steps.session.OrgID.String(), email)
		require.NoError(t, err)
	})
}

func (s *magicCodeSteps) followSignupMagicLink(email string, destination string) {
	s.t.Helper()
	query := url.Values{"token": {s.issueMagicLink(email)}, "signup": {"true"}}
	if destination != "" {
		query.Set("redirect", destination)
	}
	s.session.Visit("/auth/magic-code/verify?" + query.Encode())
}

func (s *magicCodeSteps) followLegacyMagicLinkWithNetworkFailure(email string) {
	s.t.Helper()
	page := s.session.Page()
	require.NoError(s.t, page.Route("**/auth/magic-code/verify", func(route pw.Route) {
		if err := route.Abort("failed"); err != nil {
			s.t.Errorf("abort verification request: %v", err)
		}
	}, 1))
	query := url.Values{"magic_link_token": {s.issueMagicLink(email)}}
	s.session.Visit("/login?" + query.Encode())
}

func (s *magicCodeSteps) reloadLoginAfterVerificationFailure() {
	s.t.Helper()
	page := s.session.Page()
	s.session.AssertVisible(q.Text("Could not verify the link. Reload this page to try again."))
	require.Equal(s.t, s.session.BaseURL+"/login", page.URL())
	_, err := page.Reload()
	require.NoError(s.t, err)
}

func (s *magicCodeSteps) issueMagicLink(email string) string {
	s.t.Helper()
	const code = "543210"
	s.insertKnownMagicCode(email, code)
	token, err := jwt.NewSigner(os.Getenv("JWT_SECRET")).GenerateWithClaims(time.Minute, map[string]string{
		"email": email, "code": code, "type": "magic_link",
	})
	require.NoError(s.t, err)
	return token
}

func (s *magicCodeSteps) assertRejectedLinkDoesNotLeak() {
	s.t.Helper()
	token, err := jwt.NewSigner("wrong-test-key").GenerateWithClaims(time.Minute, map[string]string{
		"email": "e2e@superplane.local", "code": "543210", "type": "magic_link",
	})
	require.NoError(s.t, err)
	const invite = "synthetic-invitation-credential"
	page := s.session.Page()
	envelopes := make(chan string, 32)
	verification := make(chan pw.Route, 4)
	require.NoError(s.t, page.AddInitScript(pw.Script{Content: pw.String(`
		Object.defineProperty(window, "SUPERPLANE_SENTRY_DSN", {
			set() {},
			get() {
				window.sentryStartupURL = location.href;
				return "https://public@telemetry.invalid/1";
			},
		});
	`)}))
	// End the SDK's transport in memory, without contacting a telemetry server.
	require.NoError(s.t, page.Route("https://telemetry.invalid/api/1/envelope/**", func(route pw.Route) {
		body, err := route.Request().PostData()
		if err != nil {
			s.t.Errorf("read telemetry envelope: %v", err)
		}
		select {
		case envelopes <- body:
		default:
		}
		_ = route.Fulfill(pw.RouteFulfillOptions{Status: pw.Int(200), Headers: map[string]string{"access-control-allow-origin": "*"}})
	}))
	require.NoError(s.t, page.Route("**/auth/magic-code/verify**", func(route pw.Route) {
		if route.Request().Method() != http.MethodPost {
			_ = route.Continue()
			return
		}
		verification <- route
	}))

	query := url.Values{"token": {token}, "redirect": {"/invitations/" + invite}}
	s.session.Visit("/auth/magic-code/verify?" + query.Encode())
	var pending pw.Route
	select {
	case pending = <-verification:
	case <-time.After(10 * time.Second):
		s.t.Fatal("magic-link verification did not start")
	}
	postData, err := pending.Request().PostData()
	require.NoError(s.t, err)
	body, err := url.ParseQuery(postData)
	require.NoError(s.t, err)
	require.Equal(s.t, token, body.Get("token"))
	require.NotContains(s.t, pending.Request().URL(), token)
	cleanURL := s.session.BaseURL + "/login?redirect=%2Finvitations%2F" + invite
	startupURL, err := page.Evaluate("window.sentryStartupURL")
	require.NoError(s.t, err)
	require.Equal(s.t, cleanURL, startupURL)
	require.Equal(s.t, cleanURL, page.URL())

	_, err = page.Evaluate(`([token, invite]) => {
		const clean = location.href;
		history.replaceState(history.state, "", location.origin + "/invite/" + invite + "#magic_link_token=" + token);
		history.replaceState(history.state, "", clean);
	}`, []string{token, invite})
	require.NoError(s.t, err)
	s.assertTelemetryEnvelope(envelopes, "verification pending", token, invite, `"to":"/invite/[redacted]"`)

	require.NoError(s.t, pending.Continue())
	s.session.AssertVisible(q.Text("Invalid or expired link. Request a new verification code."))
	s.assertMagicCodeFormVisible()
	require.Equal(s.t, cleanURL, page.URL())
	s.assertTelemetryEnvelope(envelopes, "verification rejected", token, invite, "/auth/magic-code/verify?redirect=")
	require.Empty(s.t, verification, "verification must only run once")
	_, err = page.Reload()
	require.NoError(s.t, err)
	s.assertMagicCodeFormVisible()
	require.Empty(s.t, verification, "reloading must not retry a rejected token")
}

func (s *magicCodeSteps) assertTelemetryEnvelope(envelopes <-chan string, message, token, invite, expectedContext string) {
	s.t.Helper()
	_, err := s.session.Page().Evaluate("message => console.error(message)", message)
	require.NoError(s.t, err)
	timeout := time.After(5 * time.Second)
	for {
		select {
		case envelope := <-envelopes:
			require.NotContains(s.t, envelope, token)
			require.NotContains(s.t, envelope, invite)
			if strings.Contains(envelope, `"message":"`+message+`"`) {
				require.Contains(s.t, envelope, expectedContext)
				return
			}
		case <-timeout:
			s.t.Fatalf("no telemetry envelope for %q", message)
		}
	}
}

func TestMagicCodeLogin(t *testing.T) {
	t.Run("back button returns to email step", func(t *testing.T) {
		steps := &magicCodeSteps{t: t}
		steps.start()
		steps.visitLoginPage()
		steps.enterEmailAndRequestCode("e2e@superplane.local")
		steps.assertCodeStepVisible()
		steps.clickBackToEmail()
		steps.assertMagicCodeFormVisible()
	})

	t.Run("existing user can login with magic code", func(t *testing.T) {
		steps := &magicCodeSteps{t: t}
		steps.start()
		steps.visitLoginPage()
		email := "e2e@superplane.local"
		steps.enterEmailAndRequestCode(email)
		steps.insertKnownMagicCode(email, "123456")
		steps.enterCodeAndSubmit("123456")
		steps.assertRedirectedToOrganization()
	})

	t.Run("new user can sign up with magic code via invite link", func(t *testing.T) {
		steps := &magicCodeSteps{t: t}
		steps.start()
		inviteToken := steps.seedInviteLink()
		email := support.RandomName("magic") + "@superplane.local"
		steps.followInviteLinkToLogin(inviteToken)
		steps.enterEmailAndRequestCode(email)
		steps.insertKnownMagicCode(email, "654321")
		steps.enterCodeAndSubmit("654321")
		steps.assertAccountCreated(email)
	})

	t.Run("invalid code shows error message", func(t *testing.T) {
		steps := &magicCodeSteps{t: t}
		steps.start()
		steps.visitLoginPage()
		email := "e2e@superplane.local"
		steps.enterEmailAndRequestCode(email)
		steps.insertKnownMagicCode(email, "111111")
		steps.enterCodeAndSubmit("999999")
		steps.assertInvalidCodeError()
	})

	t.Run("can toggle to password login and back", func(t *testing.T) {
		steps := &magicCodeSteps{t: t}
		steps.start()
		steps.visitLoginPage()
		steps.assertMagicCodeFormVisible()
		steps.clickPasswordLoginToggle()
		steps.assertPasswordFormVisible()
		steps.clickMagicCodeToggle()
		steps.assertMagicCodeFormVisible()
	})

	t.Run("new user on login receives a code and creates an account", func(t *testing.T) {
		steps := &magicCodeSteps{t: t}
		steps.start()
		steps.visitLoginPage()
		email := support.RandomName("magic") + "@superplane.local"
		steps.enterEmailAndRequestCode(email)
		steps.assertCodeStepVisible()
		steps.assertMagicCodeCount(email, 1)
		steps.insertKnownMagicCode(email, "222222")
		steps.enterCodeAndSubmit("222222")
		steps.assertAccountCreated(email)
	})

	t.Run("new user on signup receives a code", func(t *testing.T) {
		steps := &magicCodeSteps{t: t}
		steps.start()
		steps.visitSignupPage()
		email := support.RandomName("magic") + "@superplane.local"
		steps.enterEmailAndRequestCode(email)
		steps.assertCodeStepVisible()
		steps.assertMagicCodeCount(email, 1)
	})
}

type magicCodeSteps struct {
	t       *testing.T
	session *session.TestSession
}

func (s *magicCodeSteps) start() {
	s.session = ctx.NewSession(s.t)
	s.session.Start()
}

func (s *magicCodeSteps) visitLoginPage() {
	s.session.Visit("/login")
	s.session.Sleep(500)
}

func (s *magicCodeSteps) visitSignupPage() {
	s.session.Visit("/signup")
	s.session.Sleep(500)
}

func (s *magicCodeSteps) assertMagicCodeFormVisible() {
	s.session.AssertVisible(q.Text("Continue with email"))
	s.session.AssertVisible(q.Locator(`input[type="email"]`))
}

func (s *magicCodeSteps) enterEmailAndRequestCode(email string) {
	s.session.FillIn(q.Locator(`input[type="email"]`), email)
	s.session.Click(q.Text("Continue with email"))
	s.session.Sleep(500)
}

func (s *magicCodeSteps) assertCodeStepVisible() {
	s.session.AssertVisible(q.Text("Check your email"))
	s.session.AssertVisible(q.Locator(`input[name="code"]`))
	s.session.AssertVisible(q.Text("Use a different email"))
}

func (s *magicCodeSteps) clickBackToEmail() {
	s.session.Click(q.Text("Use a different email"))
	s.session.Sleep(300)
}

// insertKnownMagicCode inserts a magic code with a known plaintext value
// directly into the database. This bypasses the email delivery flow,
// allowing the e2e test to enter the code in the UI.
func (s *magicCodeSteps) insertKnownMagicCode(email, code string) {
	codeHash := crypto.HashToken(code)
	expiresAt := time.Now().Add(10 * time.Minute)
	_, err := models.CreateAccountMagicCode(strings.ToLower(strings.TrimSpace(email)), codeHash, expiresAt)
	if err != nil {
		s.t.Fatalf("insert known magic code: %v", err)
	}
}

func (s *magicCodeSteps) enterCodeAndSubmit(code string) {
	s.session.FillIn(q.Locator(`input[name="code"]`), code)
	s.session.Click(q.Locator(`button:text-is("Log in")`))
	s.session.Sleep(1500)
}

func (s *magicCodeSteps) assertMagicCodeCount(email string, expected int64) {
	count, err := models.CountRecentMagicCodes(strings.ToLower(strings.TrimSpace(email)), time.Now().Add(-time.Hour))
	require.NoError(s.t, err)
	assert.Equal(s.t, expected, count)
}

func (s *magicCodeSteps) assertRedirectedToOrganization() {
	// The app lands on "/" first and then resolves the organization redirect
	// after several async requests, so poll instead of checking once.
	s.session.WaitUntilURLContains("/" + s.session.OrgSlug)
}

func (s *magicCodeSteps) assertAccountCreated(email string) {
	var count int64
	err := database.Conn().Model(&models.Account{}).Where("email = ?", email).Count(&count).Error
	assert.NoError(s.t, err)
	assert.Equal(s.t, int64(1), count, "expected account to be created for %s", email)
}

func (s *magicCodeSteps) assertInvalidCodeError() {
	s.session.AssertVisible(q.Text("Invalid or expired code"))
}

func (s *magicCodeSteps) clickPasswordLoginToggle() {
	s.session.Click(q.Text("Log in with password instead"))
	s.session.Sleep(300)
}

func (s *magicCodeSteps) assertPasswordFormVisible() {
	s.session.AssertVisible(q.Locator(`input[type="password"]`))
	s.session.AssertVisible(q.Locator(`button:text-is("Log in")`))
}

func (s *magicCodeSteps) clickMagicCodeToggle() {
	s.session.Click(q.Text("Log in with a verification code instead"))
	s.session.Sleep(300)
}

func (s *magicCodeSteps) seedInviteLink() string {
	return support.SeedHistoricalInviteLink(s.t, s.session.OrgID, true).Token.String()
}

func (s *magicCodeSteps) followInviteLinkToLogin(token string) {
	s.session.Visit("/login?redirect=" + url.QueryEscape("/invite/"+token))
	s.session.Sleep(500)
}
