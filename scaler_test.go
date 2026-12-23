package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/actions/scaleset"
)

type fakeRunners struct {
	started   []string
	removed   []string
	listed    []Runner
	removeErr error
	startErr  error
	attempts  int
}

func (f *fakeRunners) Start(_ context.Context, name, jitConfig string) (string, error) {
	f.attempts++
	if f.startErr != nil {
		return "", f.startErr
	}
	if jitConfig != "jit-"+name {
		return "", errors.New("runner started with the wrong JIT config")
	}
	f.started = append(f.started, name)
	return "id-" + name, nil
}

func (f *fakeRunners) Remove(_ context.Context, id string) error {
	f.removed = append(f.removed, id)
	return f.removeErr
}

func (f *fakeRunners) List(context.Context) ([]Runner, error) {
	return f.listed, nil
}

type fakeGitHub struct {
	acquired       []int64
	removedRunners []int64
	registered     map[string]int
	busy           map[int64]bool
	workFolders    []string
}

func (f *fakeGitHub) GenerateJitRunnerConfig(_ context.Context, setting *scaleset.RunnerScaleSetJitRunnerSetting, _ int) (*scaleset.RunnerScaleSetJitRunnerConfig, error) {
	f.workFolders = append(f.workFolders, setting.WorkFolder)
	return &scaleset.RunnerScaleSetJitRunnerConfig{
		Runner:           &scaleset.RunnerReference{ID: 7, Name: setting.Name},
		EncodedJITConfig: "jit-" + setting.Name,
	}, nil
}

func (f *fakeGitHub) GetRunnerByName(_ context.Context, name string) (*scaleset.RunnerReference, error) {
	id, ok := f.registered[name]
	if !ok {
		return nil, nil
	}
	return &scaleset.RunnerReference{ID: id, Name: name}, nil
}

func (f *fakeGitHub) RemoveRunner(_ context.Context, runnerID int64) error {
	f.removedRunners = append(f.removedRunners, runnerID)
	if f.busy[runnerID] {
		return fmt.Errorf("remove runner: %w", scaleset.JobStillRunningError)
	}
	return nil
}

func (f *fakeGitHub) AcquireJobs(_ context.Context, requestIDs []int64) ([]int64, error) {
	f.acquired = append(f.acquired, requestIDs...)
	return requestIDs, nil
}

func newTestScaler(runners *fakeRunners, github *fakeGitHub, minRunners, maxRunners int) *Scaler {
	return &Scaler{
		runners:    runners,
		registry:   github,
		jobs:       github,
		scaleSetID: 1,
		minRunners: minRunners,
		maxRunners: maxRunners,
		maxIdle:    time.Hour,
		now:        func() time.Time { return testNow },
		logger:     slog.New(slog.DiscardHandler),
		tracked:    map[string]trackedRunner{},
	}
}

var testNow = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

func assigned(jobs int) *scaleset.RunnerScaleSetMessage {
	return &scaleset.RunnerScaleSetMessage{Statistics: &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: jobs}}
}

func TestScaleStartsOneRunnerPerAssignedJobPlusMinimum(t *testing.T) {
	runners := &fakeRunners{}
	scaler := newTestScaler(runners, &fakeGitHub{}, 1, 10)

	if err := scaler.Scale(context.Background(), assigned(2)); err != nil {
		t.Fatal(err)
	}
	if len(runners.started) != 3 {
		t.Errorf("started %d runners, want 3", len(runners.started))
	}

	if err := scaler.Scale(context.Background(), assigned(2)); err != nil {
		t.Fatal(err)
	}
	if len(runners.started) != 3 {
		t.Errorf("started %d runners after the same statistics, want still 3", len(runners.started))
	}
}

func TestScaleKeepsToMaximum(t *testing.T) {
	runners := &fakeRunners{}
	scaler := newTestScaler(runners, &fakeGitHub{}, 0, 2)

	if err := scaler.Scale(context.Background(), assigned(5)); err != nil {
		t.Fatal(err)
	}
	if len(runners.started) != 2 {
		t.Errorf("started %d runners, want 2", len(runners.started))
	}
}

