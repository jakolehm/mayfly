// mayfly runs each GitHub Actions job in its own ephemeral Mirantis Agent Platform sandbox.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"
	"github.com/jakolehm/mayfly/sandbox"
)

var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		logger.Error("Invalid configuration", slog.Any("error", err))
		os.Exit(1)
	}

	var wg sync.WaitGroup
	for _, set := range cfg.ScaleSets {
		wg.Go(func() { keepRunning(ctx, logger.With(slog.String("scaleSet", set.Name)), cfg, set) })
	}
	wg.Wait()
}

// keepRunning restarts a scale set after an error, because nothing restarts
// a platform sandbox whose command exits.
func keepRunning(ctx context.Context, logger *slog.Logger, cfg Config, set ScaleSetConfig) {
	for {
		err := run(ctx, logger, cfg, set)
		if ctx.Err() != nil {
			return
		}
		logger.Error("Scale set stopped, restarting in 30s", slog.Any("error", err))
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}

func run(ctx context.Context, logger *slog.Logger, cfg Config, set ScaleSetConfig) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	github, err := cfg.scalesetClient(systemInfo(0))
	if err != nil {
		return fmt.Errorf("create GitHub client: %w", err)
	}

	scaleSet, err := ensureScaleSet(ctx, github, set)
	if err != nil {
		return err
	}
	github.SetSystemInfo(systemInfo(scaleSet.ID))
	logger.Info("Using runner scale set", slog.String("name", scaleSet.Name), slog.Int("id", scaleSet.ID))

	owner, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("get hostname: %w", err)
	}
	session, err := github.MessageSessionClient(ctx, scaleSet.ID, owner)
	if err != nil {
		return fmt.Errorf("create message session: %w", err)
	}
	defer session.Close(context.WithoutCancel(ctx))

	scaler := &Scaler{
		runners: sandboxRunners{
			client:         sandbox.NewClient(cfg.PlatformURL, cfg.PlatformProjectID, cfg.PlatformToken),
			template:       set.Template,
			timeoutMinutes: set.TimeoutMinutes,
			scaleSet:       set.Name,
			scaleSetKey:    scaleSetKey(cfg.GitHubURL, scaleSet.ID),
		},
		registry:   github,
		jobs:       session,
		scaleSetID: scaleSet.ID,
		minRunners: set.MinRunners,
		maxRunners: set.MaxRunners,
		maxIdle:    time.Duration(set.MaxIdleMinutes) * time.Minute,
		now:        time.Now,
		logger:     logger.WithGroup("scaler"),
		tracked:    map[string]trackedRunner{},
	}
	if err := scaler.Reconcile(ctx); err != nil {
		return err
	}
	go scaler.ReconcileEvery(ctx, time.Minute)

	l, err := listener.New(session, listener.Config{
		ScaleSetID: scaleSet.ID,
		MaxRunners: set.MaxRunners,
		Logger:     logger.WithGroup("listener"),
	})
	if err != nil {
		return fmt.Errorf("create listener: %w", err)
	}

	logger.Info("Listening for jobs", slog.String("version", version))
	return fmt.Errorf("listener stopped: %w", l.Run(ctx, scaler))
}

// ensureScaleSet keeps the scale set across restarts, so queued jobs keep their target.
func ensureScaleSet(ctx context.Context, github *scaleset.Client, set ScaleSetConfig) (*scaleset.RunnerScaleSet, error) {
	groupID := 1
	if set.RunnerGroup != scaleset.DefaultRunnerGroup {
		group, err := github.GetRunnerGroupByName(ctx, set.RunnerGroup)
		if err != nil {
			return nil, fmt.Errorf("get runner group %s: %w", set.RunnerGroup, err)
		}
		groupID = group.ID
	}

	existing, err := github.GetRunnerScaleSet(ctx, groupID, set.Name)
	if err != nil {
		return nil, fmt.Errorf("get runner scale set %s: %w", set.Name, err)
	}
	if existing != nil {
		return existing, nil
	}

	created, err := github.CreateRunnerScaleSet(ctx, &scaleset.RunnerScaleSet{
		Name:          set.Name,
		RunnerGroupID: groupID,
		RunnerSetting: scaleset.RunnerSetting{DisableUpdate: true},
	})
	if err != nil {
		return nil, fmt.Errorf("create runner scale set %s: %w", set.Name, err)
	}
	return created, nil
}

func systemInfo(scaleSetID int) scaleset.SystemInfo {
	return scaleset.SystemInfo{
		System:     "mayfly",
		Subsystem:  "mayfly",
		Version:    version,
		CommitSHA:  "NA",
		ScaleSetID: scaleSetID,
	}
}
