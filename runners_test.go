package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/jakolehm/mayfly/sandbox"
)

func TestStartAddsRunnerFieldsToTemplate(t *testing.T) {
	var sent map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&sent); err != nil {
			t.Error(err)
			return
		}
		_, _ = w.Write([]byte(`{"id":"s1"}`))
	}))
	defer server.Close()

	template := map[string]any{"image": "runner:latest", "env": map[string]any{"A": "b"}}
	runners := sandboxRunners{
		client:         sandbox.NewClient(server.URL, "p1", "token"),
		template:       template,
		timeoutMinutes: 30,
		scaleSet:       "map",
	}

	id, err := runners.Start(context.Background(), "mayfly-1", "jit")
	if err != nil {
		t.Fatal(err)
	}
	if id != "s1" {
		t.Errorf("id = %q", id)
	}
	want := map[string]any{
		"name":              "mayfly-1",
		"image":             "runner:latest",
		"env":               map[string]any{"A": "b", "ACTIONS_RUNNER_INPUT_JITCONFIG": "jit"},
		"labels":            map[string]any{scaleSetLabel: "map", runnerLabel: "mayfly-1"},
		"autoStopMinutes":   float64(30),
		"autoDeleteMinutes": float64(0),
	}
	if !reflect.DeepEqual(sent, want) {
		t.Errorf("sent %v\nwant %v", sent, want)
	}
	if len(template["env"].(map[string]any)) != 1 || len(template) != 2 {
		t.Errorf("template changed: %v", template)
	}
}
