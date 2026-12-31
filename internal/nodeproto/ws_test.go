package nodeproto

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type blockingStreamBody struct {
	once        sync.Once
	closed      chan struct{}
	readStarted chan struct{}
	startedOnce sync.Once
}

func newBlockingStreamBody() *blockingStreamBody {
	return &blockingStreamBody{closed: make(chan struct{}), readStarted: make(chan struct{})}
}

func (b *blockingStreamBody) Read(p []byte) (int, error) {
	b.startedOnce.Do(func() { close(b.readStarted) })
	<-b.closed
	return 0, io.EOF
}

func (b *blockingStreamBody) Close() error {
	b.once.Do(func() { close(b.closed) })
	return nil
}

func (b *blockingStreamBody) isClosed() bool {
	select {
	case <-b.closed:
		return true
	default:
		return false
	}
}

type testStreamHandler struct {
	started chan struct{}
	release chan struct{}
	body    *blockingStreamBody
}

func (h *testStreamHandler) Unary(context.Context, string, json.RawMessage) (any, error) {
	return nil, errors.New("unary not used")
}

func (h *testStreamHandler) Stream(ctx context.Context, method string, params json.RawMessage) (any, io.ReadCloser, error) {
	if h.started != nil {
		select {
		case h.started <- struct{}{}:
		default:
		}
	}
	if h.release != nil {
		<-h.release
	}
	return map[string]any{"ok": true}, h.body, nil
}

func startStreamTest(t *testing.T, handler Handler) (*Client, func()) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionDisabled})
		if err != nil {
			return
		}
		_ = ServeWebSocket(r.Context(), conn, handler)
	}))
	url := "ws" + strings.TrimPrefix(srv.URL, "http")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		srv.Close()
		t.Fatalf("dial: %v", err)
	}
	client := NewWebSocketClient(context.Background(), conn)
	cleanup := func() {
		_ = client.Close()
		srv.Close()
	}
	return client, cleanup
}

func TestClientStreamReadUnblocksOnContextCancel(t *testing.T) {
	body := newBlockingStreamBody()
	client, cleanup := startStreamTest(t, &testStreamHandler{body: body})
	defer cleanup()
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := client.OpenStream(ctx, MethodPackStream, PackStatusParams{ID: "job"})
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	select {
	case <-body.readStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("server never started reading stream body")
	}
	cancel()
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 16)
		_, err := stream.Read(buf)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Read error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Read did not unblock after context cancellation")
	}
	select {
	case <-body.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("server stream body was not closed after client cancellation")
	}
}

type bytesStreamHandler struct {
	data []byte
}

func (h *bytesStreamHandler) Unary(context.Context, string, json.RawMessage) (any, error) {
	return nil, errors.New("unary not used")
}

func (h *bytesStreamHandler) Stream(ctx context.Context, method string, params json.RawMessage) (any, io.ReadCloser, error) {
	data := h.data
	var p struct {
		Offset int64 `json:"offset"`
		Length int64 `json:"length"`
	}
	if len(params) > 0 && json.Unmarshal(params, &p) == nil && p.Length > 0 {
		end := p.Offset + p.Length
		if end > int64(len(data)) {
			end = int64(len(data))
		}
		data = data[p.Offset:end]
	}
	return map[string]any{"ok": true}, io.NopCloser(strings.NewReader(string(data))), nil
}

func TestServerStreamCreditsAccumulateWithoutLoss(t *testing.T) {
	st := &serverStream{ctx: context.Background(), notify: make(chan struct{}, 1), window: 0}
	const updates = 1000
	const credit = int64(7)
	for i := 0; i < updates; i++ {
		st.addCredit(credit)
	}
	got, err := st.waitCredit(context.Background(), updates*credit)
	if err != nil {
		t.Fatalf("waitCredit: %v", err)
	}
	if got != updates*credit {
		t.Fatalf("granted = %d, want %d", got, updates*credit)
	}
	if st.window != 0 {
		t.Fatalf("window = %d, want 0", st.window)
	}
}

func TestClientStreamLargeTransferWithSmallReads(t *testing.T) {
	data := make([]byte, 3*initialWindow+12345)
	for i := range data {
		data[i] = byte(i*31 + i>>8)
	}
	client, cleanup := startStreamTest(t, &bytesStreamHandler{data: data})
	defer cleanup()
	stream, err := client.OpenStream(context.Background(), MethodOpen, OpenParams{})
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	defer stream.Close()
	readDone := make(chan error, 1)
	got := make([]byte, 0, len(data))
	go func() {
		buf := make([]byte, 1000) // deliberately small, non-aligned reads
		for {
			n, err := stream.Read(buf)
			got = append(got, buf[:n]...)
			if err == io.EOF {
				readDone <- nil
				return
			}
			if err != nil {
				readDone <- err
				return
			}
		}
	}()
	select {
	case err := <-readDone:
		if err != nil {
			t.Fatalf("stream read failed: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("large stream transfer stalled (window credits lost?)")
	}
	if len(got) != len(data) {
		t.Fatalf("received %d bytes, want %d", len(got), len(data))
	}
	for i := range data {
		if got[i] != data[i] {
			t.Fatalf("byte %d = %d, want %d", i, got[i], data[i])
		}
	}
}

func TestOpenStreamCancellationClosesPendingServerBody(t *testing.T) {
	body := newBlockingStreamBody()
	handler := &testStreamHandler{
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
		body:    body,
	}
	client, cleanup := startStreamTest(t, handler)
	defer cleanup()
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, err := client.OpenStream(ctx, MethodPackStream, PackStatusParams{ID: "job"})
		errCh <- err
	}()
	select {
	case <-handler.started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler Stream was not invoked")
	}
	cancel()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("OpenStream error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OpenStream did not stop after cancellation")
	}
	close(handler.release)
	select {
	case <-body.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("pending server stream body was not closed after cancellation")
	}
	if body.isClosed() != true {
		t.Fatal("body should be closed")
	}
}
