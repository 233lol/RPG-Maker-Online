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
	maxDataFrame    = 256 << 10
	initialWindow   = 4 << 20
	// windowUpdateThreshold is how many consumed bytes a stream accumulates
	// before sending a batched window update. It must stay well below
	// initialWindow so a stream with buffered data can always reach the next
	// update even if the peer has exhausted its window.
	windowUpdateThreshold = initialWindow / 4
	maxFramePayload       = 4 << 20
	// readLimit leaves room for JSON control frames, including base64
	// fs.read results up to the 8 MiB game read limit.
	readLimit = 16 << 20
)

// dataFramePool recycles frame buffers used for stream data frames. The
// buffer holds a complete frame (header + payload) so payload bytes are read
// from the stream body directly into their final location.
var dataFramePool = sync.Pool{
	New: func() any {
		b := make([]byte, frameHeaderSize+maxDataFrame)
		return &b
	},
}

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

// writeJob is one encoded frame queued for the connection's dedicated writer
// goroutine. release (when set) returns pooled buffers after the write, whether
// it succeeded or failed.
type writeJob struct {
	frame   []byte
	release func()
}

// Server serves requests received over a WebSocket connection. The peer (main
// program) is the RPC client.
type Server struct {
	conn    *websocket.Conn
	handler Handler
	ctx     context.Context
	cancel  context.CancelFunc

	writeCh   chan writeJob
	writeStop chan struct{}
	writeDone chan struct{}
	stopOnce  sync.Once
	writeErr  error

	streamsMu      sync.Mutex
	streams        map[uint32]*serverStream
	requests       map[uint32]bool
	pendingCancels map[uint32]bool
}

// ServeWebSocket runs the node side of the WebSocket RPC protocol until the
// connection closes or ctx is canceled.
func ServeWebSocket(ctx context.Context, conn *websocket.Conn, handler Handler) error {
	sctx, cancel := context.WithCancel(ctx)
	s := &Server{
		conn: conn, handler: handler, ctx: sctx, cancel: cancel,
		writeCh: make(chan writeJob, 64), writeStop: make(chan struct{}), writeDone: make(chan struct{}),
		streams: map[uint32]*serverStream{}, requests: map[uint32]bool{}, pendingCancels: map[uint32]bool{},
	}
	go s.writeLoop()
	defer func() {
		cancel()
		s.stopWriter()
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
			s.streamsMu.Lock()
			s.requests[id] = true
			s.streamsMu.Unlock()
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
		// Only remember cancellations for requests that are still active. A
		// cancel that arrives after the request finished must not leak an
		// entry in pendingCancels.
		if s.requests[id] {
			s.pendingCancels[id] = true
		}
		s.streamsMu.Unlock()
		return
	}
	s.streamsMu.Unlock()
	st.cancel()
	st.closeBody()
}

func (s *Server) finishRequest(id uint32) {
	s.streamsMu.Lock()
	delete(s.requests, id)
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
	s.requests = map[uint32]bool{}
	s.pendingCancels = map[uint32]bool{}
	s.streamsMu.Unlock()
	for _, st := range streams {
		st.cancel()
		st.closeBody()
	}
}

func (s *Server) stopWriter() {
	s.stopOnce.Do(func() {
		close(s.writeStop)
	})
	<-s.writeDone
}

func (s *Server) writeLoop() {
	defer close(s.writeDone)
	for {
		select {
		case <-s.writeStop:
			return
		case job := <-s.writeCh:
			err := s.conn.Write(s.ctx, websocket.MessageBinary, job.frame)
			if job.release != nil {
				job.release()
			}
			if err != nil {
				s.writeErr = err
				s.cancel()
				return
			}
		}
	}
}

func (s *Server) enqueue(job writeJob) error {
	select {
	case <-s.writeDone:
		if s.writeErr != nil {
			return s.writeErr
		}
		return Errorf(CodeUnavailable, "connection closed")
	default:
	}
	select {
	case s.writeCh <- job:
		return nil
	case <-s.writeDone:
		if s.writeErr != nil {
			return s.writeErr
		}
		return Errorf(CodeUnavailable, "connection closed")
	case <-s.ctx.Done():
		return Errorf(CodeUnavailable, "connection closed")
	}
}

