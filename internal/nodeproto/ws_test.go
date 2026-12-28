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
