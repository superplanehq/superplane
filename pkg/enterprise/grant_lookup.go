package enterprise

import (
	"context"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/licensing"
	"github.com/superplanehq/superplane/pkg/models"
)

// DatabaseGrantLookup reads organization Enterprise grants from the database.
type DatabaseGrantLookup struct{}

func (DatabaseGrantLookup) HasGrant(ctx context.Context, orgID uuid.UUID, feature licensing.Feature) (bool, error) {
	granted, err := models.HasOrganizationEnterpriseFeature(database.DB(ctx), orgID, string(feature))
	if err != nil || granted || !planCanGrant(feature) || !billing.Enabled() {
		return granted, err
	}
	features, err := billing.ResolveProductFeatures(database.DB(ctx), orgID)
	return features[string(feature)], err
}

func planCanGrant(feature licensing.Feature) bool {
	return feature == licensing.FeatureCustomRoles || feature == licensing.FeatureGroups
}
