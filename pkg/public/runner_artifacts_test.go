package public

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/blob/filesystem"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestRunnerArtifactUploadsRequireActiveRun(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	signer := jwt.NewSigner("test")
	server := newRunnerArtifactTestServer(t, r, signer)
	db := database.DB(t.Context())
	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	run, err := models.FindUnscopedCanvasRun(db, ctx.RunID)
	require.NoError(t, err)
	execution, err := models.FindNodeExecutionInTransaction(db, run.WorkflowID, ctx.ID)
	require.NoError(t, err)

	legacyToken := func(t *testing.T, ctx core.ExecutionContext, order *models.FactoryWorkOrder) string {
		t.Helper()
		token, err := runneraction.MintArtifactUploadToken(signer, runneraction.ArtifactUploadScope{
			OrganizationID: order.OrganizationID, FactoryID: order.FactoryID, WorkOrderID: order.ID,
			CanvasID: uuid.MustParse(ctx.WorkflowID), CanvasRunID: ctx.RunID, NodeExecutionID: ctx.ID, NodeID: ctx.NodeID,
		}, time.Minute)
		require.NoError(t, err)
		return token
	}
	require.NoError(t, db.Model(execution).Update("state", models.CanvasNodeExecutionStatePending).Error)
	token := legacyToken(t, ctx, order)
	globalToken := runnerTokenFrom(runneraction.AttachRunnerEnv(ctx, nil, 60))
	require.NotEmpty(t, globalToken, "runner token issuance must allow a pending execution")
	global := runnerRequest(t, server, http.MethodPost, globalToken, "/api/v1/runner/task/markdown", `{"body":"Note"}`)
	assert.Equal(t, http.StatusForbidden, global.Code, global.Body.String())

	assertDenied := func(t *testing.T, token string, order *models.FactoryWorkOrder) {
		t.Helper()
		requests := []*http.Request{
			httptest.NewRequest(http.MethodPost, "/api/v1/runner/artifacts/markdown", bytes.NewBufferString(`{"body":"Note"}`)),
			httptest.NewRequest(http.MethodPost, "/api/v1/runner/artifacts/links", bytes.NewBufferString(`{"url":"https://example.test"}`)),
			httptest.NewRequest(http.MethodPost, "/api/v1/runner/artifacts", bytes.NewBufferString("\x89PNG\r\n\x1a\n")),
		}
		requests[2].Header.Set("Content-Type", "image/png")
		requests[2].Header.Set("Content-Disposition", `attachment; filename="fixture.png"`)
		for _, request := range requests {
			request.Header.Set("Authorization", "Bearer "+token)
			response := httptest.NewRecorder()
			server.Router.ServeHTTP(response, request)
			assert.Equal(t, http.StatusForbidden, response.Code, "%s: %s", request.URL.Path, response.Body.String())
		}
		artifacts, err := order.ListArtifacts(db)
		require.NoError(t, err)
		assert.Empty(t, artifacts)
	}
	t.Run("pending execution", func(t *testing.T) {
		assertDenied(t, token, order)
	})
	require.NoError(t, execution.StartInTransaction(db))

	for _, test := range []struct {
		name  string
		state string
	}{
		{"pending run", models.CanvasRunStatePending},
		{"cancelling run", models.CanvasRunStateCancelling},
		{"finished run", models.CanvasRunStateFinished},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, db.Model(run).Update("state", test.state).Error)
			assertDenied(t, token, order)
		})
	}
	require.NoError(t, run.Start(db))
	t.Run("cancelling execution", func(t *testing.T) {
		require.NoError(t, execution.RequestCancellation(db, nil))
		assertDenied(t, token, order)
	})
	t.Run("finished execution", func(t *testing.T) {
		require.NoError(t, db.Model(execution).Update("state", models.CanvasNodeExecutionStateStarted).Error)
		_, err := execution.Pass(nil)
		require.NoError(t, err)
		assertDenied(t, token, order)
	})
	t.Run("completion requested", func(t *testing.T) {
		ctx, _, order := mustTaskLinkedAgentRun(t, r)
		token := legacyToken(t, ctx, order)
		run, err := models.FindUnscopedCanvasRun(db, ctx.RunID)
		require.NoError(t, err)
		require.Equal(t, models.CanvasRunStateStarted, run.State)

		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			_, err := run.RequestCompletion(tx, nil)
			return err
		}))
		run, err = models.FindUnscopedCanvasRun(db, ctx.RunID)
		require.NoError(t, err)
		require.Equal(t, models.CanvasRunStateCancelling, run.State)
		assertDenied(t, token, order)
	})
}

func TestRunnerArtifactMutationSerializesWithRunCancellation(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	executionCtx, _, order := mustTaskLinkedAgentRun(t, r)
	token := runnerTokenFrom(runneraction.AttachRunnerEnv(executionCtx, nil, 60))
	require.NotEmpty(t, token)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	db := database.DB(ctx)
	run, err := models.FindUnscopedCanvasRun(db, executionCtx.RunID)
	require.NoError(t, err)
	execution, err := models.FindNodeExecutionInTransaction(db, run.WorkflowID, executionCtx.ID)
	require.NoError(t, err)
	post := func() *httptest.ResponseRecorder {
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/runner/task/markdown", bytes.NewBufferString(`{"body":"Note"}`))
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		server.Router.ServeHTTP(response, request)
		return response
	}

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if _, err := models.LockCanvasRunInTransaction(tx, run.ID); err != nil {
			return err
		}
		response := post()
		assert.Equal(t, http.StatusConflict, response.Code, response.Body.String())
		return nil
	}))

	// Try cancellation after the artifact INSERT, while its transaction is open.
	tryCancel := func(cancel func(*gorm.DB) error) error {
		return db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SET LOCAL lock_timeout = '200ms'").Error; err != nil {
				return err
			}
			return cancel(tx)
		})
	}
	cancelRun := func(tx *gorm.DB) error {
		_, err := run.RequestCancellation(tx, nil)
		return err
	}
	var runCancellationErr, executionCancellationErr error
	const callback = "test:artifact_before_commit"
	require.NoError(t, db.Callback().Create().After("gorm:create").Before("gorm:commit_or_rollback_transaction").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == (models.FactoryWorkOrderArtifact{}).TableName() {
			runCancellationErr = tryCancel(cancelRun)
			executionCancellationErr = tryCancel(func(tx *gorm.DB) error {
				return execution.RequestCancellation(tx, nil)
			})
		}
	}))
	t.Cleanup(func() { assert.NoError(t, db.Callback().Create().Remove(callback)) })
	response := post()
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	for _, err := range []error{runCancellationErr, executionCancellationErr} {
		var lockErr *pgconn.PgError
		require.ErrorAs(t, err, &lockErr)
		require.Equal(t, "55P03", lockErr.Code)
	}
	require.NoError(t, db.Transaction(cancelRun))
	artifacts, err := order.ListArtifacts(db)
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	assert.JSONEq(t, `{"body":"Note"}`, string(artifacts[0].Data))
}

