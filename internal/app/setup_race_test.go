package app

import (
	"net/http"
	"sync"
	"testing"
)

func TestSetupConcurrentRequestsCreateOnlyOneAdmin(t *testing.T) {
	env := newTestEnv(t)
	const attempts = 4
	headers := map[string]string{"Content-Type": "application/json", "Origin": "http://localhost"}
	bodies := make([][]byte, attempts)
	for i := range bodies {
		bodies[i] = jsonBody(t, map[string]string{
			"username": "admin" + string(rune('a'+i)),
			"password": "password123",
		})
	}

	start := make(chan struct{})
	statuses := make([]int, attempts)
	var wg sync.WaitGroup
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			res := env.request(http.MethodPost, "localhost", "/api/v1/setup", bodies[i], nil, headers)
			statuses[i] = res.StatusCode
			res.Body.Close()
		}(i)
	}
	close(start)
	wg.Wait()

	created, conflict := 0, 0
	for _, status := range statuses {
		switch status {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
			conflict++
		default:
			t.Fatalf("unexpected setup status %d (all=%v)", status, statuses)
		}
	}
	if created != 1 || conflict != attempts-1 {
		t.Fatalf("setup statuses = %v, want 1x201 and %dx409", statuses, attempts-1)
	}
	users, err := env.store.ListUsers()
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 || users[0].Role != "admin" {
		t.Fatalf("users after concurrent setup = %+v, want exactly one admin", users)
	}
}
