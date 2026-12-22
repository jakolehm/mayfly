package main

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"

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
		logger:     slog.New(slog.DiscardHandler),
		tracked:    map[string]string{},
	}
}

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
	scaler.tracked["busy"] = "id-busy"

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
	github := &fakeGitHub{registered: map[string]int{"done": 42}}
	scaler := newTestScaler(runners, github, 0, 10)
	scaler.tracked["deleted-elsewhere"] = "id-gone"

	if err := scaler.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(runners.removed, []string{"id-done"}) {
		t.Errorf("removed %v, want [id-done]", runners.removed)
	}
	if len(scaler.tracked) != 1 || scaler.tracked["busy"] != "id-busy" {
		t.Errorf("tracked %v, want only busy", scaler.tracked)
	}
	if !slices.Equal(github.removedRunners, []int64{42}) {
		t.Errorf("removed GitHub runners %v, want [42]: a runner whose sandbox is gone must not stay registered", github.removedRunners)
	}
}
