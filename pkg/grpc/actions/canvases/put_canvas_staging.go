package canvases

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"reflect"
	"slices"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/configuration/canvasconfig"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/yaml"
	yamlv3 "gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

const CurrentStagingCannotBeDiscardedMessage = "current staging cannot be discarded"
const StagedCanvasChangedMessage = "staged canvas changed"

func PutCanvasStaging(ctx context.Context, db *gorm.DB, canvas *models.Canvas, operations []*pb.CanvasRepositoryFileOperation) (*pb.StagingSummary, error) {
	return StageCanvasFiles(ctx, db, canvas, operations, StagingOptions{})
}

func PutCanvasStagingReplacingStale(ctx context.Context, db *gorm.DB, canvas *models.Canvas, operations []*pb.CanvasRepositoryFileOperation) (*pb.StagingSummary, error) {
	return StageCanvasFiles(ctx, db, canvas, operations, StagingOptions{ReplaceIfStale: true})
}

type StagingOptions struct {
	Registry         *registry.Registry
	ReplaceIfStale   bool
	ExpectedRevision string
}

func StageCanvasFiles(ctx context.Context, db *gorm.DB, canvas *models.Canvas, operations []*pb.CanvasRepositoryFileOperation, options StagingOptions) (*pb.StagingSummary, error) {
	user, ok := authentication.GetUserIdFromMetadata(ctx)
	if !ok {
		return nil, grpcerrors.Unauthenticated(nil, "user not authenticated")
	}

	userID := uuid.MustParse(user)

	validated, err := validatedStagedSpecOperations(operations)
	if err != nil {
		return nil, err
	}

	err = db.Transaction(func(tx *gorm.DB) error {
		if err := models.LockStagedFilesForUser(tx, canvas.ID, userID); err != nil {
			return grpcerrors.Internal(err, "failed to stage")
		}

		liveVersion, err := models.FindLiveCanvasVersionInTransaction(tx, canvas.ID)
		if err != nil {
			return grpcerrors.Internal(err, "failed to load live version")
		}
		rows, err := models.ListStagedFilesForUser(tx, canvas.ID, userID)
		if err != nil {
			return grpcerrors.Internal(err, "failed to load staging")
		}
		if options.ExpectedRevision != "" && models.CanvasDraftRevision(liveVersion.ID, rows) != options.ExpectedRevision {
			return grpcerrors.FailedPrecondition(nil, StagedCanvasChangedMessage)
		}

		if len(rows) > 0 {
			current := rows[0].BaseVersionID == liveVersion.ID
			if current && options.ReplaceIfStale {
				return grpcerrors.FailedPrecondition(nil, CurrentStagingCannotBeDiscardedMessage)
			}
			if !current {
				if !options.ReplaceIfStale {
					return grpcerrors.FailedPrecondition(nil, "stale staging cannot be updated")
				}
				if err := models.DiscardStagedFilesForUser(tx, canvas.ID, userID, nil); err != nil {
					return grpcerrors.Internal(err, "failed to discard staging")
				}
				rows = nil
			}
		}

		seen := map[string]bool{}
		for _, operation := range validated {
			if seen[operation.path] {
				return grpcerrors.InvalidArgument(nil, "duplicate staged file path")
			}
			seen[operation.path] = true
			if operation.path == CanvasYAMLRepositoryPath {
				operation.content, err = validateStagedCanvas(options.Registry, canvas, liveVersion, rows, operation.content)
				if err != nil {
					return grpcerrors.InvalidArgument(nil, err.Error())
				}
				if slices.ContainsFunc(rows, func(row models.WorkflowStagedFile) bool { return row.Path == operation.path }) &&
					matchesLiveCanvas(canvas, liveVersion, operation.content) {
					if err := models.DiscardStagedFilesForUser(tx, canvas.ID, userID, []string{operation.path}); err != nil {
						return grpcerrors.Internal(err, "failed to discard reverted canvas changes")
					}
					continue
				}
			}
			if _, err := models.UpsertStagedFile(
				tx,
				canvas.ID,
				userID,
				liveVersion.ID,
				canvas.OrganizationID,
				operation.path,
				operation.content,
			); err != nil {
				return grpcerrors.Internal(err, "failed to stage")
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	rows, err := models.ListStagedFilesForUser(db, canvas.ID, userID)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to load staging")
	}

	if err := messages.NewCanvasStagingMessage(canvas.ID.String(), userID.String()).Publish(); err != nil {
		log.Errorf("failed to publish canvas staging updated RabbitMQ message: %v", err)
	}

	return buildStagingSummary(canvas, rows), nil
}

func matchesLiveCanvas(canvas *models.Canvas, version *models.CanvasVersion, content string) bool {
	draft, err := yaml.CanvasFromYAML([]byte(content))
	if err != nil {
		return false
	}
	liveYAML, err := yaml.VersionToCanvasYAML(canvas.Name, canvas.Description, version)
	if err != nil {
		return false
	}
	live, err := yaml.CanvasFromYAML([]byte(liveYAML))
	if err != nil || draft.Metadata.Name != live.Metadata.Name || draft.Metadata.Description != live.Metadata.Description {
		return false
	}
	// Compare the restored settings. Redacted YAML cannot distinguish credential replacements.
	return slices.EqualFunc(draft.Spec.Nodes, live.Spec.Nodes, func(a, b yaml.Node) bool {
		a.ErrorMessage, a.WarningMessage, a.Metadata = nil, nil, nil
		b.ErrorMessage, b.WarningMessage, b.Metadata = nil, nil, nil
		if len(a.Configuration) == 0 {
			a.Configuration = nil
		}
		if len(b.Configuration) == 0 {
			b.Configuration = nil
		}
		if a.Integration != nil && b.Integration != nil && a.Integration.ID != "" && a.Integration.ID == b.Integration.ID {
			a.Integration, b.Integration = nil, nil
		}
		return reflect.DeepEqual(a, b)
	}) && slices.Equal(draft.Spec.Edges, live.Spec.Edges)
}

func validateStagedCanvas(reg *registry.Registry, canvas *models.Canvas, version *models.CanvasVersion, rows []models.WorkflowStagedFile, content string) (string, error) {
	if reg == nil {
		reg = registry.RegisteredComponents()
	}
	var raw any
	decoder := yamlv3.NewDecoder(bytes.NewBufferString(content))
	if err := decoder.Decode(&raw); err != nil && err != io.EOF {
		return "", fmt.Errorf("invalid canvas YAML")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return "", fmt.Errorf("canvas YAML must contain one document")
	}
	if raw == nil {
		return content, nil
	}
	hasMarkers := configuration.RejectKeepMarkers("", raw) != nil
	draft, err := yaml.CanvasDraftFromYAML([]byte(content))
	if err != nil {
		return "", fmt.Errorf("invalid canvas YAML")
	}
	baseline, err := effectiveSpecYAML(canvas, version, canvas.OrganizationID.String(), rows, CanvasYAMLRepositoryPath)
	if err != nil {
		return "", fmt.Errorf("cannot load draft base")
	}
	stored, parseErr := yaml.CanvasDraftFromYAML([]byte(baseline))
	var storedNodes []models.Node
	if parseErr == nil {
		storedNodes = draftCredentialNodes(stored)
	}
	if !hasMarkers {
		return content, canvasconfig.ValidateCredentials(reg, draftCredentialNodes(draft), storedNodes)
	}
	if parseErr != nil {
		return "", fmt.Errorf("cannot load draft base")
	}
	byID := map[string]models.Node{}
	ambiguous := map[string]bool{}
	for _, node := range storedNodes {
		if _, exists := byID[node.ID]; exists {
			ambiguous[node.ID] = true
		}
		byID[node.ID] = node
	}
	scope := canvasconfig.Scope{CanvasID: canvas.ID, VersionID: version.ID}
	seen := map[string]bool{}
	for i := range draft.Spec.Nodes {
		node := &draft.Spec.Nodes[i]
		if seen[node.ID] || ambiguous[node.ID] {
			return "", fmt.Errorf("ambiguous node %q", node.ID)
		}
		seen[node.ID] = true
		node.Configuration, err = canvasconfig.RestoreNode(reg, scope, node.Model(), byID[node.ID])
		if err != nil {
			return "", err
		}
	}
	if err := canvasconfig.ValidateCredentials(reg, draftCredentialNodes(draft), storedNodes); err != nil {
		return "", err
	}
	resolved, err := draft.ToYAML()
	if err != nil || yamlv3.Unmarshal([]byte(resolved), &raw) != nil || configuration.RejectKeepMarkers("", raw) != nil {
		return "", fmt.Errorf("invalid canvas YAML with saved value markers")
	}
	return resolved, nil
}

func draftCredentialNodes(draft *yaml.Canvas) []models.Node {
	nodes := draft.Nodes()
	for i, node := range draft.Spec.Nodes {
		if nodes[i].Type == "" && node.Component != "" {
			// A draft can name an action before the author finishes its node type.
			nodes[i].Ref.Component = &models.ComponentRef{Name: node.Component}
		}
	}
	return nodes
}

type stagedSpecOperation struct {
	path    string
	content string
}

func validatedStagedSpecOperations(operations []*pb.CanvasRepositoryFileOperation) ([]stagedSpecOperation, error) {
	validated := make([]stagedSpecOperation, 0, len(operations))
	for _, operation := range operations {
		if operation == nil {
			continue
		}

		normalized, err := requireStagedSpecFilePath(operation.GetPath())
		if err != nil {
			return nil, err
		}

		if operation.GetDelete() {
			return nil, grpcerrors.InvalidArgument(nil, fmt.Sprintf("%q cannot be deleted", operation.GetPath()))
		}

		validated = append(validated, stagedSpecOperation{
			path:    normalized,
			content: string(operation.GetContent()),
		})
	}

	return validated, nil
}
