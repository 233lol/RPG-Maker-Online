package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"rpgmaker-online/internal/nodeproto"

	"github.com/coder/websocket"
)

const nodeHubWSPath = "/api/v1/node/ws"

// nodeReverseSession is one connected storage node that dialed the main
// program (reverse connection mode).
type nodeReverseSession struct {
	nodeID      string
	backendID   int64
	client      *nodeproto.Client
	connectedAt time.Time
	remoteAddr  string
}

// nodeHub accepts outbound WebSocket connections from storage nodes and lets
// the main program issue requests over the node-initiated connection.
type nodeHub struct {
	app *App

	mu       sync.RWMutex
	sessions map[string]*nodeReverseSession
}

func newNodeHub(app *App) *nodeHub {
	return &nodeHub{app: app, sessions: map[string]*nodeReverseSession{}}
}

func (h *nodeHub) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc(nodeHubWSPath, h.handleWebSocket)
	return mux
}

func (h *nodeHub) matchBackend(nodeID, token string) (*backendRuntime, bool) {
	h.app.backendsMu.RLock()
	defer h.app.backendsMu.RUnlock()
	for _, rt := range h.app.backends {
		if normalizeStorageBackendKind(rt.rec.Kind) != storageBackendKindRemote {
			continue
		}
		if !rt.rec.Enabled || rt.cfg.NodeID != nodeID {
			continue
		}
		matched := constantTimeTokenEqual(token, rt.cfg.Token)
		if !matched {
			for _, old := range rt.cfg.OldTokens {
				if constantTimeTokenEqual(token, old) {
					matched = true
					break
				}
			}
		}
		if !matched {
			continue
		}
		return rt, true
	}
	return nil, false
}

func writeHubJSONError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(nodeproto.ErrorPayload{Error: &nodeproto.RPCError{Code: code, Message: msg}})
}

func (h *nodeHub) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeHubJSONError(w, http.StatusMethodNotAllowed, nodeproto.CodeInvalid, "method not allowed")
		return
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "Bearer "
	if len(auth) <= len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) {
		writeHubJSONError(w, http.StatusUnauthorized, nodeproto.CodeForbidden, "认证失败")
		return
	}
	token := strings.TrimSpace(auth[len(prefix):])
	nodeID := strings.TrimSpace(r.Header.Get("X-Rmo-Node-ID"))
	if nodeID == "" {
		writeHubJSONError(w, http.StatusUnauthorized, nodeproto.CodeForbidden, "缺少节点 ID")
		return
	}
	rt, ok := h.matchBackend(nodeID, token)
	if !ok {
		writeHubJSONError(w, http.StatusUnauthorized, nodeproto.CodeForbidden, "认证失败")
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	client := nodeproto.NewWebSocketClient(context.Background(), conn)
	sess := &nodeReverseSession{
		nodeID: nodeID, backendID: rt.rec.ID, client: client,
		connectedAt: time.Now(), remoteAddr: r.RemoteAddr,
	}
	h.mu.Lock()
	old := h.sessions[nodeID]
	h.sessions[nodeID] = sess
	h.mu.Unlock()
	if old != nil && old.client != client {
		old.client.Close()
	}
	<-client.Done()
	h.mu.Lock()
	if cur := h.sessions[nodeID]; cur == sess {
		delete(h.sessions, nodeID)
	}
	h.mu.Unlock()
}

func (h *nodeHub) session(nodeID string) *nodeReverseSession {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.sessions[nodeID]
}

func (h *nodeHub) client(nodeID string) nodeClient {
	if sess := h.session(nodeID); sess != nil {
		return &wsNodeClient{c: sess.client}
	}
	return nil
}

func (h *nodeHub) sessionStatus(nodeID string) (time.Time, string, bool) {
	sess := h.session(nodeID)
	if sess == nil {
		return time.Time{}, "", false
	}
	return sess.connectedAt, sess.remoteAddr, true
}

var _ io.Closer = (*nodeproto.Client)(nil)
