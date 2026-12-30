package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/configuration/canvasconfig"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/telemetry"
	"github.com/superplanehq/superplane/pkg/yaml"
	"gorm.io/gorm"
)

const (
	CanvasYAMLPath  = "canvas.yaml"
	ConsoleYAMLPath = "console.yaml"
)

var ErrFileNotFound = errors.New("file not found")
var ErrFileDeleted = errors.New("file deleted")

func NormalizePath(path string) string {
	return strings.TrimLeft(strings.TrimSpace(strings.ReplaceAll(path, "\\", "/")), "/")
}

type AppFileReader struct {
	db     *gorm.DB
	app    *models.Canvas
	userID uuid.UUID
	reg    *registry.Registry
}

func IsSpecFilePath(path string) bool {
	return path == CanvasYAMLPath || path == ConsoleYAMLPath
}

func NewAppFileReader(db *gorm.DB, canvas *models.Canvas, userID uuid.UUID, reg *registry.Registry) *AppFileReader {
	return &AppFileReader{db: db, app: canvas, userID: userID, reg: reg}
}

// ReadCanvasDraft returns a protected snapshot and its revision from the same locked read.
func (r *AppFileReader) ReadCanvasDraft(ctx context.Context) (io.ReadCloser, string, error) {
	var reader io.ReadCloser
	var revision string
	err := r.db.Transaction(func(tx *gorm.DB) error {
		if err := models.LockStagedFilesForUser(tx, r.app.ID, r.userID); err != nil {
			return err
		}
		liveVersion, err := models.FindLiveCanvasVersionInTransaction(tx, r.app.ID)
		if err != nil {
			return err
		}
		rows, err := models.ListStagedFilesForUser(tx, r.app.ID, r.userID)
		if err != nil {
			return err
		}
		base := liveVersion.ID
		if len(rows) > 0 {
			base = rows[0].BaseVersionID
		}
		revision = models.CanvasDraftRevision(liveVersion.ID, rows)
		for _, row := range rows {
			if row.Path == CanvasYAMLPath {
				reader, err = r.readStagedFile(row)
				return err
			}
		}
		if base != liveVersion.ID {
			liveVersion, err = models.FindCanvasVersionInTransaction(tx, r.app.ID, base)
			if err != nil {
				return err
			}
		}
		reader, err = r.readSpecFromVersion(ctx, CanvasYAMLPath, liveVersion)
		return err
	})
	return reader, revision, err
}

func (r *AppFileReader) Read(ctx context.Context, path string) (reader io.ReadCloser, err error) {
	ctx, done := telemetry.Span(ctx, "reader.read")
	defer done(&err)

	//
	// Read from staging first.
	//
	reader, err = r.ReadFromStaging(ctx, path)
	if err == nil {
		return reader, nil
	}

	if errors.Is(err, ErrFileDeleted) {
		return nil, ErrFileDeleted
	}

	if errors.Is(err, ErrFileNotFound) {
		return r.ReadFromVersion(ctx, path, *r.app.LiveVersionID)
	}

	return nil, err
}

func (r *AppFileReader) ReadFromVersion(ctx context.Context, path string, versionID uuid.UUID) (reader io.ReadCloser, err error) {
	ctx, done := telemetry.Span(ctx, "reader.for_version")
	defer done(&err)

	v, err := models.FindCanvasVersionInTransaction(r.db, r.app.ID, versionID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFileNotFound
		}

		return nil, fmt.Errorf("failed to find canvas version: %w", err)
	}

	path = NormalizePath(path)
	if !IsSpecFilePath(path) {
		return nil, ErrFileNotFound
	}

	return r.readSpecFromVersion(ctx, path, v)
}

func (r *AppFileReader) readSpecFromVersion(ctx context.Context, path string, version *models.CanvasVersion) (reader io.ReadCloser, err error) {
	ctx, done := telemetry.Span(ctx, "reader.spec_for_version")
	defer done(&err)

	var content string
	switch path {
	case CanvasYAMLPath:
		protected := *version
		protected.Nodes = make([]models.Node, len(version.Nodes))
		scope := canvasconfig.Scope{CanvasID: r.app.ID, VersionID: version.ID}
		for i, node := range version.Nodes {
			node.Configuration = maps.Clone(node.Configuration)
			if node.Ref.Component != nil {
				component := *node.Ref.Component
				node.Ref.Component = &component
			}
			models.RewriteHostedProviderRunnerToSuperPlane(&node)
			protected.Nodes[i] = canvasconfig.ProtectNode(r.reg, scope, node)
		}
		raw, err := yaml.VersionToCanvasYAML(r.app.Name, r.app.Description, &protected)
		if err != nil {
			return nil, err
		}

		content = string(raw)
	default:
		raw, err := yaml.VersionToConsoleYML(r.app.Name, version)
		if err != nil {
			return nil, err
		}

		content = string(raw)
	}

	return io.NopCloser(strings.NewReader(content)), nil
}

func (r *AppFileReader) ReadFromStaging(ctx context.Context, path string) (reader io.ReadCloser, err error) {
	ctx, done := telemetry.Span(ctx, "reader.from_staging")
	defer done(&err)

	path = NormalizePath(path)
	file, err := models.FindStagedFileForUser(r.db, r.app.ID, r.userID, path)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFileNotFound
		}

		return nil, fmt.Errorf("failed to find staged file: %w", err)
	}

	return r.readStagedFile(*file)
}

func (r *AppFileReader) readStagedFile(file models.WorkflowStagedFile) (io.ReadCloser, error) {
	if file.Deleted {
		return nil, ErrFileDeleted
	}

	content := file.Content
	if file.Path == CanvasYAMLPath {
		draft, err := yaml.CanvasDraftFromYAML([]byte(content))
		if err != nil {
			return nil, errors.New("cannot safely read staged canvas YAML")
		}
		scope := canvasconfig.Scope{CanvasID: r.app.ID, VersionID: file.BaseVersionID}
		for i := range draft.Spec.Nodes {
			node := &draft.Spec.Nodes[i]
			protected := canvasconfig.ProtectNode(r.reg, scope, node.Model())
			node.Configuration = protected.Configuration
			node.ErrorMessage = protected.ErrorMessage
			node.WarningMessage = protected.WarningMessage
		}
		content, err = draft.ToYAML()
		if err != nil {
			return nil, errors.New("cannot safely read staged canvas YAML")
		}
	}
	return io.NopCloser(strings.NewReader(content)), nil
}
