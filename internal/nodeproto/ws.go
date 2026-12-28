package nodeproto

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"sync/atomic"

	"github.com/coder/websocket"
)

// Frame kinds for the WebSocket RPC transport. A frame is:
//
//	[1 byte kind][4 bytes big-endian stream id][payload]
//
// Control payloads are JSON; data payloads are raw pack/file bytes.
const (
	kindRequest    byte = 1
	kindResult     byte = 2
	kindStreamHead byte = 3
	kindData       byte = 4
	kindStreamEnd  byte = 5
	kindCancel     byte = 6
	kindWindow     byte = 7
)

const (
	frameHeaderSize = 5
	maxDataFrame    = 64 << 10
	initialWindow   = 1 << 20
	maxFramePayload = 4 << 20
	// readLimit leaves room for JSON control frames, including base64
	// fs.read results up to the 8 MiB game read limit.
	readLimit = 16 << 20
)

// Handler implements the node API over any transport.
type Handler interface {
	Unary(ctx context.Context, method string, params json.RawMessage) (any, error)
	Stream(ctx context.Context, method string, params json.RawMessage) (meta any, body io.ReadCloser, err error)
}

func encodeFrame(kind byte, id uint32, payload []byte) []byte {
	buf := make([]byte, frameHeaderSize+len(payload))
	buf[0] = kind
	binary.BigEndian.PutUint32(buf[1:5], id)
	copy(buf[5:], payload)
	return buf
}

func parseFrame(msg []byte) (byte, uint32, []byte, bool) {
	if len(msg) < frameHeaderSize {
		return 0, 0, nil, false
	}
	return msg[0], binary.BigEndian.Uint32(msg[1:5]), msg[5:], true
}

func marshalPayload(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	return json.Marshal(v)
}

func rpcErrorFrom(err error) *RPCError {
	if err == nil {
		return nil
	}
	var re *RPCError
	if errors.As(err, &re) {
		return re
	}
	return &RPCError{Code: CodeInternal, Message: err.Error()}
}

// Server serves requests received over a WebSocket connection. The peer (main
// program) is the RPC client.
type Server struct {
	conn    *websocket.Conn
	handler Handler
	ctx     context.Context
	cancel  context.CancelFunc

	writeMu sync.Mutex

	streamsMu      sync.Mutex
	streams        map[uint32]*serverStream
	pendingCancels map[uint32]bool
}

// ServeWebSocket runs the node side of the WebSocket RPC protocol until the
// connection closes or ctx is canceled.
func ServeWebSocket(ctx context.Context, conn *websocket.Conn, handler Handler) error {
	sctx, cancel := context.WithCancel(ctx)
	s := &Server{conn: conn, handler: handler, ctx: sctx, cancel: cancel, streams: map[uint32]*serverStream{}, pendingCancels: map[uint32]bool{}}
	defer func() {
		cancel()
		s.closeAllStreams()
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}()
	conn.SetReadLimit(readLimit)
	for {
		typ, msg, err := conn.Read(sctx)
		if err != nil {
			if sctx.Err() != nil {
				return nil
			}
			return err
		}
		if typ != websocket.MessageBinary {
			continue
		}
		kind, id, payload, ok := parseFrame(msg)
		if !ok {
			continue
		}
		switch kind {
		case kindRequest:
			var req requestPayload
			if err := json.Unmarshal(payload, &req); err != nil {
				s.writeResult(id, nil, Errorf(CodeInvalid, "invalid request: %v", err))
				continue
			}
			go s.handleRequest(id, req)
		case kindCancel:
			s.cancelStream(id)
		case kindWindow:
			if len(payload) < 4 {
				continue
			}
			n := int64(binary.BigEndian.Uint32(payload[:4]))
			if st := s.streamByID(id); st != nil {
				st.addCredit(n)
			}
		}
	}
}

func (s *Server) streamByID(id uint32) *serverStream {
	s.streamsMu.Lock()
	defer s.streamsMu.Unlock()
	return s.streams[id]
}

