package e2e

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	q "github.com/superplanehq/superplane/test/e2e/queries"
	"github.com/superplanehq/superplane/test/e2e/session"
)

// skipRemainingOwnerSetupSteps clicks License, SMTP, and Fleet skip controls
// after the owner account exists. License can continue on its own when keys
// fail or a managed license is already set, so this waits for whichever skip
// control is visible until workspace setup opens.
func skipRemainingOwnerSetupSteps(t *testing.T, sess *session.TestSession) {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(sess.Page().URL(), "/workspaces/new") {
			return
		}

		clicked := false
		for _, id := range []string{
			"owner-setup-license-skip",
			"owner-setup-smtp-skip",
			"owner-setup-fleet-skip",
		} {
			visible, err := sess.Page().GetByTestId(id).IsVisible()
			if err != nil || !visible {
				continue
			}
			sess.Click(q.TestID(id))
			clicked = true
			break
		}
		if !clicked {
			sess.Sleep(200)
		}
	}
	t.Fatalf("timed out skipping owner setup steps, last URL was %q", sess.Page().URL())
}

func TestOwnerSetupFlow(t *testing.T) {
	t.Cleanup(func() {
		middleware.MarkOwnerSetupCompleted()
	})
	t.Run("completing owner setup via UI creates owner and opens workspace setup", func(t *testing.T) {
		steps := &ownerSetupSteps{t: t}
		steps.start()
		steps.visitRootPage()
		steps.assertRedirectedToSetup()
		steps.visitSetupPage()
		steps.fillInOwnerDetailsAndSubmit("owner@example.com", "Owner", "User", "Password1")
		steps.assertOwnerAndOrganizationCreated()
		steps.assertRedirectedToWorkspaceSetup()
		steps.assertOwnerSetupIsNoLongerRequired()
	})

	t.Run("can login with email and password after owner setup", func(t *testing.T) {
		steps := &ownerSetupSteps{t: t}
		steps.start()
		steps.visitRootPage()
		steps.assertRedirectedToSetup()
		steps.visitSetupPage()
		steps.fillInOwnerDetailsAndSubmit("owner@example.com", "Owner", "User", "Password1")
		steps.assertOwnerAndOrganizationCreated()
		steps.assertRedirectedToOrganization()
		steps.clearCookies()
		steps.visitLoginPage()
		steps.fillInEmailAndPassword("owner@example.com", "Password1")
		steps.submitLoginForm()
		steps.assertRedirectedToOrganization()
	})
}

type ownerSetupSteps struct {
	t       *testing.T
	session *session.TestSession
	orgSlug string
}

func (s *ownerSetupSteps) start() {
	middleware.ResetOwnerSetupStateForTests()

	s.session = ctx.NewSession(s.t)
	s.session.StartWithoutUser()
}

func (s *ownerSetupSteps) visitSetupPage() {
	s.session.Visit("/setup")
}

func (s *ownerSetupSteps) visitRootPage() {
	s.session.Visit("/")
}

func (s *ownerSetupSteps) assertRedirectedToSetup() {
	// Give the router a moment to handle the redirect.
	for i := 0; i < 10; i++ {
		currentURL := s.session.Page().URL()
		if strings.Contains(currentURL, "/setup") {
			return
		}
		s.session.Sleep(200)
	}

	currentURL := s.session.Page().URL()
	assert.Contains(s.t, currentURL, "/setup", "expected to be redirected to owner setup")
}

func (s *ownerSetupSteps) fillInOwnerDetailsAndSubmit(email, firstName, lastName, password string) {
	s.fillInOwnerDetails(email, firstName, lastName, password)
	s.session.Click(q.Text("Continue"))
	s.waitForSetupToComplete()
	skipRemainingOwnerSetupSteps(s.t, s.session)
}

func (s *ownerSetupSteps) fillInOwnerDetails(email, firstName, lastName, password string) {
	s.session.FillIn(q.Locator(`input[type="email"]`), email)
	s.session.FillIn(q.Locator(`input[placeholder="First name"]`), firstName)
	s.session.FillIn(q.Locator(`input[placeholder="Last name"]`), lastName)
	s.session.FillIn(q.Locator(`input[placeholder="Password"]`), password)
	s.session.FillIn(q.Locator(`input[placeholder="Confirm password"]`), password)
}

func (s *ownerSetupSteps) waitForSetupToComplete() {
	// Poll for up to 10 seconds, checking every 200ms
	for i := 0; i < 50; i++ {
		var orgCount int64
		err := database.Conn().Model(&models.Organization{}).Count(&orgCount).Error
		if err == nil && orgCount > 0 {
			// Setup completed - give it a moment for redirect
			s.session.Sleep(500)
			return
		}
		s.session.Sleep(200)
	}
	// If we get here, setup didn't complete in time
	s.t.Log("Warning: Setup may not have completed - proceeding with assertions")
}

func (s *ownerSetupSteps) assertOwnerAndOrganizationCreated() {
	var userCount int64
	var orgCount int64
	var accountsCount int64

	err := database.Conn().Model(&models.User{}).Count(&userCount).Error
	assert.NoError(s.t, err, "count users")
	assert.Equal(s.t, int64(1), userCount, "expected exactly one user to be created")

	err = database.Conn().Model(&models.Organization{}).Count(&orgCount).Error
	assert.NoError(s.t, err, "count organizations")
	assert.Equal(s.t, int64(1), orgCount, "expected exactly one organization to be created")

	err = database.Conn().Model(&models.Account{}).Count(&accountsCount).Error
	assert.NoError(s.t, err, "count organizations")
	assert.Equal(s.t, int64(1), accountsCount, "expected exactly one account to be created")

	org, err := models.FindOrganizationByName("Demo")
	assert.NoError(s.t, err, "find organization Demo")

	s.orgSlug = org.Slug
}

func (s *ownerSetupSteps) assertRedirectedToWorkspaceSetup() {
	s.session.WaitUntilURLContains("/" + s.orgSlug + "/workspaces/new")
}

func (s *ownerSetupSteps) assertRedirectedToOrganization() {
	// The app lands on "/" first and then resolves the organization redirect
	// after several async requests, so poll instead of checking once.
	s.session.WaitUntilURLContains("/" + s.orgSlug)
}

func (s *ownerSetupSteps) assertOwnerSetupIsNoLongerRequired() {
	required := middleware.IsOwnerSetupRequired()
	assert.False(s.t, required, "owner setup should no longer be required after completion")
}

func (s *ownerSetupSteps) clearCookies() {
	err := s.session.Page().Context().ClearCookies()
	assert.NoError(s.t, err, "clear cookies")
}

func (s *ownerSetupSteps) visitLoginPage() {
	s.session.Visit("/login")
	s.session.Sleep(500) // wait for page load
}

func (s *ownerSetupSteps) fillInEmailAndPassword(email, password string) {
	// With magic code enabled, toggle to password form first,
	// then fill in the fields that belong to it.
	s.session.Click(q.Text("Log in with password instead"))
	s.session.Sleep(300)
	s.session.FillIn(q.Locator(`input[type="email"]`), email)
	s.session.FillIn(q.Locator(`input[type="password"]`), password)
}

func (s *ownerSetupSteps) submitLoginForm() {
	s.session.Click(q.Locator(`button:text-is("Log in")`))
	s.session.Sleep(1000) // wait for redirect
}
