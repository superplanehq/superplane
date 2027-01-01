package factories

import (
	"bytes"
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func ExportFactoryConfiguration(ctx context.Context, organizationID string, req *pb.ExportFactoryConfigurationRequest) (*pb.ExportFactoryConfigurationResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to export stage configuration.")
	}
	var response *pb.ExportFactoryConfigurationResponse
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		target, err := prepareFactoryConfigurationExport(tx, orgID, req.GetFactoryId(), req.GetLineId())
		if err != nil {
			return err
		}
		manifest := exportFactoryConfigurationManifest(target)
		var content bytes.Buffer
		encoder := yaml.NewEncoder(&content)
		encoder.SetIndent(2)
		if err := encoder.Encode(manifest); err != nil {
			return err
		}
		if err := encoder.Close(); err != nil {
			return err
		}
		files := []*pb.FactoryConfigurationFile{{Path: factoryConfigurationManifestPath, Content: content.String()}}
		paths := make([]string, 0, len(manifest.Sources))
		for name := range manifest.Sources {
			paths = append(paths, name)
		}
		slices.Sort(paths)
		for _, name := range paths {
			files = append(files, &pb.FactoryConfigurationFile{Path: name, Content: manifest.Sources[name]})
		}
		response = &pb.ExportFactoryConfigurationResponse{Coverage: factoryConfigurationCoverage, Bundle: &pb.FactoryConfigurationBundle{ManifestPath: factoryConfigurationManifestPath, Files: files}}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to export stage configuration.")
	}
	return response, nil
}

func PlanFactoryConfiguration(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.PlanFactoryConfigurationRequest) (*pb.PlanFactoryConfigurationResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to plan stage configuration.")
	}
	response := &pb.PlanFactoryConfigurationResponse{Coverage: factoryConfigurationCoverage}
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		target, err := loadFactoryConfigurationTarget(tx, orgID, req.GetFactoryId(), req.GetLineId())
		if err != nil {
			return err
		}
		if err := validateFirstApplyModelSource(tx, target.factory); err != nil {
			return err
		}
		target.reads.readOnly = true
		tx = withFactoryAutomationReadInputs(tx, target.reads)
		manifest, diagnostic := parseFactoryConfigurationBundleForProvider(req.GetBundle(), target.factory.SubscriptionProvider())
		if diagnostic == nil {
			diagnostic, err = validateFactoryConfigurationManifest(ctx, tx, deps, manifest, target)
			if err != nil {
				return err
			}
		}
		if diagnostic == nil {
			diagnostic, err = manifest.checkWorkspaceName(tx, target.factory)
			if err != nil {
				return err
			}
		}
		if diagnostic != nil {
			response.Diagnostics = []*pb.FactoryConfigurationDiagnostic{diagnostic}
			return nil
		}
		response.Changes = compareFactoryConfiguration(target, manifest)
		response.BaseStateToken, err = factoryConfigurationToken(target, manifest)
		return err
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to plan stage configuration.")
	}
	return response, nil
}

// ErrFactoryConfigurationStalePlan asks trusted sync to replan the same immutable input.
var ErrFactoryConfigurationStalePlan = grpcerrors.FailedPrecondition(nil, "The configuration or requested input changed. Run plan again before apply.")

func ApplyFactoryConfiguration(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.ApplyFactoryConfigurationRequest) (*pb.ApplyFactoryConfigurationResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to apply stage configuration.")
	}
	var response *pb.ApplyFactoryConfigurationResponse
	var notifications []func()
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireFactoryConfigurationAccess(tx, orgID); err != nil {
			return err
		}
		target, err := lockFactoryConfigurationTarget(tx, orgID, req.GetFactoryId(), req.GetLineId())
		if err != nil {
			return err
		}
		actor := versionOwnerID(ctx)
		if actor == uuid.Nil || deps.AuthService == nil {
			return grpcerrors.PermissionDenied(nil, "Factory update permission is required.")
		}
		allowed, err := deps.AuthService.CheckOrganizationPermission(ctx, actor.String(), orgID.String(), "factories", "update")
		if err != nil {
			return err
		}
		if !allowed {
			return grpcerrors.PermissionDenied(nil, "Factory update permission is required.")
		}
		application := factoryConfigurationApplication{target: target, actor: actor, bundle: req.GetBundle(), baseStateToken: req.GetBaseStateToken()}
		response, notifications, err = application.apply(ctx, tx, deps)
		return err
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, "Failed to apply stage configuration.")
	}
	publishFactoryConfigurationNotifications(notifications)
	return response, nil
}

