package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func validEnv(t *testing.T) map[string]string {
	return map[string]string{
		"MAYFLY_CONFIG":  writeConfig(t, "scaleSets:\n  - name: map\n    template:\n      image: runner:latest\n"),
		"GITHUB_URL":     "https://github.com/my-org",
		"GITHUB_TOKEN":   "placeholder",
		"MAP_URL":        "https://map.example.com",
		"MAP_TOKEN":      "placeholder",
		"MAP_PROJECT_ID": "p1",
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(env(validEnv(t)))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.ScaleSets) != 1 {
		t.Fatalf("ScaleSets = %+v", cfg.ScaleSets)
	}
	set := cfg.ScaleSets[0]
	if set.RunnerGroup != "default" || set.MinRunners != 0 || set.MaxRunners != 10 || set.TimeoutMinutes != 360 {
		t.Errorf("defaults = %+v", set)
	}
	if set.Template["image"] != "runner:latest" {
		t.Errorf("Template = %v", set.Template)
	}
}

func TestExampleConfigLoads(t *testing.T) {
	values := validEnv(t)
	values["MAYFLY_CONFIG"] = "config.example.yaml"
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

func TestLoadConfigReportsBadScaleSets(t *testing.T) {
	for content, want := range map[string]string{
		"image: [unclosed":                    "did not find expected",
		"scalesets: []":                       "field scalesets not found",
		"scaleSets: []":                       "scaleSets is empty",
		"# nothing here\n":                    "scaleSets is empty",
		"scaleSets: [{name: a}]":              "scaleSets[0]: template is required",
		"scaleSets: [{template: {image: x}}]": "scaleSets[0]: name is required",
		"scaleSets: [{name: a, minRunners: 3, maxRunners: 2, template: {image: x}}]":    "minRunners must be at least 0",
		"scaleSets: [{name: a, template: {image: x}}, {name: a, template: {image: x}}]": `scaleSets[1]: name "a" is used twice`,
	} {
		values := validEnv(t)
		values["MAYFLY_CONFIG"] = writeConfig(t, content)
		if _, err := loadConfig(env(values)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", content, err, want)
		}
	}
}

func TestLoadConfigAcceptsGitHubApp(t *testing.T) {
	values := validEnv(t)
	delete(values, "GITHUB_TOKEN")
	values["GITHUB_APP_CLIENT_ID"] = "Iv1.abc"
	values["GITHUB_APP_INSTALLATION_ID"] = "42"
	values["GITHUB_APP_PRIVATE_KEY"] = "pem"
	cfg, err := loadConfig(env(values))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GitHubApp.InstallationID != 42 {
		t.Errorf("InstallationID = %d", cfg.GitHubApp.InstallationID)
	}
}

func TestLoadConfigReportsEveryProblem(t *testing.T) {
	_, err := loadConfig(env(map[string]string{
		"MAYFLY_CONFIG":              filepath.Join(t.TempDir(), "missing.yaml"),
		"GITHUB_APP_INSTALLATION_ID": "two",
	}))
	if err == nil {
		t.Fatal("want an error")
	}
	for _, want := range []string{
		"GITHUB_URL is required",
		"MAP_URL is required",
		"MAP_TOKEN is required",
		"MAP_PROJECT_ID is required",
		"set GITHUB_TOKEN",
		`GITHUB_APP_INSTALLATION_ID must be an integer, got "two"`,
		"missing.yaml",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}