func TestScaleAcquiresAvailableJobs(t *testing.T) {
	github := &fakeGitHub{}
	scaler := newTestScaler(&fakeRunners{}, github, 0, 10)

	msg := &scaleset.RunnerScaleSetMessage{JobAvailableMessages: []*scaleset.JobAvailable{
		{JobMessageBase: scaleset.JobMessageBase{RunnerRequestID: 7}},
		{JobMessageBase: scaleset.JobMessageBase{RunnerRequestID: 8}},
	}}
	if err := scaler.Scale(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(github.acquired, []int64{7, 8}) {
		t.Errorf("acquired %v, want [7 8]", github.acquired)
	}
}

func TestScaleRemovesRunnerOfCompletedJob(t *testing.T) {
	runners := &fakeRunners{}
	scaler := newTestScaler(runners, &fakeGitHub{}, 0, 10)
	if err := scaler.Scale(context.Background(), assigned(1)); err != nil {
		t.Fatal(err)
	}
	name := runners.started[0]

	completed := &scaleset.RunnerScaleSetMessage{
		JobCompletedMessages: []*scaleset.JobCompleted{{RunnerName: name}, {RunnerName: "unknown"}},
		Statistics:           &scaleset.RunnerScaleSetStatistic{},
	}
	if err := scaler.Scale(context.Background(), completed); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(runners.removed, []string{"id-" + name}) {
		t.Errorf("removed %v, want [id-%s]", runners.removed, name)
	}
	if len(scaler.tracked) != 0 {
		t.Errorf("tracked %v, want none", scaler.tracked)
	}
}

func TestScaleSurvivesFailedRemove(t *testing.T) {
	runners := &fakeRunners{removeErr: errors.New("400 destroying")}
	scaler := newTestScaler(runners, &fakeGitHub{}, 0, 10)
	scaler.tracked["busy"] = trackedRunner{id: "id-busy", started: testNow}

	completed := &scaleset.RunnerScaleSetMessage{JobCompletedMessages: []*scaleset.JobCompleted{{RunnerName: "busy"}}}
	if err := scaler.Scale(context.Background(), completed); err != nil {
		t.Errorf("Scale = %v, want nil so the listener keeps running", err)
	}
}

func TestScaleSurvivesFailedStart(t *testing.T) {
	runners := &fakeRunners{startErr: errors.New("400 memory exceeds the maximum")}
	github := &fakeGitHub{}
	scaler := newTestScaler(runners, github, 0, 10)

	if err := scaler.Scale(context.Background(), assigned(3)); err != nil {
		t.Errorf("Scale = %v, want nil so the listener keeps running", err)
	}
	if runners.attempts != 1 {
		t.Errorf("tried %d starts, want 1: the next message tries again", runners.attempts)
	}
	if !slices.Equal(github.removedRunners, []int64{7}) {
		t.Errorf("removed GitHub runners %v, want [7]: a runner with no sandbox must not stay registered", github.removedRunners)
	}
}

func TestRunnersUseTheWorkFolderOfGitHubHostedRunners(t *testing.T) {
	github := &fakeGitHub{}
	scaler := newTestScaler(&fakeRunners{}, github, 0, 10)

	if err := scaler.Scale(context.Background(), assigned(1)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(github.workFolders, []string{"/home/runner/work"}) {
		t.Errorf("work folders %v, want [/home/runner/work]", github.workFolders)
	}
}

func TestLongPollTimeoutRetriesFailedStart(t *testing.T) {
	runners := &fakeRunners{startErr: errors.New("503 unavailable")}
	scaler := newTestScaler(runners, &fakeGitHub{}, 0, 10)
	if err := scaler.Scale(context.Background(), assigned(1)); err != nil {
		t.Fatal(err)
	}

	runners.startErr = nil
	if err := scaler.Scale(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if len(scaler.tracked) != 1 {
		t.Errorf("tracked %d runners after the timeout, want 1", len(scaler.tracked))
	}
}

func TestReconcileTracksRunningAndRemovesFinished(t *testing.T) {
	runners := &fakeRunners{listed: []Runner{
		{Name: "busy", ID: "id-busy"},
		{Name: "done", ID: "id-done", Finished: true},
	}}
	github := &fakeGitHub{registered: map[string]int{"done": 42, "busy": 9}, busy: map[int64]bool{9: true}}
	scaler := newTestScaler(runners, github, 0, 10)
	scaler.tracked["deleted-elsewhere"] = trackedRunner{id: "id-gone", started: testNow}

	if err := scaler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(runners.removed, []string{"id-done"}) {
		t.Errorf("removed %v, want [id-done]", runners.removed)
	}
	if len(scaler.tracked) != 1 || scaler.tracked["busy"].id != "id-busy" {
		t.Errorf("tracked %v, want only busy", scaler.tracked)
	}
	if !slices.Equal(github.removedRunners, []int64{42, 9}) {
		t.Errorf("removed GitHub runners %v, want [42 9]: a runner whose sandbox is gone must not stay registered, and the busy one is asked once", github.removedRunners)
	}
}

// startSpare starts one spare runner and lists it as running.
func startSpare(t *testing.T, runners *fakeRunners, github *fakeGitHub) (*Scaler, string) {
	t.Helper()
	scaler := newTestScaler(runners, github, 1, 10)
	if err := scaler.Scale(context.Background(), assigned(0)); err != nil {
		t.Fatal(err)
	}
	name := runners.started[0]
	runners.listed = []Runner{{Name: name, ID: "id-" + name}}
	github.registered = map[string]int{name: 7}
	return scaler, name
}

func TestReconcileReplacesRunnerThatWaitedLongerThanMaxIdle(t *testing.T) {
	runners := &fakeRunners{}
	github := &fakeGitHub{}
	scaler, name := startSpare(t, runners, github)
	scaler.now = func() time.Time { return testNow.Add(time.Hour) }

	if err := scaler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(github.removedRunners, []int64{7}) || !slices.Equal(runners.removed, []string{"id-" + name}) {
		t.Errorf("removed GitHub runners %v and sandboxes %v, want [7] and [id-%s]", github.removedRunners, runners.removed, name)
	}
	if len(runners.started) != 2 || len(scaler.tracked) != 1 {
		t.Errorf("started %v and tracked %v, want a new spare runner", runners.started, scaler.tracked)
	}
}

func TestReconcileKeepsRunnerYoungerThanMaxIdle(t *testing.T) {
	runners := &fakeRunners{}
	github := &fakeGitHub{}
	scaler, _ := startSpare(t, runners, github)
	scaler.now = func() time.Time { return testNow.Add(59 * time.Minute) }

	if err := scaler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(github.removedRunners) != 0 || len(runners.removed) != 0 {
		t.Errorf("removed GitHub runners %v and sandboxes %v, want none", github.removedRunners, runners.removed)
	}
}

func TestReconcileKeepsOldRunnerThatRunsAJob(t *testing.T) {
	runners := &fakeRunners{}
	github := &fakeGitHub{busy: map[int64]bool{7: true}}
	scaler, name := startSpare(t, runners, github)
	scaler.now = func() time.Time { return testNow.Add(2 * time.Hour) }

	for range 2 {
		if err := scaler.Reconcile(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(runners.removed) != 0 || scaler.tracked[name].id != "id-"+name {
		t.Errorf("removed %v and tracked %v, want the runner kept", runners.removed, scaler.tracked)
	}
	if len(github.removedRunners) != 1 {
		t.Errorf("asked GitHub %d times, want once: a busy runner stays busy until its job completes", len(github.removedRunners))
	}
}

func TestReconcileReplacesIdleRunnerFromBeforeRestart(t *testing.T) {
	runners := &fakeRunners{listed: []Runner{{Name: "old", ID: "id-old"}}}
	github := &fakeGitHub{registered: map[string]int{"old": 5}}
	scaler := newTestScaler(runners, github, 0, 10)

	if err := scaler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(runners.removed, []string{"id-old"}) || len(scaler.tracked) != 0 {
		t.Errorf("removed %v and tracked %v, want the old runner replaced", runners.removed, scaler.tracked)
	}
}