type factoryConfigurationApplication struct {
	target         *factoryConfigurationTarget
	actor          uuid.UUID
	bundle         *pb.FactoryConfigurationBundle
	baseStateToken string
}

func (application factoryConfigurationApplication) apply(ctx context.Context, tx *gorm.DB, deps IntakeDependencies) (*pb.ApplyFactoryConfigurationResponse, []func(), error) {
	// Keep the saved subscription available until the first apply commits.
	if err := validateFirstApplyModelSource(tx.Clauses(clause.Locking{Strength: "SHARE"}).Session(&gorm.Session{}), application.target.factory); err != nil {
		return nil, nil, err
	}
	manifest, err := application.validatedManifest(ctx, tx, deps)
	if err != nil {
		return nil, nil, err
	}
	token, err := factoryConfigurationToken(application.target, manifest)
	if err != nil {
		return nil, nil, err
	}
	if subtle.ConstantTimeCompare([]byte(application.baseStateToken), []byte(token)) != 1 {
		return nil, nil, ErrFactoryConfigurationStalePlan
	}
	return application.applyManifest(ctx, tx, deps, manifest)
}

func (application factoryConfigurationApplication) validatedManifest(ctx context.Context, tx *gorm.DB, deps IntakeDependencies) (*factoryConfigurationManifest, error) {
	tx = withFactoryAutomationReadInputs(tx, application.target.reads)
	manifest, diagnostic := parseFactoryConfigurationBundleForProvider(application.bundle, application.target.factory.SubscriptionProvider())
	if diagnostic == nil {
		var err error
		diagnostic, err = validateFactoryConfigurationManifest(ctx, tx, deps, manifest, application.target)
		if err != nil {
			return nil, err
		}
	}
	if diagnostic != nil {
		return nil, grpcerrors.InvalidArgument(nil, fmt.Sprintf("%s: %s: %s", diagnostic.Path, diagnostic.Field, diagnostic.Message))
	}
	return manifest, nil
}

// Release the old check before enabling its replacement in the same sync.
// Keep the manifest order for display and for all unrelated automations.
func configurationPublishOrder(automations []factoryConfigurationAutomation) []factoryConfigurationAutomation {
	i := slices.IndexFunc(automations, func(a factoryConfigurationAutomation) bool {
		return a.document != nil && a.document.PublishReviewCheck
	})
	if i < 0 || i == len(automations)-1 {
		return automations
	}
	ordered := slices.Clone(automations)
	copy(ordered[i:], automations[i+1:])
	ordered[len(ordered)-1] = automations[i]
	return ordered
}

