package public

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/jackc/pgx/v5/pgconn"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/blob"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/storedfiles"
	"gorm.io/gorm"
)

const (
	artifactRedirectTTL = 5 * time.Minute
	artifactCleanupTTL  = 10 * time.Second
)

var errArtifactUploadScope = errors.New("artifact upload scope is invalid")

type runnerArtifactResponse struct {
	ArtifactID  string `json:"artifact_id"`
	Type        string `json:"type"`
	Key         string `json:"key"`
	URL         string `json:"url"`
	FileID      string `json:"file_id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	PublicURL   string `json:"public_url"`
	Markdown    string `json:"markdown"`
	Title       string `json:"title"`
}

type runnerArtifactContext struct {
	Factory       *models.Factory
	Order         *models.FactoryWorkOrder
	Canvas        *models.Canvas
	Node          *models.CanvasNode
	Line          *models.FactoryLine
	Execution     *models.FactoryWorkOrderExecution
	NodeExecution *models.CanvasNodeExecution
}

// runnerArtifactTarget is the task that receives a runner artifact. Task runs
// use loadForWrite to lock and recheck the run before the mutation commits.
type runnerArtifactTarget struct {
	OrganizationID  uuid.UUID
	FactoryID       uuid.UUID
	WorkOrderID     uuid.UUID
	CanvasRunID     uuid.UUID
	RunnerTaskID    uuid.UUID
	NodeExecutionID uuid.UUID
	load            func(db *gorm.DB) (*runnerArtifactContext, error)
	loadForWrite    func(tx *gorm.DB) (*runnerArtifactContext, error)
}

func (s *Server) runnerArtifactRedactor(w http.ResponseWriter, r *http.Request, target *runnerArtifactTarget) (func(string) string, bool) {
	taskID := target.RunnerTaskID
	if taskID == uuid.Nil {
		// Legacy tokens identify the execution, not its runner task.
		task, err := models.FindActiveRunnerTaskForExecution(database.DB(r.Context()), target.OrganizationID, target.CanvasRunID, target.NodeExecutionID)
		if errors.Is(err, models.ErrRunnerTaskNotFound) {
			return runneraction.NewOutputRedactor(api.TaskPayload{}, bearerToken(r.Header.Get("Authorization"))), true
		}
		if err != nil {
			http.Error(w, "Cannot verify credential protection for this artifact", http.StatusForbidden)
			return nil, false
		}
		taskID = task.ID
	}
	redact := s.loadRunnerRedactor(r, &runneraction.RunnerScope{
		RunnerTaskID: taskID, OrganizationID: target.OrganizationID,
	}, artifactPublication)
	if redact == nil {
		http.Error(w, "Cannot verify credential protection for this artifact", http.StatusForbidden)
		return nil, false
	}
	return redact, true
}

func artifactUploadTarget(scope *runneraction.ArtifactUploadScope) *runnerArtifactTarget {
	return &runnerArtifactTarget{
		OrganizationID:  scope.OrganizationID,
		FactoryID:       scope.FactoryID,
		WorkOrderID:     scope.WorkOrderID,
		CanvasRunID:     scope.CanvasRunID,
		NodeExecutionID: scope.NodeExecutionID,
		load: func(db *gorm.DB) (*runnerArtifactContext, error) {
			return loadRunnerArtifactContext(db, scope, models.FindUnscopedCanvasRun, models.FindNodeExecutionInTransaction)
		},
		loadForWrite: func(tx *gorm.DB) (*runnerArtifactContext, error) {
			// Finalizers can hold the run while waiting for the work order.
			return loadRunnerArtifactContext(tx, scope, models.TryLockCanvasRun, models.LockNodeExecution)
		},
	}
}

func (target *runnerArtifactTarget) upsert(db *gorm.DB, params models.FactoryWorkOrderArtifactParams) (*models.FactoryWorkOrderArtifact, bool, error) {
	load := target.loadForWrite
	if load == nil {
		load = target.load
	}
	var artifact *models.FactoryWorkOrderArtifact
	var created bool
	err := db.Transaction(func(tx *gorm.DB) error {
		attribution, err := load(tx)
		if err != nil {
			return err
		}
		params.Automation = artifactAutomationRef(attribution)
		params.Run = &factory.RunRef{ID: target.CanvasRunID}
		artifact, created, err = attribution.Order.UpsertArtifact(tx, params)
		return err
	})
	return artifact, created, err
}

func (s *Server) handleRunnerArtifactUpload(w http.ResponseWriter, r *http.Request) {
	target, ok := s.authenticateArtifactRunner(w, r)
	if !ok {
		return
	}
	s.uploadRunnerArtifact(w, r, target)
}

func (s *Server) uploadRunnerArtifact(w http.ResponseWriter, r *http.Request, scope *runnerArtifactTarget) {
	logger := log.WithFields(log.Fields{
		"artifact_type": "file",
		"work_order_id": scope.WorkOrderID,
		"run_id":        scope.CanvasRunID,
		"size_bytes":    r.ContentLength,
	})
	filename, contentType, reader, ok := validateArtifactUploadRequest(w, r)
	if !ok {
		logger.Warn("rejected runner artifact upload")
		return
	}

	db := database.DB(r.Context())
	artifactContext, err := scope.load(db)
	if err != nil {
		logger.WithError(err).Warn("rejected runner artifact scope")
		http.Error(w, "Artifact upload scope is invalid", http.StatusForbidden)
		return
	}
	redact, ok := s.runnerArtifactRedactor(w, r, scope)
	if !ok {
		return
	}
	filename = redact(filename)
	if !artifactFilenameMatchesContentType(filename, contentType) {
		http.Error(w, "Artifact filename does not match its content type", http.StatusBadRequest)
		return
	}
	key := redact(decodeArtifactTitle(r.Header.Get("X-SuperPlane-Artifact-Key")))
	storedKey := scopedArtifactLinkKey(scope.WorkOrderID, key)
	if len(storedKey) > models.MaxFactoryWorkOrderArtifactKeyBytes {
		http.Error(w, "key is too long", http.StatusBadRequest)
		return
	}
	replacedFileID, err := existingRunnerArtifactFileID(db, artifactContext.Order, storedKey)
	if err != nil {
		logger.WithError(err).Warn("rejected runner artifact key")
		http.Error(w, "Artifact key is already used", http.StatusBadRequest)
		return
	}

	file, err := models.CreatePendingFile(db, models.CreateFileParams{
		Scope:          blob.ScopeTask,
		OrganizationID: scope.OrganizationID,
		FactoryID:      scope.FactoryID,
		WorkOrderID:    scope.WorkOrderID,
		Filename:       filename,
		ContentType:    contentType,
		Purpose:        models.FilePurposeArtifact,
		ReplacesFileID: replacedFileID,
	})
	if err != nil {
		logger.WithError(err).Warn("failed to create runner artifact file")
		writeArtifactUploadError(w, err)
		return
	}
	provider := blob.Current()
	if provider == nil {
		cleanupRunnerArtifact(nil, file, logger)
		logger.Error("failed to store runner artifact: blob storage is not configured")
		http.Error(w, "File storage is not configured", http.StatusInternalServerError)
		return
	}
	upload, err := storedfiles.StorePendingUpload(r.Context(), provider, file, reader)
	if err != nil {
		cleanupRunnerArtifact(provider, file, logger)
		logger.WithError(err).Warn("failed to store runner artifact")
		writeArtifactUploadError(w, err)
		return
	}
	if upload.SizeBytes != r.ContentLength {
		cleanupRunnerArtifact(provider, file, logger)
		logger.WithField("stored_size_bytes", upload.SizeBytes).Warn("rejected incomplete runner artifact upload")
		http.Error(w, "Artifact body does not match Content-Length", http.StatusBadRequest)
		return
	}

	publicURL, err := storedfiles.ArtifactPublicURL(file)
	if err != nil {
		cleanupRunnerArtifact(provider, file, logger)
		logger.WithError(err).Error("failed to create runner artifact URL")
		http.Error(w, "Failed to create artifact URL", http.StatusInternalServerError)
		return
	}
	title := redact(decodeArtifactTitle(r.Header.Get("X-SuperPlane-Artifact-Title")))
	if title == "" {
		title = file.Filename
	}
	data := map[string]any{
		"fileId":      file.ID.String(),
		"filename":    file.Filename,
		"contentType": file.ContentType,
		"sizeBytes":   upload.SizeBytes,
		"title":       title,
		"url":         publicURL,
	}
	var artifact *models.FactoryWorkOrderArtifact
	var created bool
	err = db.Transaction(func(tx *gorm.DB) error {
		if _, err := models.LockOrganization(tx, scope.OrganizationID); err != nil {
			if scope.loadForWrite != nil {
				return artifactLifecycleLookupError(err)
			}
			return err
		}
		if lockErr := models.LockFactoryWorkOrder(tx, scope.WorkOrderID); lockErr != nil {
			if scope.loadForWrite != nil && errors.Is(lockErr, models.ErrFactoryWorkOrderNotFound) {
				return errArtifactUploadScope
			}
			return lockErr
		}
		attribution := artifactContext
		if scope.loadForWrite != nil {
			var scopeErr error
			attribution, scopeErr = scope.loadForWrite(tx)
			if scopeErr != nil {
				return scopeErr
			}
		}
		previousID, findErr := existingRunnerArtifactFileID(tx, attribution.Order, storedKey)
		if findErr != nil {
			return findErr
		}
		replacedFileID = previousID
		if readyErr := file.MarkReadyReplacing(tx, upload.SizeBytes, upload.Checksum, replacedFileID); readyErr != nil {
			return readyErr
		}
		var upsertErr error
		artifact, created, upsertErr = attribution.Order.UpsertArtifact(tx, models.FactoryWorkOrderArtifactParams{
			Type:       models.FactoryWorkOrderArtifactTypeFile,
			Data:       data,
			Key:        storedKey,
			Automation: artifactAutomationRef(attribution),
			Run:        &factory.RunRef{ID: scope.CanvasRunID},
		})
		return upsertErr
	})
	if err != nil {
		cleanupRunnerArtifact(provider, file, logger)
		logger.WithError(err).Error("failed to attach runner artifact")
		if writeArtifactMutationScopeError(w, err) {
			return
		}
		if errors.Is(err, models.ErrFactoryWorkOrderArtifactInvalid) {
			http.Error(w, "Artifact key is already used", http.StatusBadRequest)
			return
		}
		if errors.Is(err, models.ErrFileQuotaExceeded) {
			writeArtifactUploadError(w, err)
			return
		}
		http.Error(w, "Failed to attach artifact", http.StatusInternalServerError)
		return
	}
	if !created && replacedFileID != uuid.Nil && replacedFileID != file.ID {
		removeReplacedArtifactFile(r.Context(), provider, replacedFileID, logger)
	}

	reason := factory.EventTypeOrderArtifactUpdated
	if created {
		reason = factory.EventTypeOrderArtifactAdded
	}
	if err := messages.PublishFactoryWorkOrderUpdated(scope.FactoryID.String(), scope.WorkOrderID.String(), reason); err != nil {
		log.WithError(err).Warn("failed to publish runner artifact update")
	}
	response := runnerArtifactResponse{
		ArtifactID:  artifact.ID.String(),
		Type:        models.FactoryWorkOrderArtifactTypeFile,
		Key:         strings.TrimSpace(key),
		URL:         publicURL,
		FileID:      file.ID.String(),
		Filename:    file.Filename,
		ContentType: file.ContentType,
		SizeBytes:   file.SizeBytes,
		PublicURL:   publicURL,
		Markdown:    artifactMarkdown(title, file.ContentType, publicURL),
		Title:       title,
	}
	logger.WithFields(log.Fields{
		"content_type": contentType,
		"file_id":      file.ID,
		"artifact_id":  artifact.ID,
	}).Info("stored runner artifact")
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(response); err != nil {
		log.WithError(err).Warn("failed to encode runner artifact response")
	}
}

type runnerArtifactLinkRequest struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	Key   string `json:"key"`
}

type runnerArtifactLinkResponse struct {
	ArtifactID string `json:"artifact_id"`
	Type       string `json:"type"`
	URL        string `json:"url"`
	Title      string `json:"title"`
	Key        string `json:"key"`
}

func (s *Server) handleRunnerArtifactLink(w http.ResponseWriter, r *http.Request) {
	target, ok := s.authenticateArtifactRunner(w, r)
	if !ok {
		return
	}
	s.attachRunnerArtifactLink(w, r, target)
}

func (s *Server) attachRunnerArtifactLink(w http.ResponseWriter, r *http.Request, scope *runnerArtifactTarget) {
	logger := log.WithFields(log.Fields{
		"artifact_type": "link",
		"work_order_id": scope.WorkOrderID,
		"run_id":        scope.CanvasRunID,
	})
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var body runnerArtifactLinkRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		logger.WithError(err).Warn("rejected runner link artifact")
		http.Error(w, "Invalid link", http.StatusBadRequest)
		return
	}
	redact, ok := s.runnerArtifactRedactor(w, r, scope)
	if !ok {
		return
	}
	linkURL := redact(strings.TrimSpace(body.URL))
	title := redact(strings.TrimSpace(body.Title))
	key := redact(strings.TrimSpace(body.Key))
	if linkURL == "" {
		http.Error(w, "url is required", http.StatusBadRequest)
		return
	}
	storedKey := scopedArtifactLinkKey(scope.WorkOrderID, key)
	if len(storedKey) > models.MaxFactoryWorkOrderArtifactKeyBytes {
		http.Error(w, "key is too long", http.StatusBadRequest)
		return
	}

	data := map[string]any{"url": linkURL}
	if title != "" {
		data["title"] = title
	}
	artifact, created, err := scope.upsert(database.DB(r.Context()), models.FactoryWorkOrderArtifactParams{
		Type: models.FactoryWorkOrderArtifactTypeLink,
		Data: data,
		Key:  storedKey,
	})
	if err != nil {
		logger.WithError(err).Warn("failed to attach runner link artifact")
		writeArtifactLinkError(w, err)
		return
	}
	reason := factory.EventTypeOrderArtifactUpdated
	if created {
		reason = factory.EventTypeOrderArtifactAdded
	}
	if err := messages.PublishFactoryWorkOrderUpdated(scope.FactoryID.String(), scope.WorkOrderID.String(), reason); err != nil {
		log.WithError(err).Warn("failed to publish runner link artifact update")
	}
	logger.WithField("artifact_id", artifact.ID).Info("stored runner link artifact")
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(runnerArtifactLinkResponse{
		ArtifactID: artifact.ID.String(),
		Type:       models.FactoryWorkOrderArtifactTypeLink,
		URL:        linkURL,
		Title:      title,
		Key:        key,
	}); err != nil {
		log.WithError(err).Warn("failed to encode runner link artifact response")
	}
}

type runnerArtifactMarkdownRequest struct {
	Body  string `json:"body"`
	Title string `json:"title"`
	Key   string `json:"key"`
}

type runnerArtifactMarkdownResponse struct {
	ArtifactID string `json:"artifact_id"`
	Type       string `json:"type"`
	Title      string `json:"title"`
	Key        string `json:"key"`
}

func (s *Server) handleRunnerArtifactMarkdown(w http.ResponseWriter, r *http.Request) {
	target, ok := s.authenticateArtifactRunner(w, r)
	if !ok {
		return
	}
	s.attachRunnerArtifactMarkdown(w, r, target)
}

func (s *Server) attachRunnerArtifactMarkdown(w http.ResponseWriter, r *http.Request, scope *runnerArtifactTarget) {
	logger := log.WithFields(log.Fields{
		"artifact_type": "markdown",
		"work_order_id": scope.WorkOrderID,
		"run_id":        scope.CanvasRunID,
	})
	r.Body = http.MaxBytesReader(w, r.Body, 96<<10)
	var body runnerArtifactMarkdownRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		logger.WithError(err).Warn("rejected runner markdown artifact")
		http.Error(w, "Invalid markdown", http.StatusBadRequest)
		return
	}
	redact, ok := s.runnerArtifactRedactor(w, r, scope)
	if !ok {
		return
	}
	markdown := redact(strings.TrimSpace(body.Body))
	title := redact(strings.TrimSpace(body.Title))
	key := redact(strings.TrimSpace(body.Key))
	if markdown == "" {
		http.Error(w, "body is required", http.StatusBadRequest)
		return
	}
	storedKey := scopedArtifactLinkKey(scope.WorkOrderID, key)
	if len(storedKey) > models.MaxFactoryWorkOrderArtifactKeyBytes {
		http.Error(w, "key is too long", http.StatusBadRequest)
		return
	}

	data := map[string]any{"body": markdown}
	if title != "" {
		data["title"] = title
	}
	artifact, created, err := scope.upsert(database.DB(r.Context()), models.FactoryWorkOrderArtifactParams{
		Type: models.FactoryWorkOrderArtifactTypeMarkdown,
		Data: data,
		Key:  storedKey,
	})
	if err != nil {
		logger.WithError(err).Warn("failed to attach runner markdown artifact")
		writeArtifactMarkdownError(w, err)
		return
	}
	reason := factory.EventTypeOrderArtifactUpdated
	if created {
		reason = factory.EventTypeOrderArtifactAdded
	}
	if err := messages.PublishFactoryWorkOrderUpdated(scope.FactoryID.String(), scope.WorkOrderID.String(), reason); err != nil {
		log.WithError(err).Warn("failed to publish runner markdown artifact update")
	}
	logger.WithField("artifact_id", artifact.ID).Info("stored runner markdown artifact")
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(runnerArtifactMarkdownResponse{
		ArtifactID: artifact.ID.String(),
		Type:       models.FactoryWorkOrderArtifactTypeMarkdown,
		Title:      title,
		Key:        key,
	}); err != nil {
		log.WithError(err).Warn("failed to encode runner markdown artifact response")
	}
}

func scopedArtifactLinkKey(workOrderID uuid.UUID, key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	return workOrderID.String() + ":" + key
}

func existingRunnerArtifactFileID(db *gorm.DB, order *models.FactoryWorkOrder, storedKey string) (uuid.UUID, error) {
	if storedKey == "" {
		return uuid.Nil, nil
	}
	existing, err := order.FindArtifactByKey(db, storedKey)
	if errors.Is(err, models.ErrFactoryWorkOrderArtifactNotFound) {
		return uuid.Nil, nil
	}
	if err != nil {
		return uuid.Nil, err
	}
	if existing.Type != models.FactoryWorkOrderArtifactTypeFile {
		return uuid.Nil, fmt.Errorf("%w: artifact key is already used", models.ErrFactoryWorkOrderArtifactInvalid)
	}
	return artifactStoredFileID(existing), nil
}

func artifactStoredFileID(artifact *models.FactoryWorkOrderArtifact) uuid.UUID {
	if artifact == nil || len(artifact.Data) == 0 {
		return uuid.Nil
	}
	var data map[string]any
	if err := json.Unmarshal(artifact.Data, &data); err != nil {
		return uuid.Nil
	}
	raw, _ := data["fileId"].(string)
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return uuid.Nil
	}
	return id
}

func removeReplacedArtifactFile(ctx context.Context, provider blob.Provider, fileID uuid.UUID, logger *log.Entry) {
	previous, err := models.FindFile(database.DB(ctx), fileID)
	if err != nil {
		logger.WithError(err).Warn("failed to load replaced runner artifact file")
		return
	}
	if err := storedfiles.DeleteObjectAndRow(ctx, database.DB(ctx), provider, previous); err != nil {
		logger.WithError(err).Warn("failed to delete replaced runner artifact file")
	}
}

func writeArtifactMarkdownError(w http.ResponseWriter, err error) {
	if writeArtifactMutationScopeError(w, err) {
		return
	}
	if errors.Is(err, models.ErrFactoryWorkOrderArtifactInvalid) {
		if strings.Contains(err.Error(), "body") {
			http.Error(w, "body is required", http.StatusBadRequest)
			return
		}
		http.Error(w, "Invalid markdown", http.StatusBadRequest)
		return
	}
	if errors.Is(err, models.ErrFactoryWorkOrderArtifactKeyAlreadyExists) {
		http.Error(w, "Markdown key is already used", http.StatusConflict)
		return
	}
	http.Error(w, "Failed to attach markdown", http.StatusInternalServerError)
}

func writeArtifactLinkError(w http.ResponseWriter, err error) {
	if writeArtifactMutationScopeError(w, err) {
		return
	}
	if errors.Is(err, models.ErrFactoryWorkOrderArtifactInvalid) {
		if strings.Contains(err.Error(), "url") {
			http.Error(w, "Link URL must be http or https", http.StatusBadRequest)
			return
		}
		http.Error(w, "Invalid link", http.StatusBadRequest)
		return
	}
	if errors.Is(err, models.ErrFactoryWorkOrderArtifactKeyAlreadyExists) {
		http.Error(w, "Link key is already used", http.StatusConflict)
		return
	}
	http.Error(w, "Failed to attach link", http.StatusInternalServerError)
}

func writeArtifactMutationScopeError(w http.ResponseWriter, err error) bool {
	if errors.Is(err, errArtifactUploadScope) {
		http.Error(w, "Artifact upload scope is invalid", http.StatusForbidden)
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "55P03" || pgErr.Code == "40P01") {
		http.Error(w, "Artifact upload could not acquire a lock. Try again.", http.StatusConflict)
		return true
	}
	return false
}

func cleanupRunnerArtifact(provider blob.Provider, file *models.File, logger *log.Entry) {
	cleanupContext, cancel := context.WithTimeout(context.Background(), artifactCleanupTTL)
	defer cancel()
	cleanupDB := database.DB(cleanupContext)
	var err error
	if provider == nil {
		err = file.Delete(cleanupDB)
	} else {
		err = storedfiles.DeleteObjectAndRow(cleanupContext, cleanupDB, provider, file)
	}
	if err != nil {
		logger.WithError(err).Warn("failed to clean up rejected runner artifact")
	}
}

func decodeArtifactTitle(value string) string {
	trimmed := strings.TrimSpace(value)
	decoded, err := url.PathUnescape(trimmed)
	if err != nil {
		return trimmed
	}
	return strings.TrimSpace(decoded)
}

func (s *Server) authenticateArtifactRunner(w http.ResponseWriter, r *http.Request) (*runnerArtifactTarget, bool) {
	if _, err := runneraction.ParseRunnerToken(s.jwt, bearerToken(r.Header.Get("Authorization"))); err == nil {
		scope, ok := s.authenticateRunner(w, r, runneraction.ScopeArtifactsWrite)
		if !ok {
			return nil, false
		}
		artifact, ok := scope.ArtifactUploadScope()
		if !ok {
			writeRunnerFlowMismatch(w)
			return nil, false
		}
		target := artifactUploadTarget(artifact)
		target.RunnerTaskID = scope.RunnerTaskID
		return target, true
	}
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(header, "Bearer ") {
		http.Error(w, "Unauthenticated", http.StatusUnauthorized)
		return nil, false
	}
	scope, err := runneraction.ParseArtifactUploadToken(s.jwt, strings.TrimSpace(strings.TrimPrefix(header, "Bearer ")))
	if err != nil {
		http.Error(w, "Unauthenticated", http.StatusUnauthorized)
		return nil, false
	}
	if err := runneraction.ValidateRunnerScope(database.DB(r.Context()), &runneraction.RunnerScope{
		OrganizationID: scope.OrganizationID, FactoryID: scope.FactoryID, WorkOrderID: scope.WorkOrderID,
		CanvasID: scope.CanvasID, CanvasRunID: scope.CanvasRunID, NodeExecutionID: scope.NodeExecutionID, NodeID: scope.NodeID,
		Flow: runneraction.RunnerFlowTask,
	}); err != nil {
		http.Error(w, "Runner execution is inactive", http.StatusForbidden)
		return nil, false
	}
	return artifactUploadTarget(scope), true
}

func validateArtifactUploadRequest(w http.ResponseWriter, r *http.Request) (string, string, io.Reader, bool) {
	if r.ContentLength <= 0 {
		http.Error(w, "Content-Length is required", http.StatusLengthRequired)
		return "", "", nil, false
	}
	if r.ContentLength > int64(models.MaxArtifactFileBytes) {
		http.Error(w, "Artifact exceeds the 100 MiB limit", http.StatusRequestEntityTooLarge)
		return "", "", nil, false
	}
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Disposition"))
	if err != nil || strings.TrimSpace(params["filename"]) == "" {
		http.Error(w, "Content-Disposition with a filename is required", http.StatusBadRequest)
		return "", "", nil, false
	}
	filename := filepath.Base(strings.TrimSpace(params["filename"]))
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !models.IsAllowedArtifactContentType(contentType) {
		http.Error(w, "Artifact content type is not supported", http.StatusUnsupportedMediaType)
		return "", "", nil, false
	}
	if !artifactFilenameMatchesContentType(filename, contentType) {
		http.Error(w, "Artifact filename does not match its content type", http.StatusUnsupportedMediaType)
		return "", "", nil, false
	}
	reader := bufio.NewReader(r.Body)
	prefix, _ := reader.Peek(16)
	if !artifactSignatureMatches(contentType, prefix) {
		http.Error(w, "Artifact content does not match its content type", http.StatusUnsupportedMediaType)
		return "", "", nil, false
	}
	return filename, contentType, reader, true
}

func artifactFilenameMatchesContentType(filename, contentType string) bool {
	extension := strings.ToLower(filepath.Ext(filename))
	switch contentType {
	case "image/png":
		return extension == ".png"
	case "image/jpeg":
		return extension == ".jpg" || extension == ".jpeg"
	case "image/webp":
		return extension == ".webp"
	case "video/webm":
		return extension == ".webm"
	case "video/mp4":
		return extension == ".mp4"
	default:
		return false
	}
}

func artifactSignatureMatches(contentType string, prefix []byte) bool {
	switch contentType {
	case "image/png":
		return len(prefix) >= 8 && string(prefix[:8]) == "\x89PNG\r\n\x1a\n"
	case "image/jpeg":
		return len(prefix) >= 3 && prefix[0] == 0xff && prefix[1] == 0xd8 && prefix[2] == 0xff
	case "image/webp":
		return len(prefix) >= 12 && string(prefix[:4]) == "RIFF" && string(prefix[8:12]) == "WEBP"
	case "video/webm":
		return len(prefix) >= 4 && prefix[0] == 0x1a && prefix[1] == 0x45 && prefix[2] == 0xdf && prefix[3] == 0xa3
	case "video/mp4":
		return len(prefix) >= 8 && string(prefix[4:8]) == "ftyp"
	default:
		return false
	}
}

func loadRunnerArtifactContext(
	db *gorm.DB,
	scope *runneraction.ArtifactUploadScope,
	findRun func(*gorm.DB, uuid.UUID) (*models.CanvasRun, error),
	findExecution func(*gorm.DB, uuid.UUID, uuid.UUID) (*models.CanvasNodeExecution, error),
) (*runnerArtifactContext, error) {
	run, err := findRun(db, scope.CanvasRunID)
	if err != nil {
		return nil, artifactLifecycleLookupError(err)
	}
	if run.WorkflowID != scope.CanvasID || run.State != models.CanvasRunStateStarted {
		return nil, fmt.Errorf("%w: run is not active or does not match token", errArtifactUploadScope)
	}
	nodeExecution, err := findExecution(db, scope.CanvasID, scope.NodeExecutionID)
	if err != nil {
		return nil, artifactLifecycleLookupError(err)
	}
	if nodeExecution.RunID != scope.CanvasRunID || nodeExecution.NodeID != scope.NodeID || nodeExecution.State != models.CanvasNodeExecutionStateStarted {
		return nil, fmt.Errorf("%w: node execution is not active or does not match token", errArtifactUploadScope)
	}
	runContext, err := runneraction.ResolveArtifactRunContext(db, scope.CanvasRunID)
	if err != nil || runContext.OrganizationID != scope.OrganizationID || runContext.FactoryID != scope.FactoryID ||
		runContext.WorkOrderID != scope.WorkOrderID || runContext.CanvasID != scope.CanvasID {
		return nil, fmt.Errorf("%w: run context does not match token", errArtifactUploadScope)
	}
	factoryModel, err := models.FindFactory(db, scope.OrganizationID, scope.FactoryID)
	if err != nil {
		return nil, fmt.Errorf("%w: find factory: %w", errArtifactUploadScope, err)
	}
	order, err := factoryModel.FindWorkOrder(db, scope.WorkOrderID)
	if err != nil {
		return nil, fmt.Errorf("%w: find work order: %w", errArtifactUploadScope, err)
	}
	canvas, err := models.FindCanvasWithoutOrgScopeInTransaction(db, scope.CanvasID)
	if err != nil || canvas.OrganizationID != scope.OrganizationID || canvas.FactoryID == nil || *canvas.FactoryID != scope.FactoryID {
		return nil, fmt.Errorf("%w: canvas does not match token", errArtifactUploadScope)
	}
	node, err := models.FindCanvasNode(db, scope.CanvasID, scope.NodeID)
	if err != nil {
		return nil, fmt.Errorf("%w: find node: %w", errArtifactUploadScope, err)
	}
	var line *models.FactoryLine
	if runContext.LineExecution != nil {
		line, _ = factoryModel.FindLine(db, runContext.LineExecution.LineID)
	}
	return &runnerArtifactContext{
		Factory:       factoryModel,
		Order:         order,
		Canvas:        canvas,
		Node:          node,
		Line:          line,
		Execution:     runContext.LineExecution,
		NodeExecution: nodeExecution,
	}, nil
}

func artifactLifecycleLookupError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errArtifactUploadScope
	}
	return err
}

func artifactAutomationRef(context *runnerArtifactContext) *factory.AutomationRef {
	ref := &factory.AutomationRef{
		NodeID:   context.Node.NodeID,
		NodeName: context.Node.Name,
		AppID:    context.Canvas.ID,
		AppName:  context.Canvas.Name,
	}
	if context.Execution == nil {
		return ref
	}
	stepIndex := context.Execution.StepIndex
	ref.LineID = context.Execution.LineID
	ref.StepIndex = &stepIndex
	ref.StepName = context.Execution.StepName
	if context.Line != nil {
		ref.LineName = context.Line.Name
	}
	return ref
}

func artifactMarkdown(title, contentType, publicURL string) string {
	label := strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]").Replace(title)
	if strings.HasPrefix(contentType, "image/") {
		return fmt.Sprintf("![%s](%s)", label, publicURL)
	}
	return fmt.Sprintf("[Watch %s](%s)", label, publicURL)
}

func writeArtifactUploadError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, models.ErrFileQuotaExceeded) {
		status = http.StatusRequestEntityTooLarge
	} else if errors.Is(err, models.ErrFileContentType) {
		status = http.StatusUnsupportedMediaType
	}
	http.Error(w, err.Error(), status)
}

func (s *Server) handlePublicArtifactDownload(w http.ResponseWriter, r *http.Request) {
	publicID, err := uuid.Parse(strings.TrimSpace(mux.Vars(r)["public_id"]))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	file, err := models.FindReadyArtifactFileByPublicID(database.DB(r.Context()), publicID)
	if err != nil {
		if !errors.Is(err, models.ErrFileNotFound) {
			log.WithError(err).Error("failed to load public artifact")
		}
		http.NotFound(w, r)
		return
	}
	if mux.Vars(r)["filename"] != file.Filename {
		http.NotFound(w, r)
		return
	}
	provider := blob.Current()
	if provider == nil {
		http.Error(w, "File storage is not configured", http.StatusInternalServerError)
		return
	}
	if file.CreatedByID != nil {
		servePublicArtifact(w, r, provider, file)
		return
	}
	if file.OrganizationID == nil {
		http.NotFound(w, r)
		return
	}
	// Existing links lack an organization ID. Authenticate in the file's organization.
	r = r.Clone(r.Context())
	r.Header.Set("X-Organization-ID", file.OrganizationID.String())
	w.Header().Set("Cache-Control", "private, no-store")
	s.organizationAuth()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.canDownloadAgentArtifact(r, file) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		servePublicArtifact(w, r, provider, file)
	})).ServeHTTP(w, r)
}

func (s *Server) canDownloadAgentArtifact(r *http.Request, file *models.File) bool {
	user, ok := middleware.GetUserFromContext(r.Context())
	if !ok || user.OrganizationID != *file.OrganizationID || user.HasAPIKeyCanvasScope() {
		return false
	}
	claims, scoped := middleware.GetScopedTokenClaimsFromContext(r.Context())
	for _, resource := range []string{"work_orders", "work_order_agent_content"} {
		if scoped && !authorization.HasRequiredScopedTokenPermission(claims.Scopes, nil, authorization.AuthorizationRule{Resource: resource, Action: "read"}) {
			return false
		}
		allowed, err := s.authService.CheckOrganizationPermission(r.Context(), user.ID.String(), user.OrganizationID.String(), resource, "read")
		if err != nil || !allowed {
			return false
		}
	}
	return true
}

func servePublicArtifact(w http.ResponseWriter, r *http.Request, provider blob.Provider, file *models.File) {
	setArtifactDownloadHeaders(w, file)
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Length", strconv.FormatInt(file.SizeBytes, 10))
		w.WriteHeader(http.StatusOK)
		return
	}
	if provider.Name() == blob.ProviderGCS ||
		provider.Name() == blob.ProviderS3 ||
		provider.Name() == blob.ProviderAzure {
		signedURL, signErr := provider.SignedGetURL(r.Context(), file.StorageKey, artifactRedirectTTL)
		if signErr != nil {
			log.WithError(signErr).Error("failed to sign public artifact URL")
			http.Error(w, "Failed to download artifact", http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, signedURL, http.StatusTemporaryRedirect) // #nosec G710 -- the storage provider generates this short-lived signed artifact URL.
		return
	}
	reader, err := provider.Get(r.Context(), file.StorageKey)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer reader.Close()
	if seeker, ok := reader.(io.ReadSeeker); ok {
		http.ServeContent(w, r, file.Filename, file.UpdatedAt, seeker)
		return
	}
	w.Header().Set("Content-Length", strconv.FormatInt(file.SizeBytes, 10))
	if _, err := io.Copy(w, reader); err != nil {
		log.WithError(err).Warn("failed to stream public artifact")
	}
}

func setArtifactDownloadHeaders(w http.ResponseWriter, file *models.File) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", file.ContentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": file.Filename}))
}
