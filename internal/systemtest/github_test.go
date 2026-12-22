//go:build system

package systemtest

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/actions/scaleset"
	"github.com/google/uuid"

	"github.com/arcorbis/action-runner-scaler/internal/github"
)

// service stands in for GitHub Actions. It keeps the jobs of each scale set and reports each change of them in a
// message that carries the count of the jobs left, as GitHub does.
type service struct {
	mu   sync.Mutex
	sets []*scaleSet
	// runners holds the ID of each registered runner, by name.
	runners map[string]int
	issued  int
}

// scaleSet holds the jobs of one scale set.
type scaleSet struct {
	scaleset.RunnerScaleSet
	waiting []int64
	// running holds the job of each busy runner, by name.
	running map[string]int64
	// messages holds the messages the open session has not acknowledged.
	messages []*scaleset.RunnerScaleSetMessage
	sent     int
	changed  chan struct{}
}

func newService() *service {
	return &service{runners: map[string]int{}}
}

var _ github.Client = (*service)(nil)

func (s *service) GetRunnerGroupByName(context.Context, string) (*scaleset.RunnerGroup, error) {
	return &scaleset.RunnerGroup{ID: 1}, nil
}

func (s *service) GetRunnerScaleSet(_ context.Context, _ int, name string) (*scaleset.RunnerScaleSet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, set := range s.sets {
		if set.Name == name {
			found := set.RunnerScaleSet
			return &found, nil
		}
	}
	return nil, nil
}

func (s *service) CreateRunnerScaleSet(_ context.Context, set *scaleset.RunnerScaleSet) (*scaleset.RunnerScaleSet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	created := *set
	created.ID = len(s.sets) + 1
	s.sets = append(s.sets, &scaleSet{RunnerScaleSet: created, running: map[string]int64{}, changed: make(chan struct{})})
	return &created, nil
}

func (s *service) UpdateRunnerScaleSet(context.Context, int, *scaleset.RunnerScaleSet) (*scaleset.RunnerScaleSet, error) {
	return nil, fmt.Errorf("the labels of a scale set changed during the test")
}

func (s *service) DeleteRunnerScaleSet(context.Context, int) error {
	return fmt.Errorf("a scale set was deleted during the test")
}

func (s *service) GenerateJitRunnerConfig(_ context.Context, setting *scaleset.RunnerScaleSetJitRunnerSetting, _ int) (*scaleset.RunnerScaleSetJitRunnerConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.issued++
	s.runners[setting.Name] = s.issued
	return &scaleset.RunnerScaleSetJitRunnerConfig{EncodedJITConfig: "invented"}, nil
}

func (s *service) GetRunnerByName(_ context.Context, name string) (*scaleset.RunnerReference, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.runners[name]
	if !ok {
		return nil, nil
	}
	return &scaleset.RunnerReference{ID: id, Name: name, RunnerScaleSetID: s.setOf(name).ID}, nil
}

// RemoveRunner refuses a runner that holds a job.
func (s *service) RemoveRunner(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, found := range s.runners {
		if int64(found) != id {
			continue
		}
		if _, busy := s.setOf(name).running[name]; busy {
			return scaleset.JobStillRunningError
		}
		delete(s.runners, name)
	}
	return nil
}

// MessageSessionClient opens a session. It starts from the count of the jobs, without the messages of an earlier session.
func (s *service) MessageSessionClient(_ context.Context, id int, _ string) (github.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.sets[id-1]
	set.messages = nil
	return &session{service: s, set: set, initial: set.statistics()}, nil
}

// setOf returns the scale set of a runner. The caller holds mu.
func (s *service) setOf(runnerName string) *scaleSet {
	for _, set := range s.sets {
		// A runner is named after its scale set, with a random suffix of 8 characters.
		if len(runnerName) > 9 && runnerName[:len(runnerName)-9] == set.Name {
			return set
		}
	}
	panic("no scale set for runner " + runnerName)
}