type artifactUploadFixtureStore struct {
	blob.Provider
	afterPut func(string) error
}

func (s artifactUploadFixtureStore) Put(ctx context.Context, key string, r io.Reader, opts blob.PutOptions) error {
	if err := s.Provider.Put(ctx, key, r, opts); err != nil {
		return err
	}
	return s.afterPut(key)
}

func TestRunnerArtifactUploadAndPublicDownload(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	t.Setenv("BASE_URL", "http://files.test")
	store, err := filesystem.New(t.TempDir())
	require.NoError(t, err)
	blob.SetCurrent(store)
	t.Cleanup(func() { blob.SetCurrent(nil) })

	signer := jwt.NewSigner("test")
	server := newRunnerArtifactTestServer(t, r, signer)

	factoryModel, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(database.Conn(), "Capture checkout", "Show the checkout state", &r.User, nil, nil)
	require.NoError(t, err)
	line, err := factoryModel.CreateLine(database.Conn(), support.RandomName("line"), nil)
	require.NoError(t, err)
	dispatch := support.CreateFactoryLineDispatch(t, r.Organization.ID, factoryModel.ID, order.ID, line.ID, line.Name, nil)

	const nodeID = "implementation-agent"
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: nodeID,
		Name:   "Implementation Agent",
		Type:   models.NodeTypeComponent,
	}}, nil)
	require.NoError(t, database.Conn().Model(canvas).Update("factory_id", factoryModel.ID).Error)

	rootEvent := support.EmitCanvasEventForNode(t, canvas.ID, nodeID, "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(database.Conn(), rootEvent)
	require.NoError(t, err)
	nodeExecution := createExecutionForCanvasRun(t, run, rootEvent.ID, nodeID)

	now := time.Now()
	require.NoError(t, database.Conn().Create(&models.FactoryWorkOrderExecution{
		ID:             uuid.New(),
		OrganizationID: r.Organization.ID,
		FactoryID:      factoryModel.ID,
		WorkOrderID:    order.ID,
		LineID:         line.ID,
		LineDispatchID: dispatch.ID,
		StepIndex:      0,
		StepName:       "Implement",
		RunID:          &run.ID,
		Status:         models.FactoryWorkOrderExecutionStatusRunning,
		CreatedAt:      now,
		UpdatedAt:      now,
	}).Error)

	token, err := runneraction.MintArtifactUploadToken(signer, runneraction.ArtifactUploadScope{
		OrganizationID:  r.Organization.ID,
		FactoryID:       factoryModel.ID,
		WorkOrderID:     order.ID,
		CanvasID:        canvas.ID,
		CanvasRunID:     run.ID,
		NodeExecutionID: nodeExecution.ID,
		NodeID:          nodeID,
	}, time.Minute)
	require.NoError(t, err)

	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 16)...)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/runner/artifacts", bytes.NewReader(png))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "image/png")
	request.Header.Set("Content-Disposition", `attachment; filename="checkout.png"`)
	request.Header.Set("X-SuperPlane-Artifact-Title", "Checkout")
	response := httptest.NewRecorder()
	server.Router.ServeHTTP(response, request)
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())

	var uploaded runnerArtifactResponse
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &uploaded))
	assert.Equal(t, "checkout.png", uploaded.Filename)
	assert.Equal(t, "image/png", uploaded.ContentType)
	assert.Equal(t, int64(len(png)), uploaded.SizeBytes)
	assert.Equal(t, "![Checkout]("+uploaded.PublicURL+")", uploaded.Markdown)

	fileID, err := uuid.Parse(uploaded.FileID)
	require.NoError(t, err)
	file, err := models.FindFile(database.Conn(), fileID)
	require.NoError(t, err)
	assert.Equal(t, models.FilePurposeArtifact, file.Purpose)
	assert.Equal(t, order.ID, *file.WorkOrderID)
	assert.Equal(t, models.FileStateReady, file.State)

	artifacts, err := order.ListArtifacts(database.Conn())
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	assert.Equal(t, models.FactoryWorkOrderArtifactTypeFile, artifacts[0].Type)
	assert.Equal(t, uploaded.ArtifactID, artifacts[0].ID.String())

	publicURL, err := url.Parse(uploaded.PublicURL)
	require.NoError(t, err)
	cookie, err := authentication.GenerateAccountToken(signer, r.Account, time.Now(), time.Hour)
	require.NoError(t, err)
	limited, err := signer.GenerateScopedToken(jwt.ScopedTokenClaims{
		Subject: r.User.String(), OrgID: r.Organization.ID.String(), Purpose: "artifact-download-test", Scopes: []string{"work_orders:read"},
	}, time.Hour)
	require.NoError(t, err)
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for _, tc := range []struct {
			cookie, token string
			status        int
		}{
			{status: http.StatusUnauthorized},
			{token: limited, status: http.StatusForbidden},
			{cookie: cookie, status: http.StatusOK},
		} {
			download := execRequest(server, requestParams{method: method, path: publicURL.RequestURI(), authCookie: tc.cookie, authToken: tc.token})
			require.Equal(t, tc.status, download.Code, download.Body.String())
			if tc.status == http.StatusOK && method == http.MethodGet {
				assert.Equal(t, "image/png", download.Header().Get("Content-Type"))
				assert.Equal(t, png, download.Body.Bytes())
			}
		}
	}
	assert.Equal(t, "Checkout", uploaded.Title)

	postFile := func(body []byte, key, base string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/runner/artifacts", bytes.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "image/png")
		request.Header.Set("Content-Disposition", `attachment; filename="checkout.png"`)
		request.Header.Set("X-SuperPlane-Artifact-Title", "Checkout")
		if key != "" {
			request.Header.Set("X-SuperPlane-Artifact-Key", key)
		}
		if base != "" {
			request.Header.Set("X-SuperPlane-Artifact-Base-Version", base)
		}
		response := httptest.NewRecorder()
		server.Router.ServeHTTP(response, request)
		return response
	}

	keyed := postFile(png, "checkout", "")
	require.Equal(t, http.StatusCreated, keyed.Code, keyed.Body.String())
	var first runnerArtifactResponse
	require.NoError(t, json.Unmarshal(keyed.Body.Bytes(), &first))

	replacedBody := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 16)...)
	replaced := postFile(replacedBody, "checkout", "")
	require.Equal(t, http.StatusOK, replaced.Code, replaced.Body.String())
	conflict := postFile(replacedBody, "checkout", "1")
	assert.Equal(t, http.StatusConflict, conflict.Code, conflict.Body.String())
	var second runnerArtifactResponse
	require.NoError(t, json.Unmarshal(replaced.Body.Bytes(), &second))
	assert.Equal(t, first.ArtifactID, second.ArtifactID)
	assert.NotEqual(t, first.FileID, second.FileID)
	_, err = models.FindFile(database.Conn(), uuid.MustParse(first.FileID))
	assert.ErrorIs(t, err, models.ErrFileNotFound)

	artifacts, err = order.ListArtifacts(database.Conn())
	require.NoError(t, err)
	require.Len(t, artifacts, 2)

	linkPayload, err := json.Marshal(map[string]string{"url": "https://staging.example.com", "title": "Staging", "key": "staging"})
	require.NoError(t, err)
	linkRequest := httptest.NewRequest(http.MethodPost, "/api/v1/runner/artifacts/links", bytes.NewReader(linkPayload))
	linkRequest.Header.Set("Authorization", "Bearer "+token)
	linkRequest.Header.Set("Content-Type", "application/json")
	linkResponse := httptest.NewRecorder()
	server.Router.ServeHTTP(linkResponse, linkRequest)
	require.Equal(t, http.StatusCreated, linkResponse.Code, linkResponse.Body.String())

	conflict = postFile(png, "staging", "1")
	assert.Equal(t, http.StatusBadRequest, conflict.Code)
	artifacts, err = order.ListArtifacts(database.Conn())
	require.NoError(t, err)
	require.Len(t, artifacts, 3)

	t.Run("cancellation during file transfer preserves the previous file", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		db := database.DB(ctx)
		var rejectedKey string
		blob.SetCurrent(artifactUploadFixtureStore{Provider: store, afterPut: func(key string) error {
			rejectedKey = key
			return db.Transaction(func(tx *gorm.DB) error {
				_, err := run.RequestCancellation(tx, nil)
				return err
			})
		}})
		defer blob.SetCurrent(store)

		denied := postFile(png, "checkout", "")
		require.Equal(t, http.StatusForbidden, denied.Code, denied.Body.String())
		require.NotEmpty(t, rejectedKey)
		_, err := store.Head(ctx, rejectedKey)
		require.ErrorIs(t, err, blob.ErrNotFound)
		files, err := models.ListFilesForFactory(db, factoryModel.ID, 10)
		require.NoError(t, err)
		require.Len(t, files, 2)
		artifact, err := order.FindArtifactByKey(db, scopedArtifactLinkKey(order.ID, "checkout"))
		require.NoError(t, err)
		assert.Equal(t, second.ArtifactID, artifact.ID.String())
		assert.Equal(t, second.FileID, artifactStoredFileID(artifact).String())
		publicURL, err := url.Parse(second.PublicURL)
		require.NoError(t, err)
		download := execRequest(server, requestParams{method: http.MethodGet, path: publicURL.RequestURI(), authCookie: cookie})
		assert.Equal(t, http.StatusOK, download.Code)
		assert.Equal(t, replacedBody, download.Body.Bytes())
	})
}

