package main

import (
	"bytes"
	"testing"
)

func benchmarkStoreSetup(b *testing.B) (*Store, User, Game) {
	b.Helper()
	st, err := OpenStore(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { st.Close() })
	u, err := st.CreateUser("bench", "hash", "user")
	if err != nil {
		b.Fatal(err)
	}
	g, err := st.CreateGame(Game{Key: "benchgame", Name: "Bench Game", Engine: "mv", RootPath: "/tmp/bench-game", WebRoot: "/tmp/bench-game/www", Enabled: true})
	if err != nil {
		b.Fatal(err)
	}
	return st, u, g
}

func BenchmarkStoreGameLookup(b *testing.B) {
	st, _, g := benchmarkStoreSetup(b)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := st.GetGameByKey(g.Key); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkStoreSaveList(b *testing.B) {
	st, u, g := benchmarkStoreSetup(b)
	payload := bytes.Repeat([]byte("save-data-"), 1024)
	for i := 0; i < 8; i++ {
		name := "file" + string(rune('a'+i)) + ".rpgsave"
		if _, err := st.ManagerPutSave(u.ID, g.ID, name, payload, sha256bytes(payload), "game", 3); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := st.ListSaveMetas(u.ID, g.ID); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkStoreGameListCards(b *testing.B) {
	st, u, g := benchmarkStoreSetup(b)
	if _, err := st.ToggleFavorite(u.ID, g.ID); err != nil {
		b.Fatal(err)
	}
	payload := bytes.Repeat([]byte("list-card-save-"), 64)
	if _, err := st.ManagerPutSave(u.ID, g.ID, "slot1.rpgsave", payload, sha256bytes(payload), "game", 3); err != nil {
		b.Fatal(err)
	}
	if err := st.UpsertGameReview(u.ID, g.ID, 4, "bench"); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cards, err := st.ListGameCards(u.ID, false)
		if err != nil || len(cards) != 1 || !cards[0].Favorite || cards[0].SaveCount != 1 || cards[0].RatingCount != 1 {
			b.Fatalf("ListGameCards = %+v err=%v", cards, err)
		}
	}
}

func BenchmarkStoreSaveWrite(b *testing.B) {
	st, u, g := benchmarkStoreSetup(b)
	payloads := [][]byte{bytes.Repeat([]byte("save-a-"), 1024), bytes.Repeat([]byte("save-b-"), 1024)}
	version := int64(0)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		data := payloads[i%len(payloads)]
		meta, err := st.PutSaveFile(u.ID, g.ID, "bench.rpgsave", data, sha256bytes(data), version, "game", 3)
		if err != nil {
			b.Fatal(err)
		}
		version = meta.Version
	}
}

// BenchmarkStoreConcurrentReadWrite measures contention between a single save
// writer and concurrent readers on the current SQLite connection setup.
func BenchmarkStoreConcurrentReadWrite(b *testing.B) {
	st, u, g := benchmarkStoreSetup(b)
	payload := bytes.Repeat([]byte("concurrent-save-"), 1024)
	meta, err := st.PutSaveFile(u.ID, g.ID, "bench.rpgsave", payload, sha256bytes(payload), 0, "game", 3)
	if err != nil {
		b.Fatal(err)
	}
	done := make(chan struct{})
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		version := meta.Version
		data := append([]byte(nil), payload...)
		for {
			select {
			case <-done:
				return
			default:
			}
			// Flip the first byte so the blob hash changes.
			data[0]++
			if _, err := st.PutSaveFile(u.ID, g.ID, "bench.rpgsave", data, sha256bytes(data), version, "game", 3); err == nil {
				version++
			} else {
				cur, _, _ := st.CurrentSaveVersion(u.ID, g.ID, "bench.rpgsave")
				if cur > 0 {
					version = cur
				}
			}
		}
	}()
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := st.GetSaveFileByName(u.ID, g.ID, "bench.rpgsave"); err != nil {
				b.Error(err)
				return
			}
		}
	})
	b.StopTimer()
	close(done)
	<-writerDone
}
