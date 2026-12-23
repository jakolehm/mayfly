package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/actions/scaleset"
	"go.yaml.in/yaml/v3"
)

const defaultConfigPath = "/etc/mayfly/config.yaml"

type Config struct {
	GitHubURL   string
	GitHubToken string
	GitHubApp   scaleset.GitHubAppAuth

	PlatformURL       string
	PlatformToken     string
	PlatformProjectID string

	ScaleSets []ScaleSetConfig
}

type ScaleSetConfig struct {
	Name           string         `yaml:"name"`
	RunnerGroup    string         `yaml:"runnerGroup"`
	MinRunners     int            `yaml:"minRunners"`
	MaxRunners     int            `yaml:"maxRunners"`
	TimeoutMinutes int            `yaml:"timeoutMinutes"`
	MaxIdleMinutes int            `yaml:"maxIdleMinutes"`
	Template       map[string]any `yaml:"template"`
}

// loadConfig reads the credentials and URLs from the environment, and the
// scale sets from the config file.
func loadConfig(getenv func(string) string) (Config, error) {
	env := envReader{getenv: getenv}
	cfg := Config{
		GitHubURL:   env.required("GITHUB_URL"),
		GitHubToken: getenv("GITHUB_TOKEN"),
		GitHubApp: scaleset.GitHubAppAuth{
			ClientID:       getenv("GITHUB_APP_CLIENT_ID"),
			InstallationID: int64(env.integer("GITHUB_APP_INSTALLATION_ID")),
			PrivateKey:     getenv("GITHUB_APP_PRIVATE_KEY"),
		},

		PlatformURL:       env.required("MAP_URL"),
		PlatformToken:     env.required("MAP_TOKEN"),
		PlatformProjectID: env.required("MAP_PROJECT_ID"),
	}
	if cfg.GitHubToken == "" && cfg.GitHubApp.Validate() != nil {
		env.fail("set GITHUB_TOKEN, or GITHUB_APP_CLIENT_ID, GITHUB_APP_INSTALLATION_ID and GITHUB_APP_PRIVATE_KEY")
	}

	path := getenv("MAYFLY_CONFIG")
	if path == "" {
		path = defaultConfigPath
	}
	scaleSets, err := loadScaleSets(path)
	if err != nil {
		env.fail(fmt.Sprintf("%s: %v", path, err))
	}
	cfg.ScaleSets = scaleSets
	return cfg, errors.Join(env.errs...)
}

func loadScaleSets(path string) ([]ScaleSetConfig, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var file struct {
		ScaleSets []ScaleSetConfig `yaml:"scaleSets"`
		// Templates holds shared parts that scale sets merge with YAML anchors.
		Templates any `yaml:"templates"`
	}
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	decoder.KnownFields(true)
	if err := decoder.Decode(&file); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(file.ScaleSets) == 0 {
		return nil, errors.New("scaleSets is empty")
	}

	var errs []error
	names := map[string]bool{}
	for i := range file.ScaleSets {
		set := &file.ScaleSets[i]
		set.applyDefaults()
		if err := set.validate(); err != nil {
			errs = append(errs, fmt.Errorf("scaleSets[%d]: %w", i, err))
		}
		if set.Name != "" && names[set.Name] {
			errs = append(errs, fmt.Errorf("scaleSets[%d]: name %q is used twice", i, set.Name))
		}
		names[set.Name] = true
	}
	return file.ScaleSets, errors.Join(errs...)
}

func (s *ScaleSetConfig) applyDefaults() {
	if s.RunnerGroup == "" {
		s.RunnerGroup = scaleset.DefaultRunnerGroup
	}
	if s.MaxRunners == 0 {
		s.MaxRunners = 10
	}
	if s.TimeoutMinutes == 0 {
		s.TimeoutMinutes = 360
	}
	if s.MaxIdleMinutes == 0 {
		s.MaxIdleMinutes = 60
	}
}

func (s *ScaleSetConfig) validate() error {
	switch {
	case s.Name == "":
		return errors.New("name is required")
	case s.MinRunners < 0 || s.MaxRunners < s.MinRunners:
		return errors.New("minRunners must be at least 0 and at most maxRunners")
	case s.TimeoutMinutes < 1:
		return errors.New("timeoutMinutes must be at least 1")
	case s.MaxIdleMinutes < 1:
		return errors.New("maxIdleMinutes must be at least 1")
	case len(s.Template) == 0:
		return errors.New("template is required")
	}
	return nil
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

func (e *envReader) integer(key string) int {
	value := e.getenv(key)
	if value == "" {
		return 0
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		e.fail(fmt.Sprintf("%s must be an integer, got %q", key, value))
	}
	return n
}

func (e *envReader) fail(message string) {
	e.errs = append(e.errs, errors.New(message))
}