func TestRunnerArtifactReplacementRespectsQuota(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	t.Setenv("BASE_URL", "http://files.test")
	store, err := filesystem.New(t.TempDir())
	require.NoError(t, err)
	blob.SetCurrent(store)
	t.Cleanup(func() { blob.SetCurrent(nil) })

	signer := jwt.NewSigner("test")
	server := newRunnerArtifactTestServer(t, r, signer)

	factoryModel, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(database.Conn(), "Capture checkout", "Show the checkout state", &r.User, nil, nil)
	require.NoError(t, err)
	line, err := factoryModel.CreateLine(database.Conn(), support.RandomName("line"), nil)
	require.NoError(t, err)
	dispatch := support.CreateFactoryLineDispatch(t, r.Organization.ID, factoryModel.ID, order.ID, line.ID, line.Name, nil)

	const nodeID = "implementation-agent"
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: nodeID,
		Name:   "Implementation Agent",
		Type:   models.NodeTypeComponent,
	}}, nil)
	require.NoError(t, database.Conn().Model(canvas).Update("factory_id", factoryModel.ID).Error)

	rootEvent := support.EmitCanvasEventForNode(t, canvas.ID, nodeID, "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(database.Conn(), rootEvent)
	require.NoError(t, err)
	nodeExecution := createExecutionForCanvasRun(t, run, rootEvent.ID, nodeID)

	now := time.Now()
	require.NoError(t, database.Conn().Create(&models.FactoryWorkOrderExecution{
		ID:             uuid.New(),
		OrganizationID: r.Organization.ID,
		FactoryID:      factoryModel.ID,
		WorkOrderID:    order.ID,
		LineID:         line.ID,
		LineDispatchID: dispatch.ID,
		StepIndex:      0,
		StepName:       "Implement",
		RunID:          &run.ID,
		Status:         models.FactoryWorkOrderExecutionStatusRunning,
		CreatedAt:      now,
		UpdatedAt:      now,
	}).Error)

	token, err := runneraction.MintArtifactUploadToken(signer, runneraction.ArtifactUploadScope{
		OrganizationID:  r.Organization.ID,
		FactoryID:       factoryModel.ID,
		WorkOrderID:     order.ID,
		CanvasID:        canvas.ID,
		CanvasRunID:     run.ID,
		NodeExecutionID: nodeExecution.ID,
		NodeID:          nodeID,
	}, time.Minute)
	require.NoError(t, err)

	postFile := func(body []byte, base string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/runner/artifacts", bytes.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "image/png")
		request.Header.Set("Content-Disposition", `attachment; filename="checkout.png"`)
		request.Header.Set("X-SuperPlane-Artifact-Key", "checkout")
		if base != "" {
			request.Header.Set("X-SuperPlane-Artifact-Base-Version", base)
		}
		response := httptest.NewRecorder()
		server.Router.ServeHTTP(response, request)
		return response
	}

	originalBody := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 16)...)
	created := postFile(originalBody, "")
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	var uploaded runnerArtifactResponse
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &uploaded))
	originalFileID := uuid.MustParse(uploaded.FileID)

	var filler *models.File
	for i := 0; i < models.MaxFilesPerWorkOrder-1; i++ {
		file, createErr := models.CreatePendingFile(database.Conn(), models.CreateFileParams{
			Scope:          blob.ScopeTask,
			OrganizationID: r.Organization.ID,
			FactoryID:      factoryModel.ID,
			WorkOrderID:    order.ID,
			Filename:       "extra.png",
			ContentType:    "image/png",
			CreatedByID:    r.User,
		})
		require.NoError(t, createErr)
		require.NoError(t, file.MarkReady(database.Conn(), 1, "x"))
		filler = file
	}
	require.NoError(t, database.Conn().Model(&models.File{}).Where("id = ?", originalFileID).Update("size_bytes", 10).Error)
	require.NoError(t, database.Conn().Model(filler).Update("size_bytes", models.MaxOrganizationFileBytes-97).Error)

	openCount, err := models.CountOpenTaskFiles(database.Conn(), order.ID)
	require.NoError(t, err)
	require.Equal(t, int64(models.MaxFilesPerWorkOrder), openCount)

	tooLarge := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{2}, 72)...)
	require.Len(t, tooLarge, 80)
	rejected := postFile(tooLarge, "1")
	assert.Equal(t, http.StatusRequestEntityTooLarge, rejected.Code, rejected.Body.String())
	assert.Contains(t, rejected.Body.String(), "organization storage limit")

	original, err := models.FindFile(database.Conn(), originalFileID)
	require.NoError(t, err)
	assert.Equal(t, models.FileStateReady, original.State)
	artifacts, err := order.ListArtifacts(database.Conn())
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	assert.Equal(t, originalFileID, artifactStoredFileID(&artifacts[0]))
	openCount, err = models.CountOpenTaskFiles(database.Conn(), order.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(models.MaxFilesPerWorkOrder), openCount)

	require.NoError(t, database.Conn().Model(filler).Update("size_bytes", models.MaxOrganizationFileBytes-98).Error)
	replaced := postFile(tooLarge, "1")
	require.Equal(t, http.StatusOK, replaced.Code, replaced.Body.String())
	var second runnerArtifactResponse
	require.NoError(t, json.Unmarshal(replaced.Body.Bytes(), &second))
	assert.Equal(t, uploaded.ArtifactID, second.ArtifactID)
	assert.NotEqual(t, uploaded.FileID, second.FileID)
	_, err = models.FindFile(database.Conn(), originalFileID)
	assert.ErrorIs(t, err, models.ErrFileNotFound)
	openCount, err = models.CountOpenTaskFiles(database.Conn(), order.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(models.MaxFilesPerWorkOrder), openCount)
}

