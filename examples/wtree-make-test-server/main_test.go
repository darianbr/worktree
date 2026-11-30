package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		port    int
		appName string
		wantErr bool
	}{
		{name: "ok", port: 3001, appName: "example", wantErr: false},
		{name: "zero port", port: 0, appName: "example", wantErr: true},
		{name: "high port", port: 65536, appName: "example", wantErr: true},
		{name: "empty name", port: 3001, appName: "", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validate(tt.port, tt.appName)
			if tt.wantErr && err == nil {
				t.Fatal("expected error")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestHandlerReturnsJSON(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://example.local/health", nil)
	req.Host = "example.wtree.dev"
	rr := httptest.NewRecorder()

	newHandler("example").ServeHTTP(rr, req)

	if got := rr.Code; got != http.StatusOK {
		t.Fatalf("status=%d, want %d", got, http.StatusOK)
	}

	var payload struct {
		Instance string `json:"instance"`
		Host     string `json:"host"`
		Path     string `json:"path"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if payload.Instance != "example" {
		t.Fatalf("instance=%q, want %q", payload.Instance, "example")
	}
	if payload.Host != "example.wtree.dev" {
		t.Fatalf("host=%q, want %q", payload.Host, "example.wtree.dev")
	}
	if payload.Path != "/health" {
		t.Fatalf("path=%q, want %q", payload.Path, "/health")
	}
}