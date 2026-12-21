package session

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	pw "github.com/mxschmitt/playwright-go"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	spjwt "github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/licensing"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/test/e2e/browser"
	"github.com/superplanehq/superplane/test/e2e/queries"
)

// TestSession handles per-test actions: db, auth, and page ops.
type TestSession struct {
	t         *testing.T
	browser   *browser.Browser
	page      pw.Page
	timeoutMs float64

	BaseURL string
	OrgID   uuid.UUID
	OrgSlug string
	Account *models.Account
}

const navigationTimeoutMs = 45000

func NewTestSession(t *testing.T, browser *browser.Browser, page pw.Page, timeoutMs float64, baseURL string) *TestSession {
	sess := &TestSession{
		t:         t,
		browser:   browser,
		page:      page,
		timeoutMs: timeoutMs,
		BaseURL:   baseURL,
	}

	sess.TrackPage(page)
	return sess
}

func (s *TestSession) Start() {
	s.resetDatabase()
	s.setupUserAndOrganization()
	middleware.MarkOwnerSetupCompleted()
}

// StartWithoutUser resets the database but does not seed any user or
// organization records. This is useful for flows that expect an empty
// instance, such as the first-run owner setup.
func (s *TestSession) StartWithoutUser() {
	s.resetDatabase()
}

func (s *TestSession) TrackPage(page pw.Page) {
	s.t.Cleanup(func() {
		var screenshot string
		if s.t.Failed() && !s.browser.Retired() {
			screenshot = s.screenshotPath()
			s.t.Logf("Taking screenshot: %s", screenshot)
		}
		if err := s.browser.ClosePage(page, screenshot); err != nil {
			s.t.Errorf("Playwright cleanup: %v", err)
		}
	})
}

// Page exposes the underlying playwright Page to satisfy queries.Runner.
func (s *TestSession) Page() pw.Page { return s.page }

func (s *TestSession) Visit(path string) {
	_, err := s.page.Goto(s.BaseURL+path, pw.PageGotoOptions{
		WaitUntil: pw.WaitUntilStateDomcontentloaded,
		Timeout:   pw.Float(navigationTimeoutMs),
	})
	if err != nil {
		s.t.Fatalf("goto: %v", err)
	}
}

func (s *TestSession) AssertText(text string) {
	locator := s.page.Locator("text=" + text).First()
	if err := locator.WaitFor(pw.LocatorWaitForOptions{State: pw.WaitForSelectorStateVisible, Timeout: pw.Float(s.timeoutMs)}); err != nil {
		s.t.Fatalf("text %q not found: %v", text, err)
	}
}

func (s *TestSession) screenshotPath() string {
	return fmt.Sprintf("/app/tmp/screenshots/%s-%d.png", s.t.Name(), time.Now().UnixMilli())
}

func (s *TestSession) TakeScreenshot() {
	path := s.screenshotPath()
	dir := filepath.Dir(path)

	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.t.Logf("screenshot mkdir %s: %v", dir, err)
		return
	}

	s.t.Logf("Taking screenshot: %s", path)

	if _, err := s.page.Screenshot(pw.PageScreenshotOptions{
		Path:     pw.String(path),
		FullPage: pw.Bool(true),
		Type:     pw.ScreenshotTypePng,
	}); err != nil {
		s.t.Logf("screenshot error: %v", err)
	}
}

func (s *TestSession) Sleep(ms int) {
	s.t.Logf("Sleeping for %d ms", ms)
	time.Sleep(time.Duration(ms) * time.Millisecond)
	s.t.Logf("Woke up after %d ms", ms)
}

func (s *TestSession) resetDatabase() {
	// Guard against truncating a developer's database: the E2E bootstrap
	// points DB_NAME at superplane_test, but if that ever regresses we want
	// a loud failure here instead of silently wiping superplane_dev.
	if err := database.VerifyTestDatabase(database.Conn()); err != nil {
		s.t.Fatalf("reset database: %v", err)
	}

	// The server keeps using its encryption key registry across test sessions.
	// Keep those rows so each session can still encrypt new values.
	// Migrations seed the billing catalog, and organization creation needs it.
	sql := `DO $$
    DECLARE r RECORD;
    BEGIN
        FOR r IN (
            SELECT tablename
            FROM pg_tables
            WHERE schemaname = 'public'
              AND tablename NOT IN ('schema_migrations', 'usage_price_books', 'usage_price_book_rates', 'application_encryption_keys', 'billing_plans', 'plan_feature_definitions')
        ) LOOP
            EXECUTE 'TRUNCATE TABLE ' || quote_ident(r.tablename) || ' RESTART IDENTITY CASCADE';
        END LOOP;
    END$$;`

	err := database.RetryOnDeadlock(5, func() error {
		return database.Conn().Exec(sql).Error
	}, func(attempt int) {
		s.t.Logf("reset database deadlock, retry %d", attempt)
		time.Sleep(time.Duration(attempt) * 200 * time.Millisecond)
	})
	if err != nil {
		s.t.Fatalf("reset database: %v", err)
	}
}

