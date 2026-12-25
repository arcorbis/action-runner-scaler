package github

import (
	"context"
	"errors"
	"time"

	"github.com/actions/scaleset"
)

const (
	// settleDelay groups the changes of the room that follow each other: one message can start several runners.
	settleDelay = time.Second
	// offerEvery is how long a full host waits before it offers one place again, and offerFor how long it offers it.
	offerEvery = time.Minute
	offerFor   = 5 * time.Second
)

// errRoomChanged ends a poll whose announced room is out of date.
var errRoomChanged = errors.New("the room of the host changed")

// messageSession is the Session that a roomSession embeds, under a name that leaves its method Session reachable.
type messageSession = Session

// roomSession is a message session that announces the room of the host at each poll.
type roomSession struct {
	messageSession
	room    func() (running, free int)
	changed <-chan struct{}
	// offered is the end of the last poll that announced room. Only GetMessage, which is never called twice at once,
	// uses it.
	offered time.Time
}

// AnnounceRoom returns a session whose polls announce the runners that the class can have now: its running ones and
// those that still fit in the host. GitHub gives a job to a scale set that announces room, so a job goes to another
// host while this one is full. changed signals that room may return other numbers.
//
// A full host still offers one place for a moment each minute. A job that no other host takes then reaches its queue,
// where the wait of the job counts for the choice of the next runner.
func AnnounceRoom(session Session, room func() (running, free int), changed <-chan struct{}) Session {
	return &roomSession{messageSession: session, room: room, changed: changed, offered: time.Now()}
}

// GetMessage polls with the room of the host instead of the capacity of the caller. It returns no message, as a poll
// without activity does, when the room changes: the next poll announces the new one. The service keeps a message until
// its deletion, so an interrupted poll loses none.
func (s *roomSession) GetMessage(ctx context.Context, lastMessageID, _ int) (*scaleset.RunnerScaleSetMessage, error) {
	capacity, limit := s.announce()
	pollCtx, interrupt := context.WithCancelCause(ctx)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		s.watch(pollCtx, limit, interrupt)
	}()
	message, err := s.messageSession.GetMessage(pollCtx, lastMessageID, capacity)
	interrupted := err != nil && errors.Is(context.Cause(pollCtx), errRoomChanged)
	interrupt(nil)
	<-watched
	if limit == 0 {
		s.offered = time.Now()
	}
	if interrupted {
		return nil, nil
	}
	return message, err
}

// announce returns the capacity of the next poll, and how long it stays true without a change. Zero sets no limit.
func (s *roomSession) announce() (capacity int, limit time.Duration) {
	running, free := s.room()
	now := time.Now()
	if free > 0 {
		return running + free, 0
	}
	if rest := offerEvery - now.Sub(s.offered); rest > 0 {
		return running, rest
	}
	s.offered = now.Add(offerFor)
	return running + 1, offerFor
}

// total is the number of runners that the class can have now.
func (s *roomSession) total() int {
	running, free := s.room()
	return running + free
}

// watch interrupts the poll after limit, or once the room differs from the one at its start and stays so.
func (s *roomSession) watch(ctx context.Context, limit time.Duration, interrupt context.CancelCauseFunc) {
	announced := s.total()
	var end, settled <-chan time.Time
	if limit > 0 {
		end = time.After(limit)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-end:
			interrupt(errRoomChanged)
			return
		case <-s.changed:
			settled = time.After(settleDelay)
		case <-settled:
			if s.total() != announced {
				interrupt(errRoomChanged)
				return
			}
		}
	}
}