func (s *Server) cancelStream(id uint32) {
	s.streamsMu.Lock()
	st := s.streams[id]
	if st == nil {
		// The request may still be opening its handler stream. Remember the
		// cancellation so handleRequest can close the body as soon as it exists.
		s.pendingCancels[id] = true
		s.streamsMu.Unlock()
		return
	}
	s.streamsMu.Unlock()
	st.cancel()
	st.closeBody()
}

func (s *Server) clearPendingCancel(id uint32) {
	s.streamsMu.Lock()
	delete(s.pendingCancels, id)
	s.streamsMu.Unlock()
}

func (s *Server) closeAllStreams() {
	s.streamsMu.Lock()
	streams := make([]*serverStream, 0, len(s.streams))
	for _, st := range s.streams {
		streams = append(streams, st)
	}
	s.streams = map[uint32]*serverStream{}
	s.pendingCancels = map[uint32]bool{}
	s.streamsMu.Unlock()
	for _, st := range streams {
		st.cancel()
		st.closeBody()
	}
}

func (s *Server) writeFrame(kind byte, id uint32, payload []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.conn.Write(s.ctx, websocket.MessageBinary, encodeFrame(kind, id, payload))
}

func (s *Server) writeResult(id uint32, result any, rpcErr *RPCError) {
	res := resultPayload{OK: rpcErr == nil, Error: rpcErr}
	if rpcErr == nil {
		raw, err := marshalPayload(result)
		if err != nil {
			res = resultPayload{OK: false, Error: rpcErrorFrom(err)}
		} else {
			res.Result = raw
		}
	}
	body, _ := json.Marshal(res)
	_ = s.writeFrame(kindResult, id, body)
}

func (s *Server) handleRequest(id uint32, req requestPayload) {
	reqCtx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	defer s.clearPendingCancel(id)
	// Peek which methods are streams: try unary first only for unary methods.
	switch req.Method {
	case MethodOpen, MethodPackStream, MethodPackDownload:
		meta, body, err := s.handler.Stream(reqCtx, req.Method, req.Params)
		if err != nil {
			head, _ := json.Marshal(streamHeadPayload{OK: false, Error: rpcErrorFrom(err)})
			_ = s.writeFrame(kindStreamHead, id, head)
			return
		}
		var closeOnce sync.Once
		closeBody := func() {
			closeOnce.Do(func() {
				if body != nil {
					_ = body.Close()
				}
			})
		}
		defer closeBody()
		st := &serverStream{ctx: reqCtx, cancel: cancel, creditChan: make(chan int64, 256), window: initialWindow, body: body, closeBody: closeBody}
		s.streamsMu.Lock()
		canceled := s.pendingCancels[id]
		if canceled {
			delete(s.pendingCancels, id)
		} else {
			s.streams[id] = st
		}
		s.streamsMu.Unlock()
		if canceled {
			st.cancel()
			closeBody()
			return
		}
		defer func() {
			s.streamsMu.Lock()
			delete(s.streams, id)
			s.streamsMu.Unlock()
		}()
		metaRaw, err := marshalPayload(meta)
		if err != nil {
			head, _ := json.Marshal(streamHeadPayload{OK: false, Error: rpcErrorFrom(err)})
			_ = s.writeFrame(kindStreamHead, id, head)
			return
		}
		head, _ := json.Marshal(streamHeadPayload{OK: true, Meta: metaRaw})
		if err := s.writeFrame(kindStreamHead, id, head); err != nil {
			return
		}
		buf := make([]byte, maxDataFrame)
		var streamErr *RPCError
		for {
			n, readErr := body.Read(buf)
			if n > 0 {
				if err := st.waitCredit(reqCtx, int64(n)); err != nil {
					streamErr = rpcErrorFrom(err)
					break
				}
				chunk := append([]byte(nil), buf[:n]...)
				if err := s.writeFrame(kindData, id, chunk); err != nil {
					return
				}
			}
			if readErr != nil {
				if !errors.Is(readErr, io.EOF) {
					streamErr = rpcErrorFrom(readErr)
				}
				break
			}
		}
		end, _ := json.Marshal(streamEndPayload{OK: streamErr == nil, Error: streamErr})
		_ = s.writeFrame(kindStreamEnd, id, end)
	default:
		result, err := s.handler.Unary(reqCtx, req.Method, req.Params)
		if err != nil {
			s.writeResult(id, nil, rpcErrorFrom(err))
			return
		}
		s.writeResult(id, result, nil)
	}
}