func assignOpenTrial(organizationID uuid.UUID) error {
	db := database.Conn()
	catalog, err := billingmodels.FindBillingPlan(db, billingmodels.BillingPlanTrial)
	if err != nil {
		return err
	}
	now := time.Now()
	end := now.AddDate(0, 0, catalog.TrialLengthDays)
	return db.Model(&billingmodels.OrganizationBillingPlan{}).Where("organization_id = ?", organizationID).Updates(map[string]any{
		"plan":             catalog.ResponsePlan(),
		"plan_id":          catalog.ID,
		"plan_source":      billingmodels.BillingPlanSourceSystem,
		"trial_started_at": now,
		"trial_ends_at":    end,
	}).Error
}

func (s *TestSession) Login() {
	secret := os.Getenv("JWT_SECRET")
	signer := spjwt.NewSigner(secret)
	token, err := authentication.GenerateAccountToken(signer, s.Account.ID.String(), time.Now(), 24*time.Hour)
	if err != nil {
		s.t.Fatalf("jwt: %v", err)
	}

	if err := s.page.Context().AddCookies([]pw.OptionalCookie{{
		Name:     "account_token",
		Value:    token,
		URL:      pw.String(s.BaseURL + "/"),
		HttpOnly: pw.Bool(true),
	}}); err != nil {
		s.t.Fatalf("add cookie: %v", err)
	}
}

func (s *TestSession) setupUserAndOrganization() {
	email := "e2e@superplane.local"
	name := "E2E User"
	account, err := models.FindAccountByEmail(email)
	if err != nil {
		account, err = models.CreateAccount(name, email)
		if err != nil {
			s.t.Fatalf("create account: %v", err)
		}
	}

	orgName := "e2e-org"
	organization, err := models.FindOrganizationByName(orgName)
	if err != nil {
		organization, err = models.CreateOrganization(orgName, "")
		if err != nil {
			s.t.Fatalf("create organization: %v", err)
		}
	}
	// Browser tests run agents. A new company starts on None, so the shared
	// session assigns an open trial before those runs.
	if err := assignOpenTrial(organization.ID); err != nil {
		s.t.Fatalf("assign trial plan: %v", err)
	}

	// New orgs enable factories by default. Classic canvas and Apps home
	// tests must stay on /:org/apps/:id. Factory tests turn the flag on.
	if err := models.DisableExperimentalFeature(organization.ID, features.FeatureFactories); err != nil {
		s.t.Fatalf("disable factories: %v", err)
	}
	if _, err := models.GrantEnterpriseFeatures(database.Conn(), organization.ID, []string{
		string(licensing.FeatureCustomRoles),
		string(licensing.FeatureGroups),
		string(licensing.FeatureSSO),
	}, models.EnterpriseFeatureSourceAdmin, nil); err != nil {
		s.t.Fatalf("grant enterprise features: %v", err)
	}

	user, err := models.FindMaybeDeletedUserByEmail(organization.ID.String(), email)
	if err != nil {
		user, err = models.CreateUser(organization.ID, account.ID, email, name)
		if err != nil {
			s.t.Fatalf("create user: %v", err)
		}
	} else if user.DeletedAt.Valid {
		if err := user.Restore(); err != nil {
			s.t.Fatalf("restore user: %v", err)
		}
	}

	if svc, err := authorization.NewAuthService(); err == nil {
		tx := database.Conn().Begin()
		err = svc.SetupOrganization(tx, organization.ID.String(), user.ID.String())
		if err != nil {
			tx.Rollback()
			s.t.Fatalf("setup organization error: %v", err)
		}

		err = tx.Commit().Error
		if err != nil {
			s.t.Fatalf("commit transaction: %v", err)
		}
	}

	s.OrgID = organization.ID
	s.OrgSlug = organization.Slug
	s.Account = account
}

