package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"rpgmaker-online/internal/nodeproto"

	"github.com/coder/websocket"
)

type nodeBenchEnv struct {
	client nodeClient
	root   string
}

func newNodeBenchEnv(b *testing.B, mode string) *nodeBenchEnv {
	b.Helper()
	dir := b.TempDir()
	small := make([]byte, 4<<10)
	for i := range small {
		small[i] = byte(i)
	}
	large := make([]byte, 8<<20)
	for i := range large {
		large[i] = byte(i*17 + i>>9)
	}
	if err := os.WriteFile(filepath.Join(dir, "small.bin"), small, 0o644); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "large.bin"), large, 0o644); err != nil {
		b.Fatal(err)
	}
	cacheDir := filepath.Join(dir, "cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		b.Fatal(err)
	}
	agent := newNodeAgent(nodeAgentConfig{
		NodeID: "bench-node", Token: "secret-token",
		Roots:    map[string]string{"games": dir},
		CacheDir: cacheDir, CacheMaxMB: 64, CacheTTLHours: 24,
	})
	var client nodeClient
	if mode == "forward" {
		srv := httptest.NewServer(agent.httpHandler())
		b.Cleanup(srv.Close)
		fc, err := newHTTPNodeClient(srv.URL, "secret-token", "", false)
		if err != nil {
			b.Fatal(err)
		}
		client = fc
	} else {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true, CompressionMode: websocket.CompressionDisabled})
			if err != nil {
				return
			}
			_ = nodeproto.ServeWebSocket(r.Context(), conn, agent)
		}))
		b.Cleanup(srv.Close)
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{CompressionMode: websocket.CompressionDisabled})
		cancel()
		if err != nil {
			b.Fatalf("dial: %v", err)
		}
		wc := nodeproto.NewWebSocketClient(context.Background(), conn)
		b.Cleanup(func() { _ = wc.Close() })
		client = &wsNodeClient{c: wc}
	}
	return &nodeBenchEnv{client: client, root: "games"}
}

func benchNodeReadFile(b *testing.B, mode, rel string, wantBytes int64) {
	b.Helper()
	env := newNodeBenchEnv(b, mode)
	ctx := context.Background()
	b.SetBytes(wantBytes)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		data, err := env.client.ReadFile(ctx, env.root, rel, 0)
		if err != nil {
			b.Fatalf("ReadFile: %v", err)
		}
		if int64(len(data)) != wantBytes {
			b.Fatalf("read %d bytes, want %d", len(data), wantBytes)
		}
	}
}

func benchNodeRange(b *testing.B, mode string) {
	b.Helper()
	env := newNodeBenchEnv(b, mode)
	ctx := context.Background()
	const (
		offset = int64(1 << 20)
		length = int64(256 << 10)
	)
	b.SetBytes(length)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rc, _, err := env.client.Open(ctx, env.root, "large.bin", offset, length)
		if err != nil {
			b.Fatalf("Open: %v", err)
		}
		n, err := io.Copy(io.Discard, rc)
		_ = rc.Close()
		if err != nil {
			b.Fatalf("Copy: %v", err)
		}
		if n != length {
			b.Fatalf("read %d bytes, want %d", n, length)
		}
	}
}

func BenchmarkRemoteNodeForwardReadSmall(b *testing.B) {
	benchNodeReadFile(b, "forward", "small.bin", 4<<10)
}

func BenchmarkRemoteNodeForwardReadLarge(b *testing.B) {
	benchNodeReadFile(b, "forward", "large.bin", 8<<20)
}

func BenchmarkRemoteNodeForwardRange(b *testing.B) {
	benchNodeRange(b, "forward")
}

func BenchmarkRemoteNodeReverseReadSmall(b *testing.B) {
	benchNodeReadFile(b, "reverse", "small.bin", 4<<10)
}

func BenchmarkRemoteNodeReverseReadLarge(b *testing.B) {
	benchNodeReadFile(b, "reverse", "large.bin", 8<<20)
}

func BenchmarkRemoteNodeReverseRange(b *testing.B) {
	benchNodeRange(b, "reverse")
}