func TestRunnerArtifactUploadFromPRDiscussion(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	t.Setenv("BASE_URL", "http://files.test")
	store, err := filesystem.New(t.TempDir())
	require.NoError(t, err)
	blob.SetCurrent(store)
	t.Cleanup(func() { blob.SetCurrent(nil) })

	signer := jwt.NewSigner("test")
	server := newRunnerArtifactTestServer(t, r, signer)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Adjust checkout", "Update the checkout UI", &r.User, nil, nil)
	require.NoError(t, err)
	pullRequest, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{
		Provider:   models.FactoryPullRequestProviderGitHub,
		Repository: "acme/app",
		Number:     42,
		URL:        "https://github.com/acme/app/pull/42",
		Title:      "Adjust checkout",
		State:      models.FactoryPullRequestStateOpen,
	})
	require.NoError(t, err)

	const nodeID = "address-pr-feedback"
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: nodeID,
		Name:   "Address PR feedback",
		Type:   models.NodeTypeComponent,
	}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factoryModel.ID).Error)
	rootEvent := support.EmitCanvasEventForNode(t, canvas.ID, nodeID, "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, rootEvent)
	require.NoError(t, err)
	nodeExecution := createExecutionForCanvasRun(t, run, rootEvent.ID, nodeID)
	_, err = runneraction.ResolveArtifactRunContext(db, run.ID)
	assert.ErrorIs(t, err, runneraction.ErrArtifactRunScopeNotFound)

	handler, err := factoryModel.CreatePRFeedbackHandler(
		db,
		canvas.ID,
		models.FactoryPRFeedbackHandlerSubjectGitHubPullRequest,
		models.FactoryPRFeedbackHandlerSourcePullRequestDiscussion,
	)
	require.NoError(t, err)
	_, err = pullRequest.CreateActivity(db, models.FactoryPullRequestActivityParams{
		RunID:             run.ID,
		FeedbackHandlerID: &handler.ID,
		Access:            models.FactoryPullRequestAccessExclusive,
	})
	require.NoError(t, err)

	runContext, err := runneraction.ResolveArtifactRunContext(db, run.ID)
	require.NoError(t, err)
	assert.Equal(t, order.ID, runContext.WorkOrderID)
	assert.Nil(t, runContext.LineExecution)

	t.Setenv("JWT_SECRET", "test")
	assertRunnerOwnerAccess(t, server, core.ExecutionContext{ID: nodeExecution.ID, RunID: run.ID, WorkflowID: canvas.ID.String(), OrganizationID: r.Organization.ID.String(), NodeID: nodeID, BaseURL: "http://files.test"}, nil, order.ID)
	environment := runneraction.AttachArtifactUploadEnv(core.ExecutionContext{
		ID:         nodeExecution.ID,
		RunID:      run.ID,
		WorkflowID: canvas.ID.String(),
		NodeID:     nodeID,
		BaseURL:    "http://files.test",
	}, nil, 60, true)
	require.True(t, runneraction.HasArtifactUploadToken(environment))
	token := runnerTokenFrom(runneraction.AttachRunnerEnv(core.ExecutionContext{
		ID: nodeExecution.ID, RunID: run.ID, WorkflowID: canvas.ID.String(),
		OrganizationID: r.Organization.ID.String(), NodeID: nodeID, BaseURL: "http://files.test",
	}, environment, 60))
	require.NotEmpty(t, token)

	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 16)...)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/runner/artifacts", bytes.NewReader(png))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "image/png")
	request.Header.Set("Content-Disposition", `attachment; filename="checkout-feedback.png"`)
	response := httptest.NewRecorder()
	server.Router.ServeHTTP(response, request)
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())

	events, err := order.ListEvents(db, 20, nil)
	require.NoError(t, err)
	var artifactAdded factory.WorkOrderArtifactAdded
	for _, event := range events {
		if event.Type != factory.EventTypeOrderArtifactAdded {
			continue
		}
		require.NoError(t, json.Unmarshal(event.Data, &artifactAdded))
		break
	}
	require.NotNil(t, artifactAdded.Automation)
	assert.Equal(t, canvas.ID, artifactAdded.Automation.AppID)
	assert.Equal(t, nodeID, artifactAdded.Automation.NodeID)
	assert.Equal(t, uuid.Nil, artifactAdded.Automation.LineID)
	assert.Nil(t, artifactAdded.Automation.StepIndex)
	require.NotNil(t, artifactAdded.Run)
	assert.Equal(t, run.ID, artifactAdded.Run.ID)

	require.NoError(t, db.Model(handler).Update("source", models.FactoryPRFeedbackHandlerSourcePullRequestChecks).Error)
	_, err = runneraction.ResolveArtifactRunContext(db, run.ID)
	assert.ErrorIs(t, err, runneraction.ErrArtifactRunScopeNotFound)
}

