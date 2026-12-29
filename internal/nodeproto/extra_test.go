package nodeproto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

type rpcTestHandler struct {
	closedStreams int
}

func (h *rpcTestHandler) Unary(ctx context.Context, method string, params json.RawMessage) (any, error) {
	switch method {
	case "echo":
		var in map[string]any
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, Errorf(CodeInvalid, "bad params")
		}
		return in, nil
	case "coded":
		return nil, Errorf(CodeForbidden, "denied")
	case "plain":
		return nil, errors.New("boom")
	case "slow":
		<-ctx.Done()
		return nil, ctx.Err()
	default:
		return nil, Errorf(CodeNotFound, "unknown method")
	}
}

func (h *rpcTestHandler) Stream(ctx context.Context, method string, params json.RawMessage) (any, io.ReadCloser, error) {
	switch method {
	case MethodPackDownload:
		return map[string]any{"size": 5}, io.NopCloser(strings.NewReader("hello")), nil
	case MethodOpen:
		return nil, nil, Errorf(CodeNotFound, "missing")
	case MethodPackStream:
		return map[string]any{"empty": true}, io.NopCloser(bytes.NewReader(nil)), nil
	default:
		return nil, nil, Errorf(CodeInvalid, "bad stream")
	}
}

func TestClientCallAndStreamSuccessPaths(t *testing.T) {
	client, cleanup := startStreamTest(t, &rpcTestHandler{})
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var out map[string]any
	if err := client.Call(ctx, "echo", map[string]any{"x": 1}, &out); err != nil {
		t.Fatalf("Call echo: %v", err)
	}
	if out["x"] != float64(1) {
		t.Fatalf("out = %#v", out)
	}
	var ignored any
	if err := client.Call(ctx, "echo", map[string]any{"y": "z"}, &ignored); err != nil {
		t.Fatalf("Call echo 2: %v", err)
	}
	if err := client.Call(ctx, "coded", nil, nil); CodeOf(err) != CodeForbidden {
		t.Fatalf("coded error = %v code=%q", err, CodeOf(err))
	}
	if err := client.Call(ctx, "plain", nil, nil); CodeOf(err) != CodeInternal || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("plain error = %v code=%q", err, CodeOf(err))
	}
	if err := client.Call(ctx, "unknown", nil, nil); CodeOf(err) != CodeNotFound {
		t.Fatalf("unknown error = %v code=%q", err, CodeOf(err))
	}
	if err := client.Call(ctx, "echo", func() {}, nil); CodeOf(err) != CodeInvalid {
		t.Fatalf("marshal error = %v code=%q", err, CodeOf(err))
	}

	stream, err := client.OpenStream(ctx, MethodPackDownload, PackStatusParams{ID: "job"})
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	var meta map[string]any
	if err := stream.Meta(&meta); err != nil || meta["size"] != float64(5) {
		t.Fatalf("stream meta = %#v err=%v", meta, err)
	}
	data, err := io.ReadAll(stream)
	if err != nil || string(data) != "hello" {
		t.Fatalf("stream body = %q err=%v", data, err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("stream close: %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("stream double close: %v", err)
	}

	empty, err := client.OpenStream(ctx, MethodPackStream, nil)
	if err != nil {
		t.Fatalf("OpenStream empty: %v", err)
	}
	buf := make([]byte, 4)
	if n, err := empty.Read(buf); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("empty stream read = %d, %v", n, err)
	}
	_ = empty.Close()

	if _, err := client.OpenStream(ctx, MethodOpen, nil); CodeOf(err) != CodeNotFound {
		t.Fatalf("stream head error = %v code=%q", err, CodeOf(err))
	}
	if _, err := client.OpenStream(ctx, MethodPackStream, func() {}); CodeOf(err) != CodeInvalid {
		t.Fatalf("stream marshal error = %v code=%q", err, CodeOf(err))
	}
}

func TestClientClosedAndTimeoutErrors(t *testing.T) {
	client, cleanup := startStreamTest(t, &rpcTestHandler{})
	defer cleanup()
	_ = client.Close()
	select {
	case <-client.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("client Done not closed")
	}
	var out any
	if err := client.Call(context.Background(), "echo", map[string]any{}, &out); CodeOf(err) != CodeUnavailable {
		t.Fatalf("call after close = %v code=%q", err, CodeOf(err))
	}
	if _, err := client.OpenStream(context.Background(), MethodPackDownload, nil); CodeOf(err) != CodeUnavailable {
		t.Fatalf("open after close = %v code=%q", err, CodeOf(err))
	}

	client2, cleanup2 := startStreamTest(t, &rpcTestHandler{})
	defer cleanup2()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := client2.Call(ctx, "slow", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("slow call error = %v", err)
	}
}

func TestRPCErrorHelpersAndFrameParsing(t *testing.T) {
	var nilErr *RPCError
	if nilErr.Error() != "" {
		t.Fatalf("nil RPCError error = %q", nilErr.Error())
	}
	if (&RPCError{Code: CodeNotFound}).Error() != CodeNotFound {
		t.Fatalf("code-only RPCError error failed")
	}
	if (&RPCError{Code: CodeInvalid, Message: "msg"}).Error() != "msg" {
		t.Fatalf("message RPCError error failed")
	}
	if CodeOf(Errorf(CodeConflict, "x")) != CodeConflict {
		t.Fatalf("CodeOf RPCError failed")
	}
	if CodeOf(errors.New("plain")) != "" {
		t.Fatalf("CodeOf plain error should be empty")
	}
	if _, _, _, ok := parseFrame([]byte{1, 2}); ok {
		t.Fatalf("short frame accepted")
	}
	frame := encodeFrame(kindRequest, 7, []byte("abc"))
	kind, id, payload, ok := parseFrame(frame)
	if !ok || kind != kindRequest || id != 7 || string(payload) != "abc" {
		t.Fatalf("frame roundtrip = %v %v %q %v", kind, id, payload, ok)
	}
	if raw, err := marshalPayload(nil); err != nil || raw != nil {
		t.Fatalf("marshalPayload nil = %v %v", raw, err)
	}
	if raw, err := marshalPayload(func() {}); err == nil || raw != nil {
		t.Fatalf("marshalPayload func should fail")
	}
	if got := rpcErrorFrom(errors.New("boom")); got.Code != CodeInternal || got.Message != "boom" {
		t.Fatalf("rpcErrorFrom plain = %+v", got)
	}
	if got := rpcErrorFrom(Errorf(CodeForbidden, "no")); got.Code != CodeForbidden {
		t.Fatalf("rpcErrorFrom coded = %+v", got)
	}
	if rpcErrorFrom(nil) != nil {
		t.Fatalf("rpcErrorFrom nil should be nil")
	}
}
