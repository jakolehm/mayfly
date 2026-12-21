package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func validEnv(t *testing.T) map[string]string {
	t.Helper()
	template := filepath.Join(t.TempDir(), "runner.yaml")
	if err := os.WriteFile(template, []byte("image: runner:latest\nenv:\n  A: b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		"MAYFLY_RUNNER_TEMPLATE": template,
		"GITHUB_URL":             "https://github.com/my-org",
		"GITHUB_TOKEN":           "placeholder",
		"MAYFLY_SCALE_SET_NAME":  "map",
		"MAP_URL":                "https://map.example.com",
		"MAP_TOKEN":              "placeholder",
		"MAP_PROJECT_ID":         "p1",
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(env(validEnv(t)))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RunnerGroup != "default" || cfg.MinRunners != 0 || cfg.MaxRunners != 10 || cfg.RunnerTimeoutMinutes != 360 {
		t.Errorf("defaults = %q %d %d %d", cfg.RunnerGroup, cfg.MinRunners, cfg.MaxRunners, cfg.RunnerTimeoutMinutes)
	}
	want := map[string]any{"image": "runner:latest", "env": map[string]any{"A": "b"}}
	if !reflect.DeepEqual(cfg.RunnerTemplate, want) {
		t.Errorf("RunnerTemplate = %v, want %v", cfg.RunnerTemplate, want)
	}
}

func TestLoadConfigReportsBadTemplate(t *testing.T) {
	for name, content := range map[string]string{
		"invalid":       "image: [unclosed",
		"only comments": "# nothing here\n",
	} {
		values := validEnv(t)
		if err := os.WriteFile(values["MAYFLY_RUNNER_TEMPLATE"], []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadConfig(env(values)); err == nil || !strings.Contains(err.Error(), "MAYFLY_RUNNER_TEMPLATE") {
			t.Errorf("%s: err = %v", name, err)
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
		"MAYFLY_MIN_RUNNERS": "5",
		"MAYFLY_MAX_RUNNERS": "two",
	}))
	if err == nil {
		t.Fatal("want an error")
	}
	for _, want := range []string{
		"GITHUB_URL is required",
		"MAYFLY_SCALE_SET_NAME is required",
		"MAP_URL is required",
		"MAP_TOKEN is required",
		"MAP_PROJECT_ID is required",
		"MAYFLY_RUNNER_TEMPLATE is required",
		"set GITHUB_TOKEN",
		`MAYFLY_MAX_RUNNERS must be an integer, got "two"`,
		"MAYFLY_MIN_RUNNERS must be at least 0",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
}
