package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"strings"

	"github.com/jakolehm/mayfly/sandbox"
)

const (
	scaleSetLabel = "mayfly.scale-set"
	// scaleSetKeyLabel finds the runners of a scale set. A scale set ID is
	// unique only in one GitHub tenant, so the key also holds a hash of the
	// GitHub URL. Scale sets of the same name in other repositories, orgs or
	// mayfly instances are kept apart.
	scaleSetKeyLabel = "mayfly.scale-set-key"
	runnerLabel      = "mayfly.runner"
)

func scaleSetKey(githubURL string, id int) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimRight(githubURL, "/"))))
	return fmt.Sprintf("%d-%x", id, sum[:6])
}

// sandboxRunners runs each runner in its own platform sandbox, made from a template.
type sandboxRunners struct {
	client         *sandbox.Client
	template       map[string]any
	timeoutMinutes int
	scaleSet       string
	scaleSetKey    string
}

func (r sandboxRunners) Start(ctx context.Context, name, jitConfig string) (string, error) {
	spec := maps.Clone(r.template)
	spec["name"] = name
	spec["env"] = withEntries(r.template["env"], map[string]any{"ACTIONS_RUNNER_INPUT_JITCONFIG": jitConfig})
	spec["labels"] = withEntries(r.template["labels"], map[string]any{
		scaleSetLabel:    r.scaleSet,
		scaleSetKeyLabel: r.scaleSetKey,
		runnerLabel:      name,
	})
	// A finished command is not a stop, so autoDeleteMinutes alone never fires.
	// autoStopMinutes (idle since creation) stops a runner that mayfly never
	// removes, and autoDeleteMinutes 0 then deletes it at once.
	spec["autoStopMinutes"] = r.timeoutMinutes
	spec["autoDeleteMinutes"] = 0

	created, err := r.client.Create(ctx, spec)
	return created.ID, err
}

func (r sandboxRunners) Remove(ctx context.Context, id string) error {
	return r.client.Delete(ctx, id)
}

func (r sandboxRunners) List(ctx context.Context) ([]Runner, error) {
	sandboxes, err := r.client.List(ctx)
	if err != nil {
		return nil, err
	}

	var runners []Runner
	for _, sb := range sandboxes {
		if sb.Labels[scaleSetKeyLabel] != r.scaleSetKey || sb.State == "destroying" {
			continue
		}
		runners = append(runners, Runner{Name: sb.Labels[runnerLabel], ID: sb.ID, Finished: sb.Finished()})
	}
	return runners, nil
}

// withEntries returns a copy of the template map with the entries added.
func withEntries(template any, entries map[string]any) map[string]any {
	merged, _ := template.(map[string]any)
	merged = maps.Clone(merged)
	if merged == nil {
		merged = map[string]any{}
	}
	maps.Copy(merged, entries)
	return merged
}
