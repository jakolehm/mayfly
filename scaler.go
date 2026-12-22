package main

import (
	"context"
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

// Scaler keeps one ephemeral runner for each job assigned to the scale set,
// plus MinRunners spare ones, up to MaxRunners.
type Scaler struct {
	runners    Runners
	registry   runnerRegistry
	jobs       jobAcquirer
	scaleSetID int
	minRunners int
	maxRunners int
	logger     *slog.Logger

	// mu is held for each whole Scale and Reconcile, so that a reconcile
	// cannot drop a runner that Scale starts while it lists.
	mu      sync.Mutex
	tracked map[string]string // runner name to runner ID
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

	// A failed start does not stop the listener. A nil message is a long-poll
	// timeout, so the starts that failed are tried again about once a minute.
	for len(s.tracked) < s.target {
		if err := s.start(ctx); err != nil {
			s.logger.Error("Failed to start runner", slog.Any("error", err))
			break
		}
	}
	return nil
}

// Reconcile tracks the runners that still run, and removes the finished ones:
// runners left from before a restart, and runners that failed before they got a job.
func (s *Scaler) Reconcile(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	runners, err := s.runners.List(ctx)
	if err != nil {
		return fmt.Errorf("list runners: %w", err)
	}

	running := make(map[string]string, len(runners))
	for _, runner := range runners {
		if !runner.Finished {
			running[runner.Name] = runner.ID
			continue
		}
		s.logger.Info("Removing finished runner", slog.String("runner", runner.Name))
		if err := s.runners.Remove(ctx, runner.ID); err != nil {
			s.logger.Warn("Failed to remove finished runner", slog.String("runner", runner.Name), slog.Any("error", err))
		}
		s.deregister(ctx, runner.Name)
	}

	s.tracked = running
	return nil
}

// deregister removes a runner from GitHub. A runner that ran a job is gone
// already, but one whose sandbox ended before it got a job stays offline.
func (s *Scaler) deregister(ctx context.Context, name string) {
	runner, err := s.registry.GetRunnerByName(ctx, name)
	if err == nil && runner != nil {
		err = s.registry.RemoveRunner(ctx, int64(runner.ID))
	}
	if err != nil {
		s.logger.Warn("Failed to remove the runner from GitHub", slog.String("runner", name), slog.Any("error", err))
	}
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

	s.tracked[name] = id
	return nil
}

// remove leaves a runner that it cannot remove to Reconcile, which lists it again.
func (s *Scaler) remove(ctx context.Context, name string) {
	id, ok := s.tracked[name]
	delete(s.tracked, name)
	if !ok {
		s.logger.Info("Job completed on an untracked runner", slog.String("runner", name))
		return
	}
	if err := s.runners.Remove(ctx, id); err != nil {
		s.logger.Warn("Failed to remove runner", slog.String("runner", name), slog.Any("error", err))
		return
	}
	s.logger.Info("Removed runner", slog.String("runner", name))
}