func TestRunnerArtifactUploadFromVisualEvidence(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Show checkout", "Show the checkout state", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = order.CreatePullRequest(db, models.FactoryPullRequestParams{
		Provider:   models.FactoryPullRequestProviderGitHub,
		Repository: "acme/app",
		Number:     42,
		URL:        "https://github.com/acme/app/pull/42",
		Title:      "Show checkout",
		State:      models.FactoryPullRequestStateOpen,
	})
	require.NoError(t, err)

	const nodeID = "on-pr-visual-evidence"
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: nodeID,
		Name:   "On Pull Request",
		Type:   models.NodeTypeTrigger,
		Metadata: datatypes.NewJSONType(models.FactoryAppTemplateMetadata(
			models.FactoryAppTemplateVisualEvidenceID,
			1,
		)),
	}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factoryModel.ID).Error)
	rootEvent := support.EmitCanvasEventForNodeWithData(t, canvas.ID, nodeID, "default", nil, map[string]any{
		"type": "github.pullRequest",
		"data": map[string]any{
			"repository":   map[string]any{"full_name": "acme/app"},
			"pull_request": map[string]any{"number": 42},
		},
	})
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, rootEvent)
	require.NoError(t, err)
	nodeExecution := createExecutionForCanvasRun(t, run, rootEvent.ID, nodeID)

	runContext, err := runneraction.ResolveArtifactRunContext(db, run.ID)
	require.NoError(t, err)
	assert.Equal(t, order.ID, runContext.WorkOrderID)
	assert.Nil(t, runContext.LineExecution)

	t.Setenv("JWT_SECRET", "test")
	assertRunnerOwnerAccess(t, newRunnerArtifactTestServer(t, r, jwt.NewSigner("test")), core.ExecutionContext{ID: nodeExecution.ID, RunID: run.ID, WorkflowID: canvas.ID.String(), OrganizationID: r.Organization.ID.String(), NodeID: nodeID, BaseURL: "http://files.test"}, nil, order.ID)
	environment := runneraction.AttachArtifactUploadEnv(core.ExecutionContext{
		ID:         nodeExecution.ID,
		RunID:      run.ID,
		WorkflowID: canvas.ID.String(),
		NodeID:     nodeID,
		BaseURL:    "http://files.test",
	}, nil, 60, true)
	assert.True(t, runneraction.HasArtifactUploadToken(environment))
	assert.True(t, runneraction.HasVisualEvidence(environment))
	assert.False(t, runneraction.HasPublishLinks(environment))

	otherCanvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: nodeID,
		Name:   "On Pull Request",
		Type:   models.NodeTypeTrigger,
	}}, nil)
	require.NoError(t, db.Model(otherCanvas).Update("factory_id", factoryModel.ID).Error)
	otherEvent := support.EmitCanvasEventForNodeWithData(t, otherCanvas.ID, nodeID, "default", nil, map[string]any{
		"data": map[string]any{
			"repository":   map[string]any{"full_name": "acme/app"},
			"pull_request": map[string]any{"number": 42},
		},
	})
	otherRun, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, otherEvent)
	require.NoError(t, err)
	createExecutionForCanvasRun(t, otherRun, otherEvent.ID, nodeID)
	_, err = runneraction.ResolveArtifactRunContext(db, otherRun.ID)
	assert.ErrorIs(t, err, runneraction.ErrArtifactRunScopeNotFound)
}