type serverStream struct {
	ctx       context.Context
	cancel    context.CancelFunc
	body      io.Closer
	closeBody func()

	creditChan chan int64
	window     int64
}

func (st *serverStream) addCredit(n int64) {
	if n <= 0 {
		return
	}
	select {
	case st.creditChan <- n:
	default:
	}
}

// waitCredit blocks until n bytes of send credit are available.
func (st *serverStream) waitCredit(ctx context.Context, n int64) error {
	for st.window < n {
		select {
		case add := <-st.creditChan:
			st.window += add
		case <-st.ctx.Done():
			return Errorf(CodeUnavailable, "stream canceled")
		case <-ctx.Done():
			return Errorf(CodeUnavailable, "stream canceled")
		}
	}
	st.window -= n
	return nil
}

// Client is the main-program side of a WebSocket RPC connection.
type Client struct {
	conn   *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc

	writeMu sync.Mutex
	nextID  atomic.Uint32

	mu       sync.Mutex
	calls    map[uint32]chan resultPayload
	heads    map[uint32]chan streamHeadPayload
	streams  map[uint32]*ClientStream
	closed   bool
	closeErr error
	done     chan struct{}
}

// NewWebSocketClient wraps an established WebSocket connection and starts its
// reader loop. Close releases the connection and fails pending calls.
func NewWebSocketClient(parent context.Context, conn *websocket.Conn) *Client {
	ctx, cancel := context.WithCancel(parent)
	c := &Client{
		conn: conn, ctx: ctx, cancel: cancel,
		calls: map[uint32]chan resultPayload{}, heads: map[uint32]chan streamHeadPayload{},
		streams: map[uint32]*ClientStream{}, done: make(chan struct{}),
	}
	conn.SetReadLimit(readLimit)
	go c.readLoop()
	return c
}

func (c *Client) Done() <-chan struct{} { return c.done }

func (c *Client) Close() error {
	c.fail(Errorf(CodeUnavailable, "connection closed"))
	return nil
}

func (c *Client) fail(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.closeErr = err
	calls := c.calls
	heads := c.heads
	streams := c.streams
	c.calls = map[uint32]chan resultPayload{}
	c.heads = map[uint32]chan streamHeadPayload{}
	c.streams = map[uint32]*ClientStream{}
	c.mu.Unlock()
	for _, ch := range calls {
		select {
		case ch <- resultPayload{OK: false, Error: rpcErrorFrom(err)}:
		default:
		}
	}
	for _, ch := range heads {
		select {
		case ch <- streamHeadPayload{OK: false, Error: rpcErrorFrom(err)}:
		default:
		}
	}
	for _, st := range streams {
		st.finish(rpcErrorFrom(err))
	}
	c.cancel()
	_ = c.conn.CloseNow()
	close(c.done)
}

func (c *Client) writeFrame(kind byte, id uint32, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	err := c.conn.Write(c.ctx, websocket.MessageBinary, encodeFrame(kind, id, payload))
	if err != nil {
		go c.fail(Errorf(CodeUnavailable, "connection write failed: %v", err))
	}
	return err
}

