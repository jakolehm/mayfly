package sandbox

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCreateSendsSpecWithToken(t *testing.T) {
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/projects/p1/sandboxes" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if auth := r.Header.Get("Authorization"); auth != "Bearer secret" {
			t.Errorf("Authorization = %q", auth)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Error(err)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"s1","state":"creating"}`))
	}))
	defer server.Close()

	created, err := NewClient(server.URL+"/", "p1", "secret").Create(context.Background(), map[string]any{"name": "runner-1", "autoDeleteMinutes": 0})
	if err != nil {
		t.Fatal(err)
	}
	if created.ID != "s1" {
		t.Errorf("ID = %q", created.ID)
	}
	if got["name"] != "runner-1" || got["autoDeleteMinutes"] != float64(0) {
		t.Errorf("sent %v", got)
	}
}

func TestListReturnsSandboxes(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"sandboxes":[{"id":"s1","state":"started","labels":{"a":"b"}}]}`))
	}))
	defer server.Close()

	list, err := NewClient(server.URL, "p1", "secret").List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != "s1" || list[0].Labels["a"] != "b" {
		t.Errorf("list = %+v", list)
	}
}

func TestDeleteIgnoresMissingSandbox(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer server.Close()

	if err := NewClient(server.URL, "p1", "secret").Delete(context.Background(), "gone"); err != nil {
		t.Errorf("Delete = %v, want nil", err)
	}
}

func TestErrorIncludesStatusAndDetail(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"detail":"cpu over ceiling"}`, http.StatusBadRequest)
	}))
	defer server.Close()

	_, err := NewClient(server.URL, "p1", "secret").Create(context.Background(), map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "400") || !strings.Contains(err.Error(), "cpu over ceiling") {
		t.Errorf("err = %v", err)
	}
}

func TestFinished(t *testing.T) {
	for state, want := range map[string]bool{
		"creating": false, "starting": false, "started": false, "destroying": false,
		"completed": true, "error": true, "stopped": true,
	} {
		if got := (Sandbox{State: state}).Finished(); got != want {
			t.Errorf("Finished(%s) = %v, want %v", state, got, want)
		}
	}
}