func (application factoryConfigurationApplication) applyManifest(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, manifest *factoryConfigurationManifest) (*pb.ApplyFactoryConfigurationResponse, []func(), error) {
	target, actor := application.target, application.actor
	orgID := target.factory.OrganizationID
	response := &pb.ApplyFactoryConfigurationResponse{Coverage: factoryConfigurationCoverage}
	var notifications []func()
	tx = withFactoryAutomationReadInputs(tx, target.reads)
	response.Changes = compareFactoryConfiguration(target, manifest)
	assistantChanged := factoryAssistantChanged(target.factory, manifest.Assistant)
	if len(response.Changes) == 0 && !assistantChanged {
		return response, notifications, nil
	}
	if assistantChanged {
		if err := saveFactoryAssistant(tx, target.factory, manifest.Assistant); err != nil {
			return nil, nil, err
		}
	}
	if len(response.Changes) == 0 {
		return response, notifications, nil
	}
	diagnostic, err := manifest.checkWorkspaceName(tx, target.factory)
	if err != nil {
		return nil, nil, err
	}
	if diagnostic != nil {
		return nil, nil, workspaceNameConflictError(diagnostic)
	}
	if err := target.factory.Update(tx, &manifest.Name, nil, nil); err != nil {
		if errors.Is(err, models.ErrFactoryNameAlreadyExists) {
			return nil, nil, workspaceNameConflictError(manifest.workspaceNameConflict(nil))
		}
		return nil, nil, err
	}
	firstApply := target.factory.IsAwaitingFirstApply()
	if firstApply {
		if err := writeFirstApplyLine(tx, target); err != nil {
			return nil, nil, err
		}
	} else {
		stageNotifications, err := applyFactoryConfigurationStages(tx, target, manifest)
		if err != nil {
			return nil, nil, err
		}
		notifications = append(notifications, stageNotifications...)
	}
	tx = withFactoryConfigurationStageInputs(tx, target, manifest)
	seen := map[uuid.UUID]bool{}
	byKey := factoryConfigurationStagesByKey(manifest)
	for _, stage := range manifest.Stages {
		live := byKey[stage.Key]
		for _, current := range live.automations {
			retained := false
			for _, desiredStage := range manifest.Stages {
				if desiredStage.retained[current.canvas.ID] {
					retained = true
					break
				}
			}
			if retained || seen[current.canvas.ID] {
				continue
			}
			notify, err := removeFactoryConfigurationAutomation(tx, target, current)
			if err != nil {
				return nil, nil, err
			}
			seen[current.canvas.ID] = true
			notifications = append(notifications, notify)
		}
	}
	references := map[string]string{}
	for _, stage := range manifest.Stages {
		live := byKey[stage.Key]
		for _, automation := range stage.Automations {
			if automation.prepared == nil {
				continue
			}
			current := automation.current
			id := uuid.New()
			if current != nil {
				id = current.canvas.ID
			} else {
				_, err := canvases.CreateCanvasWithIDInTransaction(ctx, tx, id, deps.Registry, deps.Encryptor, deps.AuthService, deps.WebhookBaseURL, orgID, automation.Name, automation.prepared.Description, &target.factory.ID, nil, nil)
				if err != nil {
					return nil, nil, err
				}
				canvas, err := models.FindCanvasInTransaction(tx, orgID, id)
				if err != nil {
					return nil, nil, err
				}
				// Phase runners belong to line steps and need no column attachment.
				if !firstApply || stage.Run != automation.ID {
					if err := canvas.SetColumnKey(tx, configurationStagePlacement(live)); err != nil {
						return nil, nil, err
					}
				}
				if automation.displayKey != nil {
					if err := canvas.SetDisplayColumn(tx, *automation.displayKey); err != nil {
						return nil, nil, err
					}
				}
			}
			// Save identities before resolving automation dependencies.
			if current == nil || current.placement != automation.placement {
				if err := saveFactoryConfigurationOwnership(tx, target, live, automation, id); err != nil {
					return nil, nil, err
				}
			}
			references[configurationManifestReference(stage.Key, automation.ID)] = id.String()
		}
	}
	if firstApply {
		if err := bindFirstApplyLineStages(tx, target, manifest, references); err != nil {
			return nil, nil, err
		}
	}
	type pendingReview struct {
		automation factoryConfigurationAutomation
		current    *factoryConfigurationAutomationTarget
		id         uuid.UUID
	}
	var reviews []pendingReview
	for _, stage := range manifest.Stages {
		live := byKey[stage.Key]
		for _, automation := range configurationPublishOrder(stage.Automations) {
			current := automation.current
			if current != nil && automation.displayKey != nil && current.canvas.DisplayColumnKey != *automation.displayKey {
				if err := current.canvas.SetDisplayColumn(tx, *automation.displayKey); err != nil {
					return nil, nil, err
				}
				notifications = append(notifications, func() { canvases.PublishCanvasUpdated(current.canvas) })
			}
			if automation.prepared != nil {
				if current != nil && (seen[current.canvas.ID] || !factoryConfigurationAutomationChanged(current, automation, manifest)) {
					continue
				}
				id, err := uuid.Parse(references[configurationManifestReference(stage.Key, automation.ID)])
				if err != nil {
					return nil, nil, err
				}
				if current != nil {
					seen[current.canvas.ID] = true
				}
				if current != nil && !factoryConfigurationBuiltInChanged(current, automation) {
					if current.canvas.Name != automation.Name {
						if err := renameFactoryConfigurationAutomation(tx, target.factory, current, automation, manifest); err != nil {
							return nil, nil, err
						}
					}
					notifications = append(notifications, func() { canvases.PublishCanvasUpdated(current.canvas) })
					continue
				}
				if automation.prepared.TemplateID == reviewRequestTemplateID {
					reviews = append(reviews, pendingReview{automation, current, id})
					continue
				}
				notify, err := publishFactoryConfigurationBuiltIn(ctx, tx, deps, target, automation, current, id, actor, references)
				if err != nil {
					return nil, nil, err
				}
				notifications = append(notifications, notify)
				continue
			}
			if current == nil {
				source := manifest.Sources[manifest.automationPath(automation.Uses)]
				notify, err := createFactoryConfigurationCustom(ctx, tx, deps, target, live, automation, source, actor)
				if err != nil {
					return nil, nil, err
				}
				notifications = append(notifications, notify)
				continue
			}
			if seen[current.canvas.ID] || !factoryConfigurationAutomationChanged(current, automation, manifest) {
				continue
			}
			seen[current.canvas.ID] = true
			if !factoryConfigurationAutomationContentChanged(current, automation, manifest) {
				if err := renameFactoryConfigurationAutomation(tx, target.factory, current, automation, manifest); err != nil {
					return nil, nil, err
				}
				notifications = append(notifications, func() { canvases.PublishCanvasUpdated(current.canvas) })
				continue
			}

			source := manifest.Sources[manifest.automationPath(automation.Uses)]
			notify, err := applyFactoryConfigurationCustom(ctx, tx, deps, target, current, automation, source, actor)
			if err != nil {
				return nil, nil, err
			}
			if current.placement == automation.placement && factoryConfigurationSuppliedInputsChanged(current, automation.With) {
				if err := saveFactoryConfigurationOwnership(tx, target, live, automation, current.canvas.ID); err != nil {
					return nil, nil, err
				}
			}
			notifications = append(notifications, notify)
		}
	}
	for _, review := range reviews {
		notify, err := publishFactoryConfigurationBuiltIn(ctx, tx, deps, target, review.automation, review.current, review.id, actor, references)
		if err != nil {
			return nil, nil, err
		}
		notifications = append(notifications, notify)
	}
	if firstApply {
		if err := completeFirstApplyConfiguration(ctx, tx, deps, target); err != nil {
			return nil, nil, err
		}
	}
	response.Changed = true
	return response, notifications, nil
}

func workspaceNameConflictError(diagnostic *pb.FactoryConfigurationDiagnostic) error {
	return grpcerrors.AlreadyExists(models.ErrFactoryNameAlreadyExists, fmt.Sprintf("%s: %s: %s", diagnostic.Path, diagnostic.Field, diagnostic.Message))
}

func publishFactoryConfigurationNotifications(notifications []func()) {
	for _, notify := range notifications {
		if notify != nil {
			notify()
		}
	}
}

func applyFactoryConfigurationStages(tx *gorm.DB, target *factoryConfigurationTarget, manifest *factoryConfigurationManifest) ([]func(), error) {
	// Move retained automations before removing their old stages.
	for _, stage := range manifest.Stages {
		for _, automation := range stage.Automations {
			current := automation.current
			if current != nil && current.placement != automation.placement {
				if err := current.canvas.SetColumnKey(tx, automation.placement); err != nil {
					return nil, err
				}
				if automation.prepared == nil {
					if err := saveFactoryConfigurationOwnership(tx, target, stage.resolved, automation, current.canvas.ID); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	if !factoryConfigurationStagesChanged(target, manifest) {
		return nil, nil
	}
	stages := manifest.resolvedStages()
	steps, notifications, err := removeFactoryLineStageAutomations(tx, target.factory, target.line, stages)
	if err != nil {
		return nil, err
	}
	if err := target.line.UpdateConfiguration(tx, nil, steps, nil, stages); err != nil {
		return nil, err
	}
	return notifications, nil
}