func (c *Client) readLoop() {
	defer func() {
		var err error = Errorf(CodeUnavailable, "connection closed")
		c.fail(err)
	}()
	for {
		typ, msg, err := c.conn.Read(c.ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageBinary {
			continue
		}
		kind, id, payload, ok := parseFrame(msg)
		if !ok {
			continue
		}
		switch kind {
		case kindResult:
			var res resultPayload
			if json.Unmarshal(payload, &res) != nil {
				res = resultPayload{OK: false, Error: Errorf(CodeInvalid, "invalid result frame")}
			}
			c.mu.Lock()
			ch := c.calls[id]
			delete(c.calls, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- res
			}
		case kindStreamHead:
			var head streamHeadPayload
			if json.Unmarshal(payload, &head) != nil {
				head = streamHeadPayload{OK: false, Error: Errorf(CodeInvalid, "invalid stream head")}
			}
			c.mu.Lock()
			ch := c.heads[id]
			delete(c.heads, id)
			st := c.streams[id]
			c.mu.Unlock()
			if ch != nil {
				ch <- head
			} else if st != nil {
				st.finish(head.Error)
			}
		case kindData:
			c.mu.Lock()
			st := c.streams[id]
			c.mu.Unlock()
			if st != nil {
				st.push(append([]byte(nil), payload...))
			}
		case kindStreamEnd:
			var end streamEndPayload
			if json.Unmarshal(payload, &end) != nil {
				end = streamEndPayload{OK: false, Error: Errorf(CodeInvalid, "invalid stream end")}
			}
			c.mu.Lock()
			st := c.streams[id]
			delete(c.streams, id)
			c.mu.Unlock()
			if st != nil {
				st.finish(end.Error)
			}
		}
	}
}

// Call performs a unary RPC and decodes the JSON result into out.
func (c *Client) Call(ctx context.Context, method string, params, out any) error {
	paramsRaw, err := json.Marshal(params)
	if err != nil {
		return Errorf(CodeInvalid, "invalid params: %v", err)
	}
	reqRaw, _ := json.Marshal(requestPayload{Method: method, Params: paramsRaw})
	id := c.nextID.Add(1)
	ch := make(chan resultPayload, 1)
	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		c.mu.Unlock()
		if err == nil {
			err = Errorf(CodeUnavailable, "connection closed")
		}
		return err
	}
	c.calls[id] = ch
	c.mu.Unlock()
	if err := c.writeFrame(kindRequest, id, reqRaw); err != nil {
		c.mu.Lock()
		delete(c.calls, id)
		c.mu.Unlock()
		return err
	}
	select {
	case res := <-ch:
		if !res.OK {
			if res.Error != nil {
				return res.Error
			}
			return Errorf(CodeInternal, "request failed")
		}
		if out != nil && len(res.Result) > 0 {
			if err := json.Unmarshal(res.Result, out); err != nil {
				return Errorf(CodeInvalid, "decode result: %v", err)
			}
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.calls, id)
		c.mu.Unlock()
		return ctx.Err()
	case <-c.done:
		c.mu.Lock()
		err := c.closeErr
		c.mu.Unlock()
		if err == nil {
			err = Errorf(CodeUnavailable, "connection closed")
		}
		return err
	}
}

// OpenStream starts a streaming RPC and returns a reader over its data.
func (c *Client) OpenStream(ctx context.Context, method string, params any) (*ClientStream, error) {
	paramsRaw, err := json.Marshal(params)
	if err != nil {
		return nil, Errorf(CodeInvalid, "invalid params: %v", err)
	}
	reqRaw, _ := json.Marshal(requestPayload{Method: method, Params: paramsRaw})
	id := c.nextID.Add(1)
	headCh := make(chan streamHeadPayload, 1)
	streamCtx, streamCancel := context.WithCancel(ctx)
	st := newClientStream(c, id, streamCtx, streamCancel)
	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		c.mu.Unlock()
		if err == nil {
			err = Errorf(CodeUnavailable, "connection closed")
		}
		streamCancel()
		return nil, err
	}
	c.heads[id] = headCh
	// Register the stream before sending the request so data frames that
	// arrive immediately after the stream head are never dropped.
	c.streams[id] = st
	c.mu.Unlock()
	if err := c.writeFrame(kindRequest, id, reqRaw); err != nil {
		c.mu.Lock()
		delete(c.heads, id)
		delete(c.streams, id)
		c.mu.Unlock()
		streamCancel()
		return nil, err
	}
	var head streamHeadPayload
	select {
	case head = <-headCh:
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.heads, id)
		delete(c.streams, id)
		c.mu.Unlock()
		// Tell the node to stop opening/sending the stream so its server-side
		// body is not left blocked after the caller has gone away.
		_ = c.writeFrame(kindCancel, id, nil)
		st.finish(rpcErrorFrom(ctx.Err()))
		streamCancel()
		return nil, ctx.Err()
	case <-c.done:
		c.mu.Lock()
		delete(c.heads, id)
		delete(c.streams, id)
		err := c.closeErr
		c.mu.Unlock()
		streamCancel()
		if err == nil {
			err = Errorf(CodeUnavailable, "connection closed")
		}
		return nil, err
	}
	if !head.OK {
		c.mu.Lock()
		delete(c.streams, id)
		c.mu.Unlock()
		st.finish(head.Error)
		streamCancel()
		if head.Error != nil {
			return nil, head.Error
		}
		return nil, Errorf(CodeInternal, "stream open failed")
	}
	st.meta = head.Meta
	return st, nil
}

