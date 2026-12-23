package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/actions/scaleset"
	"github.com/actions/scaleset/listener"
	"github.com/google/uuid"
)

type Runner struct {
	Name     string
	ID       string
	Finished bool
}

type Runners interface {
	Start(ctx context.Context, name, jitConfig string) (id string, err error)
	Remove(ctx context.Context, id string) error
	List(ctx context.Context) ([]Runner, error)
}

// runnerRegistry registers and removes the runners in GitHub.
type runnerRegistry interface {
	GenerateJitRunnerConfig(ctx context.Context, setting *scaleset.RunnerScaleSetJitRunnerSetting, scaleSetID int) (*scaleset.RunnerScaleSetJitRunnerConfig, error)
	GetRunnerByName(ctx context.Context, name string) (*scaleset.RunnerReference, error)
	RemoveRunner(ctx context.Context, runnerID int64) error
}

type jobAcquirer interface {
	AcquireJobs(ctx context.Context, requestIDs []int64) ([]int64, error)
}

// trackedRunner is a runner sandbox that mayfly keeps. started is zero for a
// runner from before a restart. busy is true when GitHub said it runs a job.
type trackedRunner struct {
	id      string
	started time.Time
	busy    bool
}

// Scaler keeps one ephemeral runner for each job assigned to the scale set,
// plus MinRunners spare ones, up to MaxRunners. It replaces a runner that
// waits for a job longer than maxIdle, so that spare runners get the current
// runner image.
type Scaler struct {
	runners    Runners
	registry   runnerRegistry
	jobs       jobAcquirer
	scaleSetID int
	minRunners int
	maxRunners int
	maxIdle    time.Duration
	now        func() time.Time
	logger     *slog.Logger

	// mu is held for each whole Scale and Reconcile, so that a reconcile
	// cannot drop a runner that Scale starts while it lists.
	mu      sync.Mutex
	tracked map[string]trackedRunner // by runner name
	target  int
}

var _ listener.Scaler = (*Scaler)(nil)

func (s *Scaler) Scale(ctx context.Context, msg *scaleset.RunnerScaleSetMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if msg != nil {
		// Acquiring an acquired job is a no-op, so a redelivered message is safe.
		if len(msg.JobAvailableMessages) > 0 {
			requestIDs := make([]int64, 0, len(msg.JobAvailableMessages))
			for _, job := range msg.JobAvailableMessages {
				requestIDs = append(requestIDs, job.RunnerRequestID)
			}
			if _, err := s.jobs.AcquireJobs(ctx, requestIDs); err != nil {
				return fmt.Errorf("acquire jobs: %w", err)
			}
		}

		for _, job := range msg.JobCompletedMessages {
			s.remove(ctx, job.RunnerName)
		}

		if msg.Statistics != nil {
			s.target = min(s.maxRunners, s.minRunners+msg.Statistics.TotalAssignedJobs)
		}
	}

	// A nil message is a long-poll timeout, so the starts that failed are
	// tried again about once a minute.
	s.fill(ctx)
	return nil
}

// fill starts runners up to the target. A failed start does not stop the
// listener.
func (s *Scaler) fill(ctx context.Context) {
	for len(s.tracked) < s.target {
		if err := s.start(ctx); err != nil {
			s.logger.Error("Failed to start runner", slog.Any("error", err))
			return
		}
	}
}