func (s *TestSession) Click(q queries.Query) {
	s.t.Logf("Clicking button %q", q.Describe())

	if err := q.Run(s).Click(pw.LocatorClickOptions{Timeout: pw.Float(s.timeoutMs)}); err != nil {
		s.t.Fatalf("click button %q: %v", q.Describe(), err)
	}
}

// ClickWithControlOrMeta clicks with the multi-selection modifier (Control on Windows/Linux, Meta on macOS).
func (s *TestSession) ClickWithControlOrMeta(q queries.Query) {
	s.t.Logf("Clicking with ControlOrMeta modifier %q", q.Describe())

	opts := pw.LocatorClickOptions{
		Timeout:   pw.Float(s.timeoutMs),
		Modifiers: []pw.KeyboardModifier{*pw.KeyboardModifierControlOrMeta},
	}
	if err := q.Run(s).Click(opts); err != nil {
		s.t.Fatalf("click with ControlOrMeta %q: %v", q.Describe(), err)
	}
}

func (s *TestSession) FillIn(q queries.Query, value string) {
	s.t.Logf("Filling in %q with %q", q.Describe(), value)

	el := q.Run(s)
	if el == nil {
		s.t.Fatalf("fill in %q: query returned no element", q.Describe())
	}

	if err := el.Fill(value, pw.LocatorFillOptions{Timeout: pw.Float(s.timeoutMs)}); err != nil {
		s.t.Fatalf("fill in %q with %q: %v", q.Describe(), value, err)
	}
}

func (s *TestSession) VisitHomePage() {
	s.Visit("/" + s.OrgID.String() + "/")
}

func (s *TestSession) DragAndDrop(source queries.Query, target queries.Query, offsetX, offsetY int) {
	s.t.Logf("Dragging element %q to %q with offset (%d, %d)", source.Describe(), target.Describe(), offsetX, offsetY)

	srcEl := source.Run(s)
	tgtEl := target.Run(s)

	if err := srcEl.WaitFor(pw.LocatorWaitForOptions{State: pw.WaitForSelectorStateVisible, Timeout: pw.Float(s.timeoutMs)}); err != nil {
		s.t.Fatalf("waiting for source %q to be visible: %v", source.Describe(), err)
	}

	if err := tgtEl.WaitFor(pw.LocatorWaitForOptions{State: pw.WaitForSelectorStateVisible, Timeout: pw.Float(s.timeoutMs)}); err != nil {
		s.t.Fatalf("waiting for target %q to be visible: %v", target.Describe(), err)
	}

	srcBox, err := srcEl.BoundingBox()
	if err != nil || srcBox == nil {
		s.t.Fatalf("getting bounding box of source %q: %v", source.Describe(), err)
	}

	tgtBox, err := tgtEl.BoundingBox()
	if err != nil || tgtBox == nil {
		s.t.Fatalf("getting bounding box of target %q: %v", target.Describe(), err)
	}

	startX := srcBox.X + srcBox.Width/2
	startY := srcBox.Y + srcBox.Height/2
	endX := tgtBox.X + float64(offsetX)
	endY := tgtBox.Y + float64(offsetY)

	if err := s.page.Mouse().Move(startX, startY); err != nil {
		s.t.Fatalf("moving mouse to source %q: %v", source.Describe(), err)
	}
	if err := s.page.Mouse().Down(); err != nil {
		s.t.Fatalf("mouse down on source %q: %v", source.Describe(), err)
	}
	if err := s.page.Mouse().Move(endX, endY, pw.MouseMoveOptions{Steps: pw.Int(10)}); err != nil {
		s.t.Fatalf("moving mouse to target %q: %v", target.Describe(), err)
	}
	if err := s.page.Mouse().Up(); err != nil {
		s.t.Fatalf("mouse up on target %q: %v", target.Describe(), err)
	}
}

func (s *TestSession) AssertVisible(q queries.Query) {
	s.t.Logf("Asserting visibility of %q", q.Describe())

	if err := q.Run(s).WaitFor(pw.LocatorWaitForOptions{State: pw.WaitForSelectorStateVisible, Timeout: pw.Float(s.timeoutMs)}); err != nil {
		s.t.Fatalf("asserting visibility of %q: %v", q.Describe(), err)
	}
}

