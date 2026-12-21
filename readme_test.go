package main

import (
	"os"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestReadmeExampleConfigLoads(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, spec, found := strings.Cut(string(readme), "```yaml\nname: mayfly\n")
	spec, _, closed := strings.Cut(spec, "\n```")
	if !found || !closed {
		t.Fatal("README has no mayfly sandbox spec")
	}
	var sandbox struct {
		Files []struct {
			Content string `yaml:"content"`
		} `yaml:"files"`
	}
	if err := yaml.Unmarshal([]byte(spec), &sandbox); err != nil {
		t.Fatalf("README sandbox spec: %v", err)
	}
	if len(sandbox.Files) != 1 {
		t.Fatalf("README sandbox spec has %d files, want the config only", len(sandbox.Files))
	}

	values := validEnv(t)
	values["MAYFLY_CONFIG"] = writeConfig(t, sandbox.Files[0].Content)
	cfg, err := loadConfig(env(values))
	if err != nil {
		t.Fatal(err)
	}
	small := cfg.ScaleSets[0]
	if small.Name != "map-2-cores" || small.Template["cpu"] != "2" || small.Template["image"] == nil {
		t.Errorf("first scale set = %+v, want map-2-cores with the shared runner merged in", small)
	}
	if _, ok := small.Template["<<"]; ok {
		t.Error("merge key left in the template")
	}
}