func (s *Server) writeFrame(kind byte, id uint32, payload []byte) error {
	return s.enqueue(writeJob{frame: encodeFrame(kind, id, payload)})
}

// writeRawFrame queues a fully encoded frame (header included).
func (s *Server) writeRawFrame(frame []byte) error {
	return s.enqueue(writeJob{frame: frame})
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
	defer s.finishRequest(id)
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
		st := &serverStream{ctx: reqCtx, cancel: cancel, notify: make(chan struct{}, 1), window: initialWindow, body: body, closeBody: closeBody}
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
		var streamErr *RPCError
		for {
			framePtr := dataFramePool.Get().(*[]byte)
			frame := *framePtr
			frame[0] = kindData
			binary.BigEndian.PutUint32(frame[1:5], id)
			n, readErr := fillStreamFrame(body, frame[frameHeaderSize:])
			owned := false
			var sendErr error
			if n > 0 {
				owned, sendErr = s.sendStreamFrame(st, reqCtx, id, framePtr, frame, n)
			}
			if !owned {
				dataFramePool.Put(framePtr)
			}
			if sendErr != nil {
				if rpcErr, ok := sendErr.(*RPCError); ok {
					streamErr = rpcErr
					break
				}
				return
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

// fillStreamFrame reads up to len(buf) bytes from body, coalescing short reads
// so stream bodies that return small chunks still produce full data frames.
func fillStreamFrame(body io.Reader, buf []byte) (int, error) {
	n := 0
	for n < len(buf) {
		m, err := body.Read(buf[n:])
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// sendStreamFrame queues n payload bytes from frame under flow control. If the
// peer's window is smaller than n the frame is split so partial credits are
// used immediately instead of stalling the stream. It reports whether the
// caller's pooled frame buffer was handed to the writer (which releases it
// after writing); otherwise the caller must return it to the pool.
func (s *Server) sendStreamFrame(st *serverStream, ctx context.Context, id uint32, framePtr *[]byte, frame []byte, n int) (bool, error) {
	offset := 0
	for offset < n {
		take, err := st.waitCredit(ctx, int64(n-offset))
		if err != nil {
			return false, err
		}
		remain := int(take)
		if offset == 0 && remain == n {
			job := writeJob{
				frame:   frame[:frameHeaderSize+n],
				release: func() { dataFramePool.Put(framePtr) },
			}
			if err := s.enqueue(job); err != nil {
				return false, err
			}
			return true, nil
		}
		part := make([]byte, frameHeaderSize+remain)
		part[0] = kindData
		binary.BigEndian.PutUint32(part[1:5], id)
		copy(part[frameHeaderSize:], frame[frameHeaderSize+offset:frameHeaderSize+offset+remain])
		if err := s.writeRawFrame(part); err != nil {
			return false, err
		}
		offset += remain
	}
	return false, nil
}

type serverStream struct {
	ctx       context.Context
	cancel    context.CancelFunc
	body      io.Closer
	closeBody func()

	mu     sync.Mutex
	window int64
	notify chan struct{}
}

func (st *serverStream) addCredit(n int64) {
	if n <= 0 {
		return
	}
	st.mu.Lock()
	st.window += n
	st.mu.Unlock()
	select {
	case st.notify <- struct{}{}:
	default:
	}
}

// waitCredit waits until at least one byte of send credit is available and
// consumes up to want bytes, returning how many were granted.
func (st *serverStream) waitCredit(ctx context.Context, want int64) (int64, error) {
	for {
		st.mu.Lock()
		if st.window > 0 {
			take := want
			if st.window < take {
				take = st.window
			}
			st.window -= take
			st.mu.Unlock()
			return take, nil
		}
		st.mu.Unlock()
		select {
		case <-st.notify:
		case <-st.ctx.Done():
			return 0, Errorf(CodeUnavailable, "stream canceled")
		case <-ctx.Done():
			return 0, Errorf(CodeUnavailable, "stream canceled")
		}
	}
}

// Client is the main-program side of a WebSocket RPC connection.
type Client struct {
	conn   *websocket.Conn
	ctx    context.Context
	cancel context.CancelFunc

	writeCh chan writeJob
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
// reader and writer loops. Close releases the connection and fails pending calls.
func NewWebSocketClient(parent context.Context, conn *websocket.Conn) *Client {
	ctx, cancel := context.WithCancel(parent)
	c := &Client{
		conn: conn, ctx: ctx, cancel: cancel, writeCh: make(chan writeJob, 128),
		calls: map[uint32]chan resultPayload{}, heads: map[uint32]chan streamHeadPayload{},
		streams: map[uint32]*ClientStream{}, done: make(chan struct{}),
	}
	conn.SetReadLimit(readLimit)
	go c.writeLoop()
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

func (c *Client) closedError() error {
	c.mu.Lock()
	err := c.closeErr
	c.mu.Unlock()
	if err == nil {
		err = Errorf(CodeUnavailable, "connection closed")
	}
	return err
}

func (c *Client) writeLoop() {
	for {
		select {
		case <-c.ctx.Done():
			return
		case job := <-c.writeCh:
			err := c.conn.Write(c.ctx, websocket.MessageBinary, job.frame)
			if job.release != nil {
				job.release()
			}
			if err != nil {
				go c.fail(Errorf(CodeUnavailable, "connection write failed: %v", err))
				return
			}
		}
	}
}

func (c *Client) enqueue(job writeJob) error {
	select {
	case <-c.done:
		return c.closedError()
	default:
	}
	select {
	case c.writeCh <- job:
		return nil
	case <-c.done:
		return c.closedError()
	case <-c.ctx.Done():
		return c.closedError()
	}
}

func (c *Client) writeFrame(kind byte, id uint32, payload []byte) error {
	return c.enqueue(writeJob{frame: encodeFrame(kind, id, payload)})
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

// ClientStream is a readable RPC stream with byte-level flow control. Incoming
// chunks are kept in a byte-bounded queue (bounded by the peer's send window)
// so the connection reader loop never blocks on one slow consumer and stalls
// unrelated streams.
type ClientStream struct {
	id   uint32
	c    *Client
	meta json.RawMessage

	ctx    context.Context
	cancel context.CancelFunc

	done chan struct{}
	once sync.Once

	mu            sync.Mutex
	queue         [][]byte
	err           *RPCError
	closed        bool
	pendingCredit int64
	notify        chan struct{}
}

func newClientStream(c *Client, id uint32, ctx context.Context, cancel context.CancelFunc) *ClientStream {
	return &ClientStream{id: id, c: c, ctx: ctx, cancel: cancel, done: make(chan struct{}), notify: make(chan struct{}, 1)}
}

// Meta decodes the stream head metadata.
func (s *ClientStream) Meta(out any) error {
	if len(s.meta) == 0 {
		return nil
	}
	return json.Unmarshal(s.meta, out)
}

func (s *ClientStream) signal() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

func (s *ClientStream) push(chunk []byte) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.queue = append(s.queue, chunk)
	s.mu.Unlock()
	s.signal()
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
	for {
		s.mu.Lock()
		if len(s.queue) > 0 {
			chunk := s.queue[0]
			n := copy(p, chunk)
			if n == len(chunk) {
				s.queue[0] = nil
				s.queue = s.queue[1:]
			} else {
				s.queue[0] = chunk[n:]
			}
			var credit int64
			if n > 0 {
				s.pendingCredit += int64(n)
				if s.pendingCredit >= windowUpdateThreshold {
					credit = s.pendingCredit
					s.pendingCredit = 0
				}
			}
			s.mu.Unlock()
			if credit > 0 {
				var payload [4]byte
				binary.BigEndian.PutUint32(payload[:], uint32(credit))
				_ = s.c.writeFrame(kindWindow, s.id, payload[:])
			}
			return n, nil
		}
		err := s.err
		s.mu.Unlock()
		if err != nil {
			return 0, err
		}
		select {
		case <-s.ctx.Done():
			ctxErr := s.ctx.Err()
			_ = s.Close()
			return 0, ctxErr
		case <-s.notify:
		case <-s.done:
			// Loop once more: queued chunks that arrived before the end frame
			// must be drained before reporting EOF or the stream error.
			s.mu.Lock()
			empty := len(s.queue) == 0
			err := s.err
			s.mu.Unlock()
			if empty {
				if err != nil {
					return 0, err
				}
				return 0, io.EOF
			}
		}
	}
}

// Close cancels the stream and releases its resources.
func (s *ClientStream) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.queue = nil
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
