package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/actions/scaleset"
	"go.yaml.in/yaml/v3"
)

type Config struct {
	GitHubURL    string
	GitHubToken  string
	GitHubApp    scaleset.GitHubAppAuth
	ScaleSetName string
	RunnerGroup  string
	MinRunners   int
	MaxRunners   int

	PlatformURL       string
	PlatformToken     string
	PlatformProjectID string

	RunnerTemplate       map[string]any
	RunnerTimeoutMinutes int
}

func loadConfig(getenv func(string) string) (Config, error) {
	env := envReader{getenv: getenv}
	cfg := Config{
		GitHubURL:   env.required("GITHUB_URL"),
		GitHubToken: getenv("GITHUB_TOKEN"),
		GitHubApp: scaleset.GitHubAppAuth{
			ClientID:       getenv("GITHUB_APP_CLIENT_ID"),
			InstallationID: int64(env.integer("GITHUB_APP_INSTALLATION_ID", 0)),
			PrivateKey:     getenv("GITHUB_APP_PRIVATE_KEY"),
		},
		ScaleSetName: env.required("MAYFLY_SCALE_SET_NAME"),
		RunnerGroup:  env.withDefault("MAYFLY_RUNNER_GROUP", scaleset.DefaultRunnerGroup),
		MinRunners:   env.integer("MAYFLY_MIN_RUNNERS", 0),
		MaxRunners:   env.integer("MAYFLY_MAX_RUNNERS", 10),

		PlatformURL:       env.required("MAP_URL"),
		PlatformToken:     env.required("MAP_TOKEN"),
		PlatformProjectID: env.required("MAP_PROJECT_ID"),

		RunnerTemplate:       env.yamlFile("MAYFLY_RUNNER_TEMPLATE"),
		RunnerTimeoutMinutes: env.integer("MAYFLY_RUNNER_TIMEOUT_MINUTES", 360),
	}

	if cfg.GitHubToken == "" && cfg.GitHubApp.Validate() != nil {
		env.fail("set GITHUB_TOKEN, or GITHUB_APP_CLIENT_ID, GITHUB_APP_INSTALLATION_ID and GITHUB_APP_PRIVATE_KEY")
	}
	if cfg.MinRunners < 0 || cfg.MaxRunners < cfg.MinRunners {
		env.fail("MAYFLY_MIN_RUNNERS must be at least 0 and at most MAYFLY_MAX_RUNNERS")
	}
	if cfg.RunnerTimeoutMinutes < 1 {
		env.fail("MAYFLY_RUNNER_TIMEOUT_MINUTES must be at least 1")
	}
	return cfg, errors.Join(env.errs...)
}

func (c Config) scalesetClient(info scaleset.SystemInfo) (*scaleset.Client, error) {
	if c.GitHubToken != "" {
		return scaleset.NewClientWithPersonalAccessToken(scaleset.NewClientWithPersonalAccessTokenConfig{
			GitHubConfigURL:     c.GitHubURL,
			PersonalAccessToken: c.GitHubToken,
			SystemInfo:          info,
		})
	}
	return scaleset.NewClientWithGitHubApp(scaleset.ClientWithGitHubAppConfig{
		GitHubConfigURL: c.GitHubURL,
		GitHubAppAuth:   c.GitHubApp,
		SystemInfo:      info,
	})
}

type envReader struct {
	getenv func(string) string
	errs   []error
}

func (e *envReader) required(key string) string {
	value := e.getenv(key)
	if value == "" {
		e.fail(key + " is required")
	}
	return value
}

func (e *envReader) withDefault(key, fallback string) string {
	if value := e.getenv(key); value != "" {
		return value
	}
	return fallback
}

func (e *envReader) integer(key string, fallback int) int {
	value := e.getenv(key)
	if value == "" {
		return fallback
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		e.fail(fmt.Sprintf("%s must be an integer, got %q", key, value))
	}
	return n
}

func (e *envReader) yamlFile(key string) map[string]any {
	path := e.required(key)
	if path == "" {
		return nil
	}
	content, err := os.ReadFile(path)
	if err != nil {
		e.fail(fmt.Sprintf("%s: %v", key, err))
		return nil
	}
	var values map[string]any
	if err := yaml.Unmarshal(content, &values); err != nil {
		e.fail(fmt.Sprintf("%s: %s: %v", key, path, err))
	} else if len(values) == 0 {
		e.fail(fmt.Sprintf("%s: %s is empty", key, path))
	}
	return values
}

func (e *envReader) fail(message string) {
	e.errs = append(e.errs, errors.New(message))
}
