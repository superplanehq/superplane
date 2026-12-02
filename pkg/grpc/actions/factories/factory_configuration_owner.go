package factories

import (
	"errors"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/utils"
	"gorm.io/gorm"
)

func resolveConfigurationOwnerEmail(tx *gorm.DB, factory *models.Factory, email, field string) (string, error) {
	if email == "" {
		return "", nil
	}
	email = utils.NormalizeEmail(email)
	user, err := factoryAutomationPolicy(tx, factory, "configuration-owner-email", []any{email}, func() (*models.User, error) {
		return models.FindActiveUserByEmailInTransaction(tx, factory.OrganizationID.String(), email)
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", configurationSettingError(field, "Use the email of an active organization member.")
	}
	if err != nil {
		return "", err
	}
	return user.ID.String(), nil
}

func exportConfigurationOwnerEmail(tx *gorm.DB, factory *models.Factory, owner, field string) (string, error) {
	if owner == "" {
		return "", nil
	}
	id, err := uuid.Parse(owner)
	if err != nil {
		return "", configurationSettingError(field, "The default task owner ID is invalid. Select an active organization member.")
	}
	user, err := factoryAutomationPolicy(tx, factory, "configuration-owner-id", []any{id}, func() (*models.User, error) {
		return models.FindActiveUserByIDInTransaction(tx, factory.OrganizationID.String(), id.String())
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", configurationSettingError(field, "The default task owner must be an active organization member.")
	}
	if err != nil {
		return "", err
	}
	if !user.IsHuman() || utils.NormalizeEmail(user.GetEmail()) == "" {
		return "", configurationSettingError(field, "The default task owner must be a person with an email address.")
	}
	return utils.NormalizeEmail(user.GetEmail()), nil
}