func TestRunnerPublishLinkFromCustomAutomation(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	t.Setenv("BASE_URL", "http://files.test")
	t.Setenv("JWT_SECRET", "test")
	signer := jwt.NewSigner("test")
	server := newRunnerArtifactTestServer(t, r, signer)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Deploy staging", "Publish the staging URL", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = order.CreatePullRequest(db, models.FactoryPullRequestParams{
		Provider:   models.FactoryPullRequestProviderGitHub,
		Repository: "acme/app",
		Number:     42,
		URL:        "https://github.com/acme/app/pull/42",
		Title:      "Deploy staging",
		State:      models.FactoryPullRequestStateOpen,
	})
	require.NoError(t, err)

	const nodeID = "verify"
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: nodeID,
		Name:   "Verify",
		Type:   models.NodeTypeComponent,
		Metadata: datatypes.NewJSONType(models.FactoryAppTemplateMetadata(
			models.FactoryAppTemplateCustomAutomationID,
			1,
		)),
	}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factoryModel.ID).Error)
	rootEvent := support.EmitCanvasEventForNodeWithData(t, canvas.ID, nodeID, "default", nil, map[string]any{
		"type": "github.pullRequest",
		"data": map[string]any{
			"workOrder": map[string]any{"id": order.ID.String()},
		},
	})
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, rootEvent)
	require.NoError(t, err)
	nodeExecution := createExecutionForCanvasRun(t, run, rootEvent.ID, nodeID)

	runContext, err := runneraction.ResolveArtifactRunContext(db, run.ID)
	require.NoError(t, err)
	assert.Equal(t, order.ID, runContext.WorkOrderID)
	assert.True(t, runContext.PublishLinks)
	assertRunnerOwnerAccess(t, server, core.ExecutionContext{ID: nodeExecution.ID, RunID: run.ID, WorkflowID: canvas.ID.String(), OrganizationID: r.Organization.ID.String(), NodeID: nodeID, BaseURL: "http://files.test"}, nil, order.ID)

	environment := runneraction.AttachArtifactUploadEnv(core.ExecutionContext{
		ID:         nodeExecution.ID,
		RunID:      run.ID,
		WorkflowID: canvas.ID.String(),
		NodeID:     nodeID,
		BaseURL:    "http://files.test",
	}, nil, 60, false)
	require.True(t, runneraction.HasArtifactUploadToken(environment))
	assert.True(t, runneraction.HasPublishLinks(environment))
	assert.False(t, runneraction.HasVisualEvidence(environment))
	token := runnerTokenFrom(runneraction.AttachRunnerEnv(core.ExecutionContext{
		ID: nodeExecution.ID, RunID: run.ID, WorkflowID: canvas.ID.String(),
		OrganizationID: r.Organization.ID.String(), NodeID: nodeID, BaseURL: "http://files.test",
	}, environment, 60))
	require.NotEmpty(t, token)

	postLink := func(url string, base *int64) *httptest.ResponseRecorder {
		payloadMap := map[string]any{"url": url, "title": "Staging", "key": "staging"}
		if base != nil {
			payloadMap["base_version"] = *base
		}
		payload, err := json.Marshal(payloadMap)
		require.NoError(t, err)
		request := httptest.NewRequest(http.MethodPost, "/api/v1/runner/artifacts/links", bytes.NewReader(payload))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		server.Router.ServeHTTP(response, request)
		return response
	}

	created := postLink("https://staging.example.com/pr-42", nil)
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	linkVersion := int64(1)
	updated := postLink("https://staging.example.com/pr-42-b", &linkVersion)
	require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())

	artifacts, err := order.ListArtifacts(db)
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	assert.Equal(t, models.FactoryWorkOrderArtifactTypeLink, artifacts[0].Type)
	require.NotNil(t, artifacts[0].Key)
	assert.Equal(t, order.ID.String()+":staging", *artifacts[0].Key)
	var data map[string]any
	require.NoError(t, json.Unmarshal(artifacts[0].Data, &data))
	assert.Equal(t, "https://staging.example.com/pr-42-b", data["url"])
	assert.Equal(t, "Staging", data["title"])

	events, err := order.ListEvents(db, 20, nil)
	require.NoError(t, err)
	added := 0
	for _, event := range events {
		if event.Type == factory.EventTypeOrderArtifactAdded {
			added++
		}
	}
	assert.Equal(t, 1, added)

	rejectedVersion := int64(2)
	rejected := postLink("javascript:alert(1)", &rejectedVersion)
	assert.Equal(t, http.StatusBadRequest, rejected.Code)

	postMarkdown := func(body string, key string, base *int64) *httptest.ResponseRecorder {
		payloadMap := map[string]any{
			"body":  body,
			"title": "Preview login",
			"key":   key,
		}
		if base != nil {
			payloadMap["base_version"] = *base
		}
		payload, err := json.Marshal(payloadMap)
		require.NoError(t, err)
		request := httptest.NewRequest(http.MethodPost, "/api/v1/runner/artifacts/markdown", bytes.NewReader(payload))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		server.Router.ServeHTTP(response, request)
		return response
	}

	login := "Email: demo@operately.dev\n\nPassword: preview-demo-1\n"
	createdNote := postMarkdown(login, "preview-login", nil)
	require.Equal(t, http.StatusCreated, createdNote.Code, createdNote.Body.String())
	noteVersion := int64(1)
	updatedNote := postMarkdown("Email: demo@operately.dev\n\nPassword: preview-demo-2\n", "preview-login", &noteVersion)
	require.Equal(t, http.StatusOK, updatedNote.Code, updatedNote.Body.String())

	artifacts, err = order.ListArtifacts(db)
	require.NoError(t, err)
	require.Len(t, artifacts, 2)
	var note models.FactoryWorkOrderArtifact
	var link models.FactoryWorkOrderArtifact
	for _, artifact := range artifacts {
		switch artifact.Type {
		case models.FactoryWorkOrderArtifactTypeMarkdown:
			note = artifact
		case models.FactoryWorkOrderArtifactTypeLink:
			link = artifact
		}
	}
	require.NotNil(t, note.Key)
	assert.Equal(t, order.ID.String()+":preview-login", *note.Key)
	data = map[string]any{}
	require.NoError(t, json.Unmarshal(note.Data, &data))
	assert.Equal(t, "Email: demo@operately.dev\n\nPassword: preview-demo-2", data["body"])
	assert.Equal(t, "Preview login", data["title"])
	data = map[string]any{}
	require.NoError(t, json.Unmarshal(link.Data, &data))
	assert.Equal(t, "https://staging.example.com/pr-42-b", data["url"])

	emptyNote := postMarkdown("  ", "preview-login", nil)
	assert.Equal(t, http.StatusBadRequest, emptyNote.Code)
	conflictNote := postMarkdown(login, "staging", &rejectedVersion)
	assert.Equal(t, http.StatusBadRequest, conflictNote.Code)

	webhookEvent := support.EmitCanvasEventForNodeWithData(t, canvas.ID, nodeID, "default", nil, map[string]any{
		"type": "github.pullRequest",
		"data": map[string]any{
			"repository":   map[string]any{"full_name": "acme/app"},
			"pull_request": map[string]any{"number": 42},
		},
	})
	webhookRun, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, webhookEvent)
	require.NoError(t, err)
	createExecutionForCanvasRun(t, webhookRun, webhookEvent.ID, nodeID)
	webhookContext, err := runneraction.ResolveArtifactRunContext(db, webhookRun.ID)
	require.NoError(t, err)
	assert.Equal(t, order.ID, webhookContext.WorkOrderID)
}

func newRunnerArtifactTestServer(
	t *testing.T,
	r *support.ResourceRegistry,
	signer *jwt.Signer,
) *Server {
	t.Helper()
	server, err := NewServer(
		r.Encryptor,
		r.Registry,
		signer,
		support.NewOIDCProvider(),
		"",
		"http://localhost",
		"http://localhost",
		"test",
		"/app/templates",
		r.AuthService, false,
		nil,
	)
	require.NoError(t, err)
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
	return server
}

func TestArtifactSignatureMatchesSupportedTypes(t *testing.T) {
	tests := []struct {
		contentType string
		prefix      []byte
	}{
		{contentType: "image/png", prefix: []byte("\x89PNG\r\n\x1a\nrest")},
		{contentType: "image/jpeg", prefix: []byte{0xff, 0xd8, 0xff, 0xe0}},
		{contentType: "image/webp", prefix: []byte("RIFF1234WEBP")},
		{contentType: "video/webm", prefix: []byte{0x1a, 0x45, 0xdf, 0xa3}},
		{contentType: "video/mp4", prefix: []byte("0000ftyp")},
	}
	for _, test := range tests {
		t.Run(test.contentType, func(t *testing.T) {
			assert.True(t, artifactSignatureMatches(test.contentType, test.prefix))
			assert.False(t, artifactSignatureMatches(test.contentType, []byte("not-media")))
		})
	}
}

func TestValidateArtifactUploadRequestEnforcesSizeAndMediaType(t *testing.T) {
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 16)...)

	valid := httptest.NewRequest(http.MethodPost, "/api/v1/runner/artifacts", bytes.NewReader(png))
	valid.Header.Set("Content-Type", "image/png")
	valid.Header.Set("Content-Disposition", "attachment; filename*=UTF-8''screen.png")
	valid.ContentLength = int64(len(png))
	_, _, _, ok := validateArtifactUploadRequest(httptest.NewRecorder(), valid)
	assert.True(t, ok)

	oversized := httptest.NewRequest(http.MethodPost, "/api/v1/runner/artifacts", bytes.NewReader(png))
	oversized.Header = valid.Header.Clone()
	oversized.ContentLength = int64(100*1024*1024 + 1)
	recorder := httptest.NewRecorder()
	_, _, _, ok = validateArtifactUploadRequest(recorder, oversized)
	assert.False(t, ok)
	assert.Equal(t, http.StatusRequestEntityTooLarge, recorder.Code)

	spoofed := httptest.NewRequest(http.MethodPost, "/api/v1/runner/artifacts", bytes.NewReader([]byte("not a png")))
	spoofed.Header = valid.Header.Clone()
	spoofed.ContentLength = 9
	recorder = httptest.NewRecorder()
	_, _, _, ok = validateArtifactUploadRequest(recorder, spoofed)
	assert.False(t, ok)
	assert.Equal(t, http.StatusUnsupportedMediaType, recorder.Code)
}

