package e2e

import (
	"testing"

	pw "github.com/mxschmitt/playwright-go"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/e2e/session"
)

func TestMembersInvitations(t *testing.T) {
	t.Run("owner can invite a member by email", func(t *testing.T) {
		steps := &membersSteps{t: t}
		steps.start()
		steps.visitMembersPage()
		steps.assertInviteMemberVisible()
	})

	t.Run("viewing existing organization members", func(t *testing.T) {
		steps := &membersSteps{t: t}
		steps.start()
		steps.visitMembersPage()
		steps.assertMembersCount("1 member")
		steps.assertMemberVisible("e2e@superplane.local")
	})

	t.Run("organization settings fit and navigate on mobile", func(t *testing.T) {
		steps := &membersSteps{t: t}
		steps.start()
		member := createAccountForRole(t, steps.session, "MobileMember", models.RoleOrgOperator)
		steps.resizeSettingsViewport(375)
		steps.visitGeneralSettings()
		steps.assertGeneralSettingsFit()
		steps.openMembersFromSettingsMenu()
		steps.assertMemberControlsFit(member.Name)
		steps.assertSettingsMenuDismissal()
	})
}

type membersSteps struct {
	t       *testing.T
	session *session.TestSession
}

func (s *membersSteps) start() {
	s.session = ctx.NewSession(s.t)
	s.session.Start()
	require.NoError(s.t, models.EnableExperimentalFeature(s.session.OrgID, features.FeatureFactories))
	s.session.Login()
}

func (s *membersSteps) visitMembersPage() {
	s.session.Visit("/" + s.session.OrgID.String() + "/settings/members")
}

func (s *membersSteps) assertInviteMemberVisible() {
	s.session.AssertText("Invite member")
}

func (s *membersSteps) assertMembersCount(label string) {
	s.session.AssertText(label)
}

func (s *membersSteps) assertMemberVisible(email string) {
	s.session.AssertText(email)
}

func (s *membersSteps) resizeSettingsViewport(width int) {
	require.NoError(s.t, s.session.Page().SetViewportSize(width, 812))
}

func (s *membersSteps) visitGeneralSettings() {
	s.session.Visit("/" + s.session.OrgID.String() + "/settings/general")
}

func (s *membersSteps) assertGeneralSettingsFit() {
	s.assertControlFits("textbox", "Organization Name")
	s.assertControlFits("textbox", "Organization slug")
	s.assertControlFits("button", "Save Changes")
	s.assertSettingsDoNotScrollHorizontally("Settings")
}

func (s *membersSteps) openMembersFromSettingsMenu() {
	require.NoError(s.t, s.settingsControl("link", "Members").WaitFor(pw.LocatorWaitForOptions{State: pw.WaitForSelectorStateHidden}))
	require.NoError(s.t, s.settingsControl("button", "Open settings menu").Click())
	require.NoError(s.t, s.settingsControl("link", "Members").Click())
	require.NoError(s.t, s.settingsControl("dialog", "Organization settings").WaitFor(pw.LocatorWaitForOptions{State: pw.WaitForSelectorStateHidden}))
}

func (s *membersSteps) assertMemberControlsFit(name string) {
	page := s.session.Page()
	member := page.GetByText(name, pw.PageGetByTextOptions{Exact: pw.Bool(true)})
	require.NoError(s.t, member.WaitFor())
	box, err := member.BoundingBox()
	require.NoError(s.t, err)
	require.NotNil(s.t, box)
	require.LessOrEqual(s.t, box.Height, 40.0, "member name should fit on at most two lines")
	s.assertSettingsDoNotScrollHorizontally("Members")
	s.assertControlFits("button", "Invite member")
	require.NoError(s.t, s.settingsControl("button", "Invite member").Click(pw.LocatorClickOptions{Trial: pw.Bool(true)}))
	roleButton := "Role for " + name
	s.assertControlFits("button", roleButton)
	require.NoError(s.t, s.settingsControl("button", roleButton).Click())
	option := s.settingsControl("menuitem", "Operator")
	require.NoError(s.t, option.WaitFor())
	s.assertControlFits("menuitem", "Operator")
	require.NoError(s.t, page.Keyboard().Press("Escape"))
}

func (s *membersSteps) assertSettingsMenuDismissal() {
	page := s.session.Page()
	trigger := s.settingsControl("button", "Open settings menu")
	drawer := s.settingsControl("dialog", "Organization settings")
	require.NoError(s.t, trigger.Click())
	require.NoError(s.t, drawer.WaitFor())
	require.NoError(s.t, page.Keyboard().Press("Escape"))
	require.NoError(s.t, drawer.WaitFor(pw.LocatorWaitForOptions{State: pw.WaitForSelectorStateHidden}))
	require.NoError(s.t, trigger.And(page.Locator(":focus")).WaitFor())

	s.resizeSettingsViewport(767)
	require.NoError(s.t, s.settingsControl("link", "Settings").WaitFor(pw.LocatorWaitForOptions{State: pw.WaitForSelectorStateHidden}))
	require.NoError(s.t, trigger.Click())
	require.NoError(s.t, drawer.WaitFor())
	for _, width := range []int{768, 1280} {
		s.resizeSettingsViewport(width)
		require.NoError(s.t, drawer.WaitFor(pw.LocatorWaitForOptions{State: pw.WaitForSelectorStateHidden}))
		require.NoError(s.t, trigger.WaitFor(pw.LocatorWaitForOptions{State: pw.WaitForSelectorStateHidden}))
		require.NoError(s.t, s.settingsControl("link", "Settings").Click(pw.LocatorClickOptions{Trial: pw.Bool(true)}))
	}
	s.resizeSettingsViewport(375)
	require.NoError(s.t, trigger.Click())
	require.NoError(s.t, drawer.WaitFor())
}

func (s *membersSteps) assertControlFits(role pw.AriaRole, name string) {
	control := s.settingsControl(role, name)
	require.NoError(s.t, control.WaitFor())
	box, err := control.BoundingBox()
	require.NoError(s.t, err)
	require.NotNil(s.t, box, name)
	require.GreaterOrEqual(s.t, box.X, 0.0, name)
	require.LessOrEqual(s.t, box.X+box.Width, 375.0, name)
}

func (s *membersSteps) assertSettingsDoNotScrollHorizontally(heading string) {
	fits, err := s.settingsControl("heading", heading).Evaluate(`heading => {
		for (let element = heading; element; element = element.parentElement) {
			if (element.scrollWidth > element.clientWidth) return false;
		}
		return true;
	}`, nil)
	require.NoError(s.t, err)
	require.Equal(s.t, true, fits, "%s should fit without horizontal scrolling", heading)
}

func (s *membersSteps) settingsControl(role pw.AriaRole, name string) pw.Locator {
	return s.session.Page().GetByRole(role, pw.PageGetByRoleOptions{Name: name, Exact: pw.Bool(true)})
}
