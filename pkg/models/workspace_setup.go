package models

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// LockWorkspaceSetupAllocation serializes workspace key allocation.
func LockWorkspaceSetupAllocation(tx *gorm.DB, key string) error {
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "workspace-setup:"+key).Error
}

// FindInitialWorkspaceDraft finds the creator's sole initial workspace before
// either onboarding flow has configured its repository.
func FindInitialWorkspaceDraft(tx *gorm.DB, organization *Organization, accountID *uuid.UUID) (*Factory, error) {
	if accountID == nil || organization.CreatedByAccountID == nil || *organization.CreatedByAccountID != *accountID {
		return nil, nil
	}
	var workspaces []Factory
	if err := tx.Where("organization_id = ?", organization.ID).Limit(2).Find(&workspaces).Error; err != nil {
		return nil, err
	}
	if len(workspaces) != 1 || !workspaces[0].IsPendingInitialOnboarding() {
		return nil, nil
	}
	draft := &workspaces[0]
	if draft.OnboardingConfigValue().AppRepository != "" || draft.IsAwaitingFirstApply() {
		return nil, nil
	}
	return draft, nil
}

// NameFromInitialWorkspace keeps any name or slug saved since the draft was
// created. Older drafts without a saved identity keep their current name.
func (o *Organization) NameFromInitialWorkspace(tx *gorm.DB, draft *Factory, owner string) error {
	initial := draft.OnboardingConfigValue()
	return o.nameFromInitialIdentity(tx, initial.InitialOrganizationName, initial.InitialOrganizationSlug, owner)
}

func NextWorkspaceSetupName(tx *gorm.DB, org uuid.UUID, base string) (string, error) {
	var names []string
	err := tx.Model(&Factory{}).Where("organization_id = ?", org).Pluck("lower(name)", &names).Error
	if err != nil {
		return "", err
	}
	taken := make(map[string]bool, len(names))
	for _, name := range names {
		taken[name] = true
	}
	name := base
	for suffix := 2; taken[strings.ToLower(name)]; suffix++ {
		name = fmt.Sprintf("%s %d", base, suffix)
	}
	return name, nil
}

func (o *Organization) nameFromInitialIdentity(tx *gorm.DB, initialName, initialSlug, owner string) error {
	if owner == "" || o.Name == owner || o.Name != initialName || o.Slug != initialSlug {
		return nil
	}
	slug, err := GenerateUniqueOrganizationSlug(tx, owner, o.ID)
	if err != nil {
		return err
	}
	o.Name, o.Slug = owner, slug
	return o.UpdateSettings(tx)
}
