package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/cyancity/easy-unlocker/internal/boxpayload"
)

func TestQRPairPollAndCancelDoNotRace(t *testing.T) {
	isolateConfig(t)
	var mu sync.Mutex
	var envelope string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		env := envelope
		mu.Unlock()
		if env == "" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"envelope": env})
	}))
	defer srv.Close()

	for round := 0; round < 10; round++ {
		app := &App{emit: func(string) {}}
		if _, err := app.StartQRPair(srv.URL); err != nil {
			t.Fatal(err)
		}
		app.mu.Lock()
		pub, _ := boxpayload.ParsePublic(app.qrSession.key.PublicBase64())
		session := app.qrSession.session
		app.mu.Unlock()
		grant, _ := json.Marshal(map[string]string{"device_token": fbRequesterToken, "role": "requester", "name": "ws"})
		env, err := boxpayload.Seal(pub, session, grant)
		if err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		envelope = env
		mu.Unlock()

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = app.PollQRPair()
		}()
		go func() {
			defer wg.Done()
			app.CancelQRPair()
		}()
		wg.Wait()
	}
}
