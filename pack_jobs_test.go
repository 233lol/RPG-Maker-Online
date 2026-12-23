package main

import "testing"

func TestCleanupExpiredPackJobs(t *testing.T) {
	env := newTestEnv(t)
	ts := now()
	env.app.packJobs[1] = &packJob{p: PackJob{GameID: 1, Status: "done", StartedAt: ts - 7200, FinishedAt: ts - 7000}}
	env.app.packJobs[2] = &packJob{p: PackJob{GameID: 2, Status: "failed", StartedAt: ts - 300, FinishedAt: ts - 300}}
	env.app.packJobs[3] = &packJob{p: PackJob{GameID: 3, Status: "done", StartedAt: ts - 4000}} // missing FinishedAt falls back to StartedAt
	env.app.packJobs[4] = &packJob{p: PackJob{GameID: 4, Status: "running", StartedAt: ts - 7200}}
	env.app.cleanupExpiredPackJobs()
	for _, id := range []int64{1, 3} {
		if _, ok := env.app.packJobs[id]; ok {
			t.Fatalf("expired pack job %d should have been removed", id)
		}
	}
	for _, id := range []int64{2, 4} {
		if _, ok := env.app.packJobs[id]; !ok {
			t.Fatalf("pack job %d should be kept", id)
		}
	}
	if _, ok := env.app.getPackJob(2); !ok {
		t.Fatal("recent job should remain queryable")
	}
}