func TestArtifactMarkdownRendersImagesInlineAndVideosAsLinks(t *testing.T) {
	assert.Equal(t, "![Checkout](https://files.example/shot.png)", artifactMarkdown("Checkout", "image/png", "https://files.example/shot.png"))
	assert.Equal(t, "[Watch Checkout](https://files.example/demo.webm)", artifactMarkdown("Checkout", "video/webm", "https://files.example/demo.webm"))
	assert.Equal(t, `![Checkout\\](https://files.example/shot.png)`, artifactMarkdown(`Checkout\`, "image/png", "https://files.example/shot.png"))
	assert.Equal(t, `![Checkout\\\]](https://files.example/shot.png)`, artifactMarkdown(`Checkout\]`, "image/png", "https://files.example/shot.png"))
}

func TestDecodeArtifactTitleSupportsUTF8(t *testing.T) {
	assert.Equal(t, "Checkout → success", decodeArtifactTitle("Checkout%20%E2%86%92%20success"))
	assert.Equal(t, "注文確認", decodeArtifactTitle("%E6%B3%A8%E6%96%87%E7%A2%BA%E8%AA%8D"))
	assert.Equal(t, "100% complete", decodeArtifactTitle("100% complete"))
}

func TestArtifactFilenameMatchesContentType(t *testing.T) {
	assert.True(t, artifactFilenameMatchesContentType("screen.PNG", "image/png"))
	assert.True(t, artifactFilenameMatchesContentType("screen.jpeg", "image/jpeg"))
	assert.True(t, artifactFilenameMatchesContentType("demo.webm", "video/webm"))
	assert.False(t, artifactFilenameMatchesContentType("demo.png", "video/webm"))
	assert.False(t, artifactFilenameMatchesContentType("demo", "video/mp4"))
}

type artifactReadSeekCloser struct {
	*bytes.Reader
}

func (artifactReadSeekCloser) Close() error { return nil }

type artifactProvider struct {
	name      string
	content   []byte
	signedURL string
	signedTTL time.Duration
}

func (p *artifactProvider) Name() string { return p.name }
func (p *artifactProvider) Put(context.Context, string, io.Reader, blob.PutOptions) error {
	return nil
}
func (p *artifactProvider) Get(context.Context, string) (io.ReadCloser, error) {
	return artifactReadSeekCloser{Reader: bytes.NewReader(p.content)}, nil
}
func (p *artifactProvider) GetRange(_ context.Context, _ string, offset, length int64) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(p.content[offset : offset+length])), nil
}
func (p *artifactProvider) Head(context.Context, string) (*blob.ObjectInfo, error) {
	return &blob.ObjectInfo{Size: int64(len(p.content))}, nil
}
func (p *artifactProvider) Delete(context.Context, string) error { return nil }
func (p *artifactProvider) SignedGetURL(_ context.Context, _ string, ttl time.Duration) (string, error) {
	p.signedTTL = ttl
	return p.signedURL, nil
}

func TestServePublicArtifactSupportsFilesystemRanges(t *testing.T) {
	provider := &artifactProvider{name: blob.ProviderFilesystem, content: []byte("0123456789")}
	file := &models.File{
		ID:          uuid.New(),
		Filename:    "demo.webm",
		ContentType: "video/webm",
		SizeBytes:   10,
		StorageKey:  "artifact/demo",
		UpdatedAt:   time.Now(),
	}
	request := httptest.NewRequest(http.MethodGet, "/artifact", nil)
	request.Header.Set("Range", "bytes=2-5")
	response := httptest.NewRecorder()

	servePublicArtifact(response, request, provider, file)

	assert.Equal(t, http.StatusPartialContent, response.Code)
	assert.Equal(t, "2345", response.Body.String())
	assert.Equal(t, "bytes 2-5/10", response.Header().Get("Content-Range"))
}

func TestServePublicArtifactRedirectsS3Gets(t *testing.T) {
	provider := &artifactProvider{name: blob.ProviderS3, signedURL: "https://s3.example/signed"}
	file := &models.File{Filename: "screen.png", ContentType: "image/png", SizeBytes: 8, StorageKey: "artifact/screen"}
	response := httptest.NewRecorder()

	servePublicArtifact(response, httptest.NewRequest(http.MethodGet, "/artifact", nil), provider, file)

	assert.Equal(t, http.StatusTemporaryRedirect, response.Code)
	assert.Equal(t, provider.signedURL, response.Header().Get("Location"))
	assert.Equal(t, 5*time.Minute, provider.signedTTL)
}

func TestServePublicArtifactRedirectsGCSGets(t *testing.T) {
	provider := &artifactProvider{name: blob.ProviderGCS, signedURL: "https://storage.example/signed"}
	file := &models.File{Filename: "screen.png", ContentType: "image/png", SizeBytes: 8, StorageKey: "artifact/screen"}
	response := httptest.NewRecorder()

	servePublicArtifact(response, httptest.NewRequest(http.MethodGet, "/artifact", nil), provider, file)

	assert.Equal(t, http.StatusTemporaryRedirect, response.Code)
	assert.Equal(t, provider.signedURL, response.Header().Get("Location"))
	assert.Equal(t, 5*time.Minute, provider.signedTTL)
}

func TestServePublicArtifactRedirectsAzureGets(t *testing.T) {
	provider := &artifactProvider{name: blob.ProviderAzure, signedURL: "https://acct.blob.core.windows.net/superplane/signed"}
	file := &models.File{Filename: "screen.png", ContentType: "image/png", SizeBytes: 8, StorageKey: "artifact/screen"}
	response := httptest.NewRecorder()

	servePublicArtifact(response, httptest.NewRequest(http.MethodGet, "/artifact", nil), provider, file)

	assert.Equal(t, http.StatusTemporaryRedirect, response.Code)
	assert.Equal(t, provider.signedURL, response.Header().Get("Location"))
	assert.Equal(t, 5*time.Minute, provider.signedTTL)
}

func TestServePublicArtifactAnswersHeadWithoutReadingObject(t *testing.T) {
	provider := &artifactProvider{name: blob.ProviderFilesystem}
	file := &models.File{Filename: "screen.png", ContentType: "image/png", SizeBytes: 42}
	response := httptest.NewRecorder()

	servePublicArtifact(response, httptest.NewRequest(http.MethodHead, "/artifact", nil), provider, file)

	require.Equal(t, http.StatusOK, response.Code)
	assert.Equal(t, "42", response.Header().Get("Content-Length"))
	assert.Empty(t, response.Body.String())
}

