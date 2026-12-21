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
		scaleSetKey:    "7-abc",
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
		"labels":            map[string]any{scaleSetLabel: "map", scaleSetKeyLabel: "7-abc", runnerLabel: "mayfly-1"},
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

func TestListReturnsOnlyRunnersOfThisScaleSet(t *testing.T) {
	mine := scaleSetKey("https://github.com/my-org", 7)
	sameIDOtherOrg := scaleSetKey("https://github.com/other-org", 7)
	body, err := json.Marshal(map[string]any{"sandboxes": []map[string]any{
		{"id": "mine", "state": "started", "labels": map[string]string{scaleSetKeyLabel: mine, runnerLabel: "mayfly-1"}},
		{"id": "done", "state": "completed", "labels": map[string]string{scaleSetKeyLabel: mine, runnerLabel: "mayfly-2"}},
		{"id": "going", "state": "destroying", "labels": map[string]string{scaleSetKeyLabel: mine, runnerLabel: "mayfly-3"}},
		{"id": "same-id-other-org", "state": "started", "labels": map[string]string{scaleSetKeyLabel: sameIDOtherOrg}},
		{"id": "not-a-runner", "state": "started", "labels": map[string]string{}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	defer server.Close()

	runners := sandboxRunners{client: sandbox.NewClient(server.URL, "p1", "token"), scaleSetKey: mine}
	got, err := runners.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Runner{{Name: "mayfly-1", ID: "mine"}, {Name: "mayfly-2", ID: "done", Finished: true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("List = %+v, want %+v", got, want)
	}
}

func TestScaleSetKeyIgnoresTrailingSlashAndCase(t *testing.T) {
	if scaleSetKey("https://github.com/My-Org/", 7) != scaleSetKey("https://github.com/my-org", 7) {
		t.Error("the same GitHub URL gave two keys")
	}
}
