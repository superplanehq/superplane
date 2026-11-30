package factories

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"gorm.io/gorm"
)

func UpdateFactory(ctx context.Context, organizationID string, req *pb.UpdateFactoryRequest) (*pb.UpdateFactoryResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory")
	}

	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory")
	}

	err = db.Transaction(func(tx *gorm.DB) error {
		factory, err = models.LockAutomationFactory(tx, orgID, factory.ID)
		if err != nil {
			return err
		}
		if req.Name != nil && strings.TrimSpace(req.GetName()) != factory.Name {
			if err := workspaceconfig.RequireManualEdit(tx, factory); err != nil {
				return err
			}
		}
		if err := factory.Update(tx, req.Name, req.Description, req.Key); err != nil {
			return err
		}

		if req.GetClearHostedSpendBudget() {
			if err := factory.UpdateHostedSpendBudget(tx, nil); err != nil {
				return err
			}
		} else if req.HostedSpendBudgetCents != nil {
			if err := factory.UpdateHostedSpendBudget(tx, req.HostedSpendBudgetCents); err != nil {
				return err
			}
		}

		if req.Planning != nil {
			planning, err := factoryPlanningFromProto(req.Planning)
			if err != nil {
				return err
			}
			if err := rejectAutoStartLineOutsideFactory(tx, factory, planning.AutoStartLineID); err != nil {
				return err
			}
			if err := factory.UpdatePlanning(tx, planning); err != nil {
				return err
			}
		}

		if req.PublicBadgeEnabled != nil {
			if err := factory.UpdatePublicBadgeEnabled(tx, req.GetPublicBadgeEnabled()); err != nil {
				return err
			}
		}
		if req.PublicBadgeShowCost != nil {
			if err := factory.UpdatePublicBadgeShowCost(tx, req.GetPublicBadgeShowCost()); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory")
	}

	lines, err := factory.ListLines(db)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory")
	}

	serialized, err := serializeFactoryWithLineMetrics(db, factory, lines)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory")
	}

	return &pb.UpdateFactoryResponse{
		Factory: serialized,
	}, nil
}

func rejectAutoStartLineOutsideFactory(db *gorm.DB, factory *models.Factory, lineID *uuid.UUID) error {
	if lineID == nil {
		return nil
	}
	if _, err := factory.FindLine(db, *lineID); err != nil {
		if errors.Is(err, models.ErrFactoryLineNotFound) {
			return invalidArgument("auto_start_line_id is not a line in this workspace")
		}
		return err
	}
	return nil
}
