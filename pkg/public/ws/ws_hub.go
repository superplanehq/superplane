package ws

import (
	"context"
	"io"
	"net"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/telemetry"
)

const (
	writeWait  = 10 * time.Second // Time allowed to write a message
	pongWait   = 20 * time.Second // Must receive pong within 20s
	pingPeriod = 10 * time.Second // Ping every 10s
)

// Client represents a connected websocket client
type Client struct {
	hub        *Hub
	conn       *websocket.Conn
	send       chan []byte
	Done       chan struct{}
	workflowID string // Which workflow this client is watching
}

// Hub maintains the set of active clients and broadcasts messages to them
type Hub struct {
	// Registered clients
	clients map[*Client]bool

	// Map of workflow IDs to clients subscribed to that workflow
	workflowSubscriptions map[string]map[*Client]bool

	// Register requests from the clients
	register chan *Client

	// Unregister requests from clients
	unregister chan *Client

	// Guards access to maps and client.send close
	mutex sync.RWMutex
}

// NewHub creates a new hub
func NewHub() *Hub {
	return &Hub{
		clients:               make(map[*Client]bool),
		workflowSubscriptions: make(map[string]map[*Client]bool),
		register:              make(chan *Client),
		unregister:            make(chan *Client),
		mutex:                 sync.RWMutex{},
	}
}

// Run starts the hub processing loop
func (h *Hub) Run() {
	go func() {
		for {
			select {
			case client := <-h.register:
				h.registerClient(client)
			case client := <-h.unregister:
				h.unregisterClient(client)
			}
		}
	}()
}

// registerClient adds a new client to the hub
func (h *Hub) registerClient(client *Client) {
	h.mutex.Lock()
	defer h.mutex.Unlock()

	h.clients[client] = true

	if _, ok := h.workflowSubscriptions[client.workflowID]; !ok {
		h.workflowSubscriptions[client.workflowID] = make(map[*Client]bool)
	}
	h.workflowSubscriptions[client.workflowID][client] = true
	log.Debugf("Client subscribed to workflow: %s", client.workflowID)

	log.Debugf("New client registered %v, total clients: %d", client, len(h.clients))
	telemetry.RecordWebSocketConnectionOpened(context.Background(), KindFromTopic(client.workflowID))
}

// unregisterClient removes a client from the hub
func (h *Hub) unregisterClient(client *Client) {
	h.mutex.Lock()
	defer h.mutex.Unlock()
	h.unregisterClientLocked(client)
}

// unregisterClientLocked removes a client. Caller must hold h.mutex.
func (h *Hub) unregisterClientLocked(client *Client) {
	if _, ok := h.clients[client]; !ok {
		return
	}

	delete(h.clients, client)
	close(client.send)

	if client.workflowID != "" {
		if clients, ok := h.workflowSubscriptions[client.workflowID]; ok {
			delete(clients, client)
			if len(clients) == 0 {
				delete(h.workflowSubscriptions, client.workflowID)
			}
		}
	}

	log.Debugf("Client unregistered, remaining clients: %d", len(h.clients))
	telemetry.RecordWebSocketConnectionClosed(context.Background(), KindFromTopic(client.workflowID))
}

// BroadcastAll sends a message to all connected clients
func (h *Hub) BroadcastAll(message []byte) {
	h.mutex.Lock()
	defer h.mutex.Unlock()

	for client := range h.clients {
		select {
		case client.send <- message:
		default:
			// Buffer full — drop client under the same lock that owns send close.
			h.unregisterClientLocked(client)
		}
	}
}

func (h *Hub) BroadcastToWorkflow(workflowID string, message []byte) {
	h.broadcastToWorkflow(workflowID, message, false)
}

// BroadcastAndCloseTopic queues the final message and removes the subscribers
// under one lock. The write pump sends queued messages before closing.
func (h *Hub) BroadcastAndCloseTopic(topic string, message []byte) {
	h.broadcastToWorkflow(topic, message, true)
}

func (h *Hub) broadcastToWorkflow(workflowID string, message []byte, closeTopic bool) {
	kind := KindFromTopic(workflowID)

	// Hold the write lock for the whole send pass so unregister cannot close
	// client.send concurrently (send on a closed channel panics).
	h.mutex.Lock()
	defer h.mutex.Unlock()

	clients := h.workflowSubscriptions[workflowID]
	if len(clients) == 0 {
		telemetry.RecordWebSocketBroadcast(context.Background(), kind, 0)
		return
	}

	recipients := 0
	for client := range clients {
		select {
		case client.send <- message:
			recipients++
		default:
			h.unregisterClientLocked(client)
			continue
		}
		if closeTopic {
			h.unregisterClientLocked(client)
		}
	}

	telemetry.RecordWebSocketBroadcast(context.Background(), kind, recipients)
}

// CloseTopic drops every client on a topic. The write pump closes the socket.
func (h *Hub) CloseTopic(topic string) {
	h.mutex.Lock()
	defer h.mutex.Unlock()

	clients := h.workflowSubscriptions[topic]
	for client := range clients {
		h.unregisterClientLocked(client)
	}
}

func (h *Hub) WorkflowSubscriberCount(workflowID string) int {
	h.mutex.RLock()
	defer h.mutex.RUnlock()
	return len(h.workflowSubscriptions[workflowID])
}

// NewClient creates a new websocket client
func (h *Hub) NewClient(conn *websocket.Conn, workflowID string) *Client {
	client := &Client{
		hub:        h,
		conn:       conn,
		send:       make(chan []byte, 4096),
		Done:       make(chan struct{}),
		workflowID: workflowID,
	}

	// Register this client with the hub
	h.register <- client

	// Start goroutines for reading and writing
	go client.writePump()
	go client.readPump()

	return client
}

// writePump pumps messages from the hub to the websocket connection
func (c *Client) writePump() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		c.conn.Close()
	}()

	for {
		select {
		case message, ok := <-c.send:
			c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if !ok {
				// The hub closed the channel
				c.conn.WriteMessage(websocket.CloseMessage, []byte{})
				return
			}

			w, err := c.conn.NextWriter(websocket.TextMessage)
			if err != nil {
				return
			}
			w.Write(message)

			if err := w.Close(); err != nil {
				return
			}
		case <-ticker.C:
			c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}

// readPump pumps messages from the websocket connection to the hub
func (c *Client) readPump() {
	defer func() {
		c.hub.unregister <- c
		close(c.Done)
		c.conn.Close()
	}()

	c.conn.SetReadLimit(1024 * 1024) // 1MB max message size
	c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		c.conn.SetReadDeadline(time.Now().Add(pongWait))
		return nil
	})

	// Process incoming messages
	for {
		_, message, err := c.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
				log.Errorf("Unexpected WebSocket closure: %v", err)
			} else if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				// Normal closure cases
				log.Info("WebSocket closed normally")
			} else if err == io.EOF {
				// EOF is common when the client disconnects without sending a close frame
				log.Info("WebSocket connection EOF")
			} else if ne, ok := err.(*net.OpError); ok {
				// Handle network operation errors
				log.Warnf("WebSocket network error: %v", ne)
			} else {
				// Catch any other errors
				log.Warnf("WebSocket read error: %v", err)
			}
			break
		}

		// Handle client messages
		c.handleMessage(message)
	}
}

// handleMessage processes incoming messages from clients
func (c *Client) handleMessage(message []byte) {
	// Handle client messages
	log.Infof("Received message: %s", string(message))
	return
}