func (c *scaleSet) statistics() *scaleset.RunnerScaleSetStatistic {
	return &scaleset.RunnerScaleSetStatistic{TotalAssignedJobs: len(c.waiting) + len(c.running), TotalRunningJobs: len(c.running)}
}

// send queues the message with the count of the jobs. The caller holds the lock of the service.
func (c *scaleSet) send(message *scaleset.RunnerScaleSetMessage) {
	c.sent++
	message.MessageID = c.sent
	message.Statistics = c.statistics()
	c.messages = append(c.messages, message)
	close(c.changed)
	c.changed = make(chan struct{})
}

// queue assigns n new jobs to the scale set of that name.
func (s *service) queue(t *testing.T, name string, n int) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.sets, func(set *scaleSet) bool { return set.Name == name })
	if i < 0 {
		t.Fatalf("no scale set is named %s", name)
	}
	set, message := s.sets[i], &scaleset.RunnerScaleSetMessage{}
	for range n {
		s.issued++
		set.waiting = append(set.waiting, int64(s.issued))
		message.JobAssignedMessages = append(message.JobAssignedMessages, &scaleset.JobAssigned{JobMessageBase: jobOf(int64(s.issued))})
	}
	set.send(message)
}

// begin gives the oldest waiting job to the runner.
func (s *service) begin(t *testing.T, runnerName string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.setOf(runnerName)
	if len(set.waiting) == 0 {
		t.Fatalf("runner %s started and no job waits for it", runnerName)
	}
	job := set.waiting[0]
	set.waiting = set.waiting[1:]
	set.running[runnerName] = job
	set.send(&scaleset.RunnerScaleSetMessage{JobStartedMessages: []*scaleset.JobStarted{{RunnerName: runnerName, JobMessageBase: jobOf(job)}}})
}

// complete ends the job of the runner. Its message leaves the job out of the count.
func (s *service) complete(t *testing.T, runnerName string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	set := s.setOf(runnerName)
	job, ok := set.running[runnerName]
	if !ok {
		t.Fatalf("runner %s holds no job", runnerName)
	}
	delete(set.running, runnerName)
	delete(s.runners, runnerName)
	set.send(&scaleset.RunnerScaleSetMessage{JobCompletedMessages: []*scaleset.JobCompleted{
		{RunnerName: runnerName, Result: "succeeded", JobMessageBase: jobOf(job)},
	}})
}

func jobOf(id int64) scaleset.JobMessageBase {
	return scaleset.JobMessageBase{
		RunnerRequestID: id,
		OwnerName:       "invented",
		RepositoryName:  "repository",
		JobWorkflowRef:  "invented/repository/.github/workflows/ci.yml@refs/heads/main",
		JobDisplayName:  fmt.Sprintf("job %d", id),
		WorkflowRunID:   id,
		JobID:           fmt.Sprint(id),
	}
}

// session is one message session of a scale set.
type session struct {
	service *service
	set     *scaleSet
	initial *scaleset.RunnerScaleSetStatistic
}

func (s *session) Session() scaleset.RunnerScaleSetSession {
	return scaleset.RunnerScaleSetSession{SessionID: uuid.New(), Statistics: s.initial}
}

// GetMessage returns the oldest message left, and waits for one like a long poll.
func (s *session) GetMessage(ctx context.Context, _, _ int) (*scaleset.RunnerScaleSetMessage, error) {
	for {
		s.service.mu.Lock()
		changed := s.set.changed
		if len(s.set.messages) > 0 {
			message := s.set.messages[0]
			s.service.mu.Unlock()
			return message, nil
		}
		s.service.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-changed:
		}
	}
}

func (s *session) DeleteMessage(_ context.Context, id int) error {
	s.service.mu.Lock()
	defer s.service.mu.Unlock()
	s.set.messages = slices.DeleteFunc(s.set.messages, func(m *scaleset.RunnerScaleSetMessage) bool { return m.MessageID == id })
	return nil
}

func (s *session) AcquireJobs(_ context.Context, ids []int64) ([]int64, error) {
	return ids, nil
}

func (s *session) Close(context.Context) error {
	return nil
}