// Reconcile tracks the runners that still run, and removes the finished ones:
// runners left from before a restart, and runners that failed before they got a job.
// Then it replaces the idle runners that are too old.
func (s *Scaler) Reconcile(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	runners, err := s.runners.List(ctx)
	if err != nil {
		return fmt.Errorf("list runners: %w", err)
	}

	running := make(map[string]trackedRunner, len(runners))
	for _, runner := range runners {
		if !runner.Finished {
			tracked := s.tracked[runner.Name]
			tracked.id = runner.ID
			running[runner.Name] = tracked
			continue
		}
		s.logger.Info("Removing finished runner", slog.String("runner", runner.Name))
		if err := s.runners.Remove(ctx, runner.ID); err != nil {
			s.logger.Warn("Failed to remove finished runner", slog.String("runner", runner.Name), slog.Any("error", err))
		}
		if err := s.deregister(ctx, runner.Name); err != nil {
			s.logger.Warn("Failed to remove the runner from GitHub", slog.String("runner", runner.Name), slog.Any("error", err))
		}
	}

	s.tracked = running
	s.replaceIdle(ctx)
	s.fill(ctx)
	return nil
}

// replaceIdle removes the runners that have waited for a job longer than
// maxIdle, and the idle runners from before a restart. fill then starts new
// ones with the current template and image.
func (s *Scaler) replaceIdle(ctx context.Context) {
	for name, runner := range s.tracked {
		if runner.busy || s.now().Sub(runner.started) < s.maxIdle {
			continue
		}
		err := s.deregister(ctx, name)
		switch {
		case errors.Is(err, scaleset.JobStillRunningError):
			runner.busy = true
			s.tracked[name] = runner
		case err != nil:
			s.logger.Warn("Failed to remove an idle runner from GitHub", slog.String("runner", name), slog.Any("error", err))
		default:
			s.logger.Info("Replacing idle runner", slog.String("runner", name))
			s.remove(ctx, name)
		}
	}
}

// deregister removes a runner from GitHub. A runner that ran a job is gone
// already, but one whose sandbox ended before it got a job stays offline.
// GitHub refuses with JobStillRunningError while the runner runs a job, so a
// job never loses its runner.
func (s *Scaler) deregister(ctx context.Context, name string) error {
	runner, err := s.registry.GetRunnerByName(ctx, name)
	if err != nil || runner == nil {
		return err
	}
	return s.registry.RemoveRunner(ctx, int64(runner.ID))
}

func (s *Scaler) ReconcileEvery(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.Reconcile(ctx); err != nil {
				s.logger.Warn("Reconcile failed", slog.Any("error", err))
			}
		}
	}
}

// workFolder is the work folder of a GitHub-hosted runner. Cache paths that
// hold the workspace path then match, so caches from those runners restore.
const workFolder = "/home/runner/work"

func (s *Scaler) start(ctx context.Context) error {
	name := "mayfly-" + uuid.NewString()[:8]
	setting := &scaleset.RunnerScaleSetJitRunnerSetting{Name: name, WorkFolder: workFolder}
	jit, err := s.registry.GenerateJitRunnerConfig(ctx, setting, s.scaleSetID)
	if err != nil {
		return fmt.Errorf("generate JIT config: %w", err)
	}

	id, err := s.runners.Start(ctx, name, jit.EncodedJITConfig)
	if err != nil {
		if jit.Runner != nil {
			if removeErr := s.registry.RemoveRunner(context.WithoutCancel(ctx), int64(jit.Runner.ID)); removeErr != nil {
				s.logger.Warn("Failed to remove the runner from GitHub", slog.String("runner", name), slog.Any("error", removeErr))
			}
		}
		return fmt.Errorf("start runner %s: %w", name, err)
	}
	s.logger.Info("Started runner", slog.String("runner", name), slog.String("id", id))

	s.tracked[name] = trackedRunner{id: id, started: s.now()}
	return nil
}

// remove leaves a runner that it cannot remove to Reconcile, which lists it again.
func (s *Scaler) remove(ctx context.Context, name string) {
	runner, ok := s.tracked[name]
	delete(s.tracked, name)
	if !ok {
		s.logger.Info("Job completed on an untracked runner", slog.String("runner", name))
		return
	}
	if err := s.runners.Remove(ctx, runner.id); err != nil {
		s.logger.Warn("Failed to remove runner", slog.String("runner", name), slog.Any("error", err))
		return
	}
	s.logger.Info("Removed runner", slog.String("runner", name))
}
