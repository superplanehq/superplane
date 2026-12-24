package runnerapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	runnercontrol "github.com/superplanehq/superplane/pkg/runners/control"
	"github.com/superplanehq/superplane/pkg/workers"
)

const (
	registrationPath            = "/runner/v1/register"
	registrationBodyReadTimeout = 5 * time.Second
)

type Server struct {
	cursorProvider      cursor.Provider
	router              *mux.Router
	signer              *jwt.Signer
	encryptor           crypto.Encryptor
	activeLogStoreName  string
	nodeRequestExecutor *workers.NodeRequestExecutor

	mu          sync.Mutex
	httpServer  *http.Server
	connections map[uuid.UUID]*runnerConnection
}

func NewServer(
	signer *jwt.Signer,
	encryptor crypto.Encryptor,
	activeLogStoreName string,
	nodeRequestExecutor *workers.NodeRequestExecutor,
) (*Server, error) {
	if signer == nil {
		return nil, fmt.Errorf("JWT signer is required")
	}
	if encryptor == nil {
		return nil, fmt.Errorf("encryptor is required")
	}
	activeLogStoreName = strings.TrimSpace(activeLogStoreName)
	if activeLogStoreName == "" {
		return nil, fmt.Errorf("active log store is required")
	}

	server := &Server{
		router:              mux.NewRouter(),
		signer:              signer,
		encryptor:           encryptor,
		activeLogStoreName:  activeLogStoreName,
		nodeRequestExecutor: nodeRequestExecutor,
		connections:         map[uuid.UUID]*runnerConnection{},
	}
	server.registerRoutes()
	return server, nil
}

func (s *Server) Handler() http.Handler {
	return s.router
}

func (s *Server) registerRoutes() {
	s.router.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}).Methods(http.MethodGet)
	s.router.HandleFunc(registrationPath, s.registerRunner).Methods(http.MethodPost)
	s.router.Handle("/runner/v1/tasks/{task_id}/access-token", s.authenticateRunner(http.HandlerFunc(s.issueTaskAccessToken))).Methods(http.MethodPost)
	s.registerClaudeSubscriptionRoutes(http.DefaultTransport)
	s.cursorProvider.Transport = http.DefaultTransport
	for _, path := range []string{cursor.Exchange, cursor.Catalog, cursor.Privacy, cursor.Config, cursor.Team, cursor.TeamRepos, cursor.Stream, cursor.Bidi} {
		s.router.HandleFunc(api.CursorSubscriptionPath+path, s.cursorProxy(path)).Methods(cursor.Method(path))
	}
	s.router.Handle(
		"/runner/v1/connect",
		s.authenticateRunner(http.HandlerFunc(s.connectRunner)),
	).Methods(http.MethodGet)
	s.router.Handle(
		"/runner/v1/tasks/{task_id}/logs/chunks/{sequence}",
		s.authenticateRunner(http.HandlerFunc(s.uploadTaskLogChunk)),
	).Methods(http.MethodPut)
}

func (s *Server) serveStandalone(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && r.URL.Path == registrationPath {
		// Keep the deadline in effect while net/http drains any unread body data.
		controller := http.NewResponseController(w)
		if err := controller.SetReadDeadline(time.Now().Add(registrationBodyReadTimeout)); err != nil {
			log.WithError(err).Error("failed to set runner registration body read deadline")
			w.Header().Set("Connection", "close")
			writeError(w, http.StatusInternalServerError, "runner registration failed")
			// Close the HTTP/1 connection before net/http can drain the body.
			_ = controller.Flush()
			if conn, _, err := controller.Hijack(); err == nil {
				_ = conn.Close()
			}
			return
		}
	}
	s.router.ServeHTTP(w, r)
}

func (s *Server) Serve(address string) error {
	server := &http.Server{
		Addr:              address,
		Handler:           http.HandlerFunc(s.serveStandalone),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       75 * time.Second,
	}
	s.mu.Lock()
	s.httpServer = server
	s.mu.Unlock()
	err := server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	server := s.httpServer
	s.mu.Unlock()
	var shutdownErr error
	if server != nil {
		listenerCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		shutdownErr = server.Shutdown(listenerCtx)
		cancel()
	}

	s.mu.Lock()
	connections := make([]*runnerConnection, 0, len(s.connections))
	for _, connection := range s.connections {
		connections = append(connections, connection)
	}
	s.mu.Unlock()

	for _, connection := range connections {
		_ = connection.write(typedMessage{Type: messageTypeReconnect})
	}

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		s.mu.Lock()
		remaining := len(s.connections)
		s.mu.Unlock()
		if remaining == 0 {
			return shutdownErr
		}
		select {
		case <-ctx.Done():
			for _, connection := range connections {
				_ = connection.socket.WriteControl(
					websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseServiceRestart, "service restart"),
					time.Now().Add(runnerWriteTimeout),
				)
				_ = connection.socket.Close()
			}
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *Server) ConnectionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.connections)
}

func (s *Server) StartControlNotifications(ctx context.Context, gatewayID string) {
	go runnercontrol.ConsumeWithReconnect(ctx, gatewayID, s.wakeConnections)
}

func (s *Server) wakeConnections(notification runnercontrol.Notification) {
	s.mu.Lock()
	connections := make(map[uuid.UUID]*runnerConnection, len(s.connections))
	for id, connection := range s.connections {
		connections[id] = connection
	}
	s.mu.Unlock()

	for runnerID, connection := range connections {
		if notification.RunnerID != "" && notification.RunnerID != runnerID.String() {
			continue
		}
		runner, err := models.FindRunner(database.Conn(), runnerID)
		if err != nil {
			continue
		}
		if notification.FleetID != "" && runner.FleetID.String() != notification.FleetID {
			continue
		}
		if runner.State == models.RunnerStateTerminated {
			_ = connection.write(typedMessage{Type: messageTypeShutdown})
			continue
		}
		task, taskErr := runner.FindActiveTask(database.Conn())
		if taskErr == nil && task.State == models.RunnerTaskStateRunning && task.CancelRequestedAt != nil {
			_ = connection.write(taskControlMessage{
				Type:   messageTypeCancel,
				TaskID: task.ID.String(),
			})
			continue
		}
		_ = connection.write(typedMessage{Type: messageTypePing})
	}
}

func (s *Server) trackConnection(runnerID uuid.UUID, connection *runnerConnection) {
	s.mu.Lock()
	previous := s.connections[runnerID]
	s.connections[runnerID] = connection
	s.mu.Unlock()
	if previous != nil && previous != connection {
		_ = previous.socket.WriteControl(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseServiceRestart, "connection replaced"),
			time.Now().Add(runnerWriteTimeout),
		)
		_ = previous.socket.Close()
	}
}

func (s *Server) untrackConnection(runnerID uuid.UUID, connection *runnerConnection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.connections[runnerID] == connection {
		delete(s.connections, runnerID)
	}
}
