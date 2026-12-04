package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"sync"
	"time"
)

// The hooks mode receives the webhooks of the notification engine over
// HTTPS on :443 with the certificate the test generated (E2E_TLS_DIR, see
// tls_test.go) and keeps every request in memory. GET /received on the
// control port returns them. It answers 204 to every POST.

type hookRequest struct {
	ReceivedAt time.Time           `json:"received_at"`
	Method     string              `json:"method"`
	Path       string              `json:"path"`
	Header     map[string][]string `json:"header"`
	Body       string              `json:"body"`
}

func runHooks() {
	dir := envOr("E2E_TLS_DIR_IN_CONTAINER", "/e2e-tls")
	var (
		mu       sync.Mutex
		received []hookRequest
	)
	hooks := http.NewServeMux()
	hooks.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "read", http.StatusBadRequest)
			return
		}
		mu.Lock()
		received = append(received, hookRequest{ReceivedAt: time.Now().UTC(), Method: r.Method, Path: r.URL.Path, Header: r.Header, Body: string(body)})
		n := len(received)
		mu.Unlock()
		log.Printf("hooks: %s %s (%d bytes), %d received", r.Method, r.URL.Path, len(body), n)
		w.WriteHeader(http.StatusNoContent)
	})
	ctlMux := http.NewServeMux()
	ctlMux.HandleFunc("GET /received", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		out := received
		if out == nil {
			out = []hookRequest{}
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	go func() {
		log.Fatal((&http.Server{Addr: ctlAddr, Handler: ctlMux, ReadHeaderTimeout: 5 * time.Second}).ListenAndServe())
	}()
	log.Printf("hooks: https :443, control on %s", ctlAddr)
	srv := &http.Server{Addr: ":443", Handler: hooks, ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServeTLS(dir+"/hooks.pem", dir+"/hooks-key.pem"))
}
