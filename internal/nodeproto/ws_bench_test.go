package nodeproto

import (
	"context"
	"encoding/json"
	"io"
	"testing"
)

func BenchmarkWebSocketStream16MiB(b *testing.B) {
	data := make([]byte, 16<<20)
	for i := range data {
		data[i] = byte(i*31 + i>>8)
	}
	client, cleanup := startStreamTest(b, &bytesStreamHandler{data: data})
	defer cleanup()
	ctx := context.Background()
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		stream, err := client.OpenStream(ctx, MethodOpen, OpenParams{})
		if err != nil {
			b.Fatalf("OpenStream: %v", err)
		}
		n, err := io.Copy(io.Discard, stream)
		if err != nil {
			b.Fatalf("Copy: %v", err)
		}
		if n != int64(len(data)) {
			b.Fatalf("received %d bytes, want %d", n, len(data))
		}
		_ = stream.Close()
	}
}

type unaryBenchHandler struct{}

type unaryBenchResult struct {
	Entries []Entry `json:"entries"`
}

func (unaryBenchHandler) Unary(context.Context, string, json.RawMessage) (any, error) {
	return unaryBenchResult{Entries: []Entry{{Name: "a.js", Size: 123}, {Name: "b.js", Size: 456}}}, nil
}

func (unaryBenchHandler) Stream(context.Context, string, json.RawMessage) (any, io.ReadCloser, error) {
	return nil, nil, Errorf(CodeInvalid, "not a stream")
}

func BenchmarkWebSocketUnaryCall(b *testing.B) {
	client, cleanup := startStreamTest(b, unaryBenchHandler{})
	defer cleanup()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var out unaryBenchResult
		if err := client.Call(ctx, MethodList, ListParams{Root: "games", Path: "www/js"}, &out); err != nil {
			b.Fatalf("Call: %v", err)
		}
		if len(out.Entries) != 2 {
			b.Fatalf("entries = %d, want 2", len(out.Entries))
		}
	}
}