func TestGuardArtifactBaseVersionRequiresAVersionForStandalonePoster(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Poster", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	request, _, err := chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "rev", PayloadHash: "hash", Revision: []byte(`{"pull_request":"https://github.com/acme/app/pull/4","branch":"fix"}`),
	})
	require.NoError(t, err)
	runID := uuid.New()
	require.NoError(t, db.Model(request).Update("run_id", runID).Error)
	_, err = order.CreateArtifact(db, models.FactoryWorkOrderArtifactParams{
		Type: models.FactoryWorkOrderArtifactTypeMarkdown, Key: "clip", Data: map[string]any{"body": "video"},
	})
	require.NoError(t, err)
	_, err = order.CreateArtifact(db, models.FactoryWorkOrderArtifactParams{
		Type: models.FactoryWorkOrderArtifactTypeMarkdown, Key: "clip:poster", Data: map[string]any{"body": "poster"},
	})
	require.NoError(t, err)

	_, _, err = guardArtifactBaseVersion(db, order, "clip", nil, runID)
	assert.ErrorIs(t, err, models.ErrArtifactBaseVersionNeeded)
	_, _, err = guardArtifactBaseVersion(db, order, "clip:poster", nil, runID)
	assert.ErrorIs(t, err, models.ErrArtifactBaseVersionNeeded)
}

func TestRunnerArtifactHTTPReplacesVideoAndPosterTogether(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	t.Setenv("BASE_URL", "http://files.test")
	t.Setenv("JWT_SECRET", "test")
	store, err := filesystem.New(t.TempDir())
	require.NoError(t, err)
	blob.SetCurrent(store)
	t.Cleanup(func() { blob.SetCurrent(nil) })

	signer := jwt.NewSigner("test")
	server := newRunnerArtifactTestServer(t, r, signer)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Poster", "", &r.User, nil, nil)
	require.NoError(t, err)
	line, err := factoryModel.CreateLine(db, support.RandomName("line"), nil)
	require.NoError(t, err)
	dispatch := support.CreateFactoryLineDispatch(t, r.Organization.ID, factoryModel.ID, order.ID, line.ID, line.Name, nil)
	const nodeID = "agent"
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: nodeID, Name: "Agent", Type: models.NodeTypeComponent,
	}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factoryModel.ID).Error)
	rootEvent := support.EmitCanvasEventForNode(t, canvas.ID, nodeID, "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, rootEvent)
	require.NoError(t, err)
	nodeExecution := createExecutionForCanvasRun(t, run, rootEvent.ID, nodeID)
	now := time.Now()
	require.NoError(t, db.Create(&models.FactoryWorkOrderExecution{
		ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: factoryModel.ID, WorkOrderID: order.ID,
		LineID: line.ID, LineDispatchID: dispatch.ID, StepIndex: 0, StepName: "Agent", RunID: &run.ID,
		Status: models.FactoryWorkOrderExecutionStatusRunning, CreatedAt: now, UpdatedAt: now,
	}).Error)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	request, _, err := chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "rev", PayloadHash: "hash", Revision: []byte(`{"pull_request":"https://github.com/acme/app/pull/4"}`),
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(request).Update("run_id", run.ID).Error)

	token, err := runneraction.MintArtifactUploadToken(signer, runneraction.ArtifactUploadScope{
		OrganizationID: r.Organization.ID, FactoryID: factoryModel.ID, WorkOrderID: order.ID,
		CanvasID: canvas.ID, CanvasRunID: run.ID, NodeExecutionID: nodeExecution.ID, NodeID: nodeID,
	}, time.Minute)
	require.NoError(t, err)
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 16)...)
	webm := append([]byte{0x1a, 0x45, 0xdf, 0xa3}, bytes.Repeat([]byte{0}, 16)...)
	post := func(key, filename, contentType string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/runner/artifacts", bytes.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", contentType)
		request.Header.Set("Content-Disposition", `attachment; filename="`+filename+`"`)
		request.Header.Set("X-SuperPlane-Artifact-Key", key)
		for name, value := range headers {
			request.Header.Set(name, value)
		}
		response := httptest.NewRecorder()
		server.Router.ServeHTTP(response, request)
		return response
	}

	stage := func() string {
		response := post("", "poster.png", "image/png", png, map[string]string{"X-SuperPlane-Artifact-Stage-Poster": "true"})
		require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
		var staged runnerArtifactResponse
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &staged))
		require.NotEmpty(t, staged.FileID)
		assert.Empty(t, staged.ArtifactID)
		return staged.FileID
	}
	video := func(poster, base string) *httptest.ResponseRecorder {
		return post("clip", "clip.webm", "video/webm", webm, map[string]string{
			"X-SuperPlane-Artifact-Poster-ID": poster, "X-SuperPlane-Artifact-Base-Version": base,
		})
	}
	firstPoster := stage()
	first := video(firstPoster, "")
	require.Equal(t, http.StatusCreated, first.Code, first.Body.String())
	standalone := post("clip:poster", "poster.png", "image/png", png, map[string]string{"X-SuperPlane-Artifact-Poster-For": "clip"})
	assert.Equal(t, http.StatusConflict, standalone.Code, standalone.Body.String())
	secondPoster := stage()
	stale := video(secondPoster, "0")
	require.Equal(t, http.StatusConflict, stale.Code, stale.Body.String())
	assertFileState := func(id, state string) {
		file, err := models.FindFile(db, uuid.MustParse(id))
		require.NoError(t, err)
		assert.Equal(t, state, file.State)
	}
	assertFileState(firstPoster, models.FileStateReady)
	assertFileState(secondPoster, models.FileStatePending)
	updated := video(secondPoster, "1")
	require.Equal(t, http.StatusOK, updated.Code, updated.Body.String())
	var result runnerArtifactResponse
	require.NoError(t, json.Unmarshal(updated.Body.Bytes(), &result))
	require.NotNil(t, result.Poster)
	assert.Equal(t, secondPoster, result.Poster.FileID)
	assertFileState(secondPoster, models.FileStateReady)

	// An earlier runner stored the poster without a link from the video.
	require.NoError(t, db.Exec(`UPDATE factory_work_order_artifacts SET data = data - 'posterFileId' WHERE work_order_id = ? AND key LIKE '%clip'`, order.ID).Error)
	relinkedPoster := stage()
	relinked := video(relinkedPoster, "2")
	require.Equal(t, http.StatusOK, relinked.Code, relinked.Body.String())
	assertFileState(relinkedPoster, models.FileStateReady)

	independent := post("clip:poster", "independent.png", "image/png", png, map[string]string{"X-SuperPlane-Artifact-Base-Version": "3"})
	require.Equal(t, http.StatusOK, independent.Code, independent.Body.String())
	var independentPoster runnerArtifactResponse
	require.NoError(t, json.Unmarshal(independent.Body.Bytes(), &independentPoster))
	thirdPoster := stage()
	collision := video(thirdPoster, "3")
	require.Equal(t, http.StatusConflict, collision.Code, collision.Body.String())
	assertFileState(independentPoster.FileID, models.FileStateReady)
	assertFileState(thirdPoster, models.FileStatePending)
}