func (s *TestSession) AssertHidden(q queries.Query) {
	s.t.Logf("Asserting %q is hidden", q.Describe())

	if err := q.Run(s).WaitFor(pw.LocatorWaitForOptions{State: pw.WaitForSelectorStateHidden, Timeout: pw.Float(s.timeoutMs)}); err != nil {
		s.t.Fatalf("asserting %q is hidden: %v", q.Describe(), err)
	}
}

func (s *TestSession) AssertDisabled(q queries.Query) {
	s.t.Logf("Asserting %q is disabled", q.Describe())

	el := q.Run(s)
	disabled, err := el.IsDisabled()
	if err != nil {
		s.t.Fatalf("checking if %q is disabled: %v", q.Describe(), err)
	}
	if !disabled {
		s.t.Fatalf("expected %q to be disabled", q.Describe())
	}
}

func (s *TestSession) PressKey(key string) {
	s.t.Logf("Pressing key %q", key)

	if err := s.page.Keyboard().Press(key); err != nil {
		s.t.Fatalf("pressing key %q: %v", key, err)
	}
}

func (s *TestSession) HoverOver(q queries.Query) {
	s.t.Logf("Hovering over %q", q.Describe())

	if err := q.Run(s).Hover(pw.LocatorHoverOptions{Timeout: pw.Float(s.timeoutMs)}); err != nil {
		s.t.Fatalf("hover over %q: %v", q.Describe(), err)
	}
}

func (s *TestSession) WaitUntilURLDoesNotContain(part string) {
	deadline := time.Now().Add(time.Duration(s.timeoutMs) * time.Millisecond)
	for time.Now().Before(deadline) {
		if !strings.Contains(s.page.URL(), part) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.t.Fatalf("timed out waiting for URL to drop %q, last URL was %q", part, s.page.URL())
}

// WaitUntilURLContains polls until the current URL contains part. Use this
// for redirects that a single-page app resolves after several async requests
// (for example, the post-login redirect into an organization), where a fixed
// sleep is not enough.
func (s *TestSession) WaitUntilURLContains(part string) {
	deadline := time.Now().Add(time.Duration(s.timeoutMs) * time.Millisecond)
	for time.Now().Before(deadline) {
		if strings.Contains(s.page.URL(), part) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	s.t.Fatalf("timed out waiting for URL to contain %q, last URL was %q", part, s.page.URL())
}

func (s *TestSession) AssertURLContains(part string) {
	s.t.Logf("Asserting URL contains %q", part)
	current := s.page.URL()
	if !strings.Contains(current, part) {
		s.t.Fatalf("expected URL to contain %q, got %q", part, current)
	}
}

// WaitForBrowserPath polls until the URL path (ignoring query and fragment) equals expectedPath
// after normalizing trailing slashes. expectedPath is typically an app pathname such as
// "/<orgID>/apps/<appID>" (not including the origin or query string).
func (s *TestSession) WaitForBrowserPath(expectedPath string) {
	want := normalizeE2EBrowserPath(expectedPath)
	deadline := time.Now().Add(time.Duration(s.timeoutMs) * time.Millisecond)

	for time.Now().Before(deadline) {
		u, err := url.Parse(s.page.URL())
		if err == nil {
			if normalizeE2EBrowserPath(u.Path) == want {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}

	s.t.Fatalf("timed out waiting for browser path %q, last URL was %q", want, s.page.URL())
}

func normalizeE2EBrowserPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return "/"
	}
	return strings.TrimSuffix(p, "/")
}

func (s *TestSession) ScrollToTheBottomOfPage() {
	s.t.Log("Scrolling to the bottom of the page")

	script := `
		() => {
			try {
				// Scroll main window
				const doc = document.scrollingElement || document.documentElement || document.body;
				if (doc) {
					doc.scrollTo(0, doc.scrollHeight);
				}

				// Also scroll any large scrollable containers
				const candidates = Array.from(document.querySelectorAll('*'))
					.filter(el => {
						const style = window.getComputedStyle(el);
						return (style.overflowY === 'auto' || style.overflowY === 'scroll') && el.scrollHeight > el.clientHeight;
					});

				for (const el of candidates) {
					el.scrollTop = el.scrollHeight;
				}
			} catch (e) {
				console.error('scroll error', e);
			}
		}
	`

	if _, err := s.page.Evaluate(script, nil); err != nil {
		s.t.Fatalf("scrolling to the bottom of the page: %v", err)
	}

	time.Sleep(300 * time.Millisecond)
}
