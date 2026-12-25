package github_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/actions/scaleset"

	"github.com/arcorbis/action-runner-scaler/internal/github"
)

// room is a host whose running and free runners a test changes.
type room struct {
	mu            sync.Mutex
	running, free int
	changed       chan struct{}
}

func (r *room) set(running, free int) {
	r.mu.Lock()
	r.running, r.free = running, free
	r.mu.Unlock()
	select {
	case r.changed <- struct{}{}:
	default:
	}
}

func (r *room) read() (running, free int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running, r.free
}

// embedded leaves the method Session of a pollSession reachable.
type embedded = github.Session

// pollSession records the capacity of each poll. A poll lasts until answer gives a result, or its context ends.
type pollSession struct {
	embedded
	mu         sync.Mutex
	capacities []int
	answer     chan error
}

func (s *pollSession) GetMessage(ctx context.Context, _, capacity int) (*scaleset.RunnerScaleSetMessage, error) {
	s.mu.Lock()
	s.capacities = append(s.capacities, capacity)
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case err := <-s.answer:
		if err != nil {
			return nil, err
		}
		return &scaleset.RunnerScaleSetMessage{MessageID: 7}, nil
	}
}

func (s *pollSession) polled() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.capacities)
}

// listen polls the session as a listener does, until ctx ends. It fails the test on any other error.
func listen(ctx context.Context, t *testing.T, session github.Session) {
	t.Helper()
	for ctx.Err() == nil {
		if _, err := session.GetMessage(ctx, 0, 99); err != nil && ctx.Err() == nil {
			t.Errorf("GetMessage: %v", err)
			return
		}
	}
}

func withRoom(t *testing.T, running, free int, check func(*room, *pollSession)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		host := &room{running: running, free: free, changed: make(chan struct{}, 1)}
		inner := &pollSession{answer: make(chan error)}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			listen(ctx, t, github.AnnounceRoom(inner, host.read, host.changed))
		}()
		synctest.Wait()
		check(host, inner)
		cancel()
		<-done
	})
}

func expectPolls(t *testing.T, session *pollSession, want ...int) {
	t.Helper()
	synctest.Wait()
	if got := session.polled(); !slices.Equal(got, want) {
		t.Fatalf("polls announced %v, want %v", got, want)
	}
}

func TestAPollAnnouncesTheRunnersOfTheClassAndTheRoomLeft(t *testing.T) {
	withRoom(t, 1, 3, func(_ *room, session *pollSession) {
		expectPolls(t, session, 4)
	})
}

func TestAChangeOfTheRoomIsAnnouncedAtOnce(t *testing.T) {
	withRoom(t, 0, 4, func(host *room, session *pollSession) {
		host.set(0, 0)
		time.Sleep(2 * time.Second)
		expectPolls(t, session, 4, 0)
		host.set(0, 2)
		time.Sleep(2 * time.Second)
		expectPolls(t, session, 4, 0, 2)
	})
}

func TestARunnerThatStartsInItsOwnRoomInterruptsNoPoll(t *testing.T) {
	withRoom(t, 0, 4, func(host *room, session *pollSession) {
		host.set(1, 3)
		time.Sleep(10 * time.Second)
		expectPolls(t, session, 4)
	})
}

func TestChangesInARowInterruptOnePoll(t *testing.T) {
	withRoom(t, 0, 4, func(host *room, session *pollSession) {
		for free := 3; free >= 1; free-- {
			host.set(0, free)
			time.Sleep(200 * time.Millisecond)
		}
		time.Sleep(2 * time.Second)
		expectPolls(t, session, 4, 1)
	})
}

// A job that no other host takes reaches the queue of a full host, where its wait counts.
func TestAFullHostOffersOnePlaceEachMinuteForAMoment(t *testing.T) {
	withRoom(t, 2, 0, func(_ *room, session *pollSession) {
		time.Sleep(59 * time.Second)
		expectPolls(t, session, 2)
		time.Sleep(2 * time.Second)
		expectPolls(t, session, 2, 3)
		time.Sleep(6 * time.Second)
		expectPolls(t, session, 2, 3, 2)
		time.Sleep(time.Minute)
		expectPolls(t, session, 2, 3, 2, 3)
	})
}

func TestTheMinuteOfAFullHostStartsWhenItsRoomEnds(t *testing.T) {
	withRoom(t, 0, 4, func(host *room, session *pollSession) {
		time.Sleep(5 * time.Minute)
		host.set(0, 0)
		time.Sleep(50 * time.Second)
		expectPolls(t, session, 4, 0)
		time.Sleep(12 * time.Second)
		expectPolls(t, session, 4, 0, 1)
	})
}

// lateSession receives its message just as the poll is interrupted.
type lateSession struct{ embedded }

func (lateSession) GetMessage(ctx context.Context, _, _ int) (*scaleset.RunnerScaleSetMessage, error) {
	<-ctx.Done()
	return &scaleset.RunnerScaleSetMessage{MessageID: 8}, nil
}

func TestAMessageThatArrivesWithTheChangeIsKept(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		host := &room{free: 1, changed: make(chan struct{}, 1)}
		session := github.AnnounceRoom(lateSession{}, host.read, host.changed)
		go func() {
			time.Sleep(time.Second)
			host.set(0, 0)
		}()
		if message, err := session.GetMessage(t.Context(), 0, 0); err != nil || message == nil || message.MessageID != 8 {
			t.Errorf("GetMessage = %v, %v, want message 8", message, err)
		}
	})
}

func TestAMessageAndAnErrorOfTheSessionAreReturned(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		inner := &pollSession{answer: make(chan error, 1)}
		session := github.AnnounceRoom(inner, func() (int, int) { return 0, 1 }, nil)
		inner.answer <- nil
		if message, err := session.GetMessage(t.Context(), 0, 0); err != nil || message == nil || message.MessageID != 7 {
			t.Errorf("GetMessage = %v, %v, want message 7", message, err)
		}
		failure := errors.New("the service failed")
		inner.answer <- failure
		if _, err := session.GetMessage(t.Context(), 0, 0); !errors.Is(err, failure) {
			t.Errorf("GetMessage error = %v, want %v", err, failure)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := session.GetMessage(ctx, 0, 0); !errors.Is(err, context.Canceled) {
			t.Errorf("GetMessage error = %v, want the end of the context", err)
		}
	})
}