// ClientStream is a readable RPC stream with byte-level flow control.
type ClientStream struct {
	id   uint32
	c    *Client
	meta json.RawMessage

	ctx    context.Context
	cancel context.CancelFunc

	chunks chan []byte
	done   chan struct{}
	once   sync.Once

	mu     sync.Mutex
	cur    []byte
	err    *RPCError
	closed bool
}

func newClientStream(c *Client, id uint32, ctx context.Context, cancel context.CancelFunc) *ClientStream {
	return &ClientStream{id: id, c: c, ctx: ctx, cancel: cancel, chunks: make(chan []byte, 32), done: make(chan struct{})}
}

// Meta decodes the stream head metadata.
func (s *ClientStream) Meta(out any) error {
	if len(s.meta) == 0 {
		return nil
	}
	return json.Unmarshal(s.meta, out)
}

func (s *ClientStream) push(chunk []byte) {
	select {
	case s.chunks <- chunk:
	case <-s.done:
	}
}

func (s *ClientStream) finish(err *RPCError) {
	s.once.Do(func() {
		s.mu.Lock()
		s.err = err
		s.mu.Unlock()
		close(s.done)
	})
}

func (s *ClientStream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(s.cur) == 0 {
		select {
		case <-s.ctx.Done():
			err := s.ctx.Err()
			_ = s.Close()
			return 0, err
		case chunk, ok := <-s.chunks:
			if !ok {
				chunk = nil
			}
			if len(chunk) > 0 {
				s.cur = chunk
				break
			}
			select {
			case chunk2 := <-s.chunks:
				if len(chunk2) > 0 {
					s.cur = chunk2
					break
				}
			case <-s.ctx.Done():
				err := s.ctx.Err()
				_ = s.Close()
				return 0, err
			case <-s.done:
				s.mu.Lock()
				err := s.err
				s.mu.Unlock()
				if err != nil {
					return 0, err
				}
				return 0, io.EOF
			}
		case <-s.done:
			// Drain any chunks that arrived before the end frame.
			select {
			case chunk := <-s.chunks:
				if len(chunk) > 0 {
					s.cur = chunk
					continue
				}
			default:
			}
			s.mu.Lock()
			err := s.err
			s.mu.Unlock()
			if err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
	}
	n := copy(p, s.cur)
	s.cur = s.cur[n:]
	if n > 0 {
		var payload [4]byte
		binary.BigEndian.PutUint32(payload[:], uint32(n))
		_ = s.c.writeFrame(kindWindow, s.id, payload[:])
	}
	return n, nil
}

// Close cancels the stream and releases its resources.
func (s *ClientStream) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	s.c.mu.Lock()
	delete(s.c.streams, s.id)
	s.c.mu.Unlock()
	_ = s.c.writeFrame(kindCancel, s.id, nil)
	s.finish(Errorf(CodeUnavailable, "stream closed"))
	if s.cancel != nil {
		s.cancel()
	}
	return nil
}
