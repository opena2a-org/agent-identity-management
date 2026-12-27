package application

import (
	"sync"

	"github.com/google/uuid"
)

// appliedPenaltyLog is what the capability repository mocks keep of the
// applied penalties stored through them: the value per violation id, and the
// error a test wants the store to answer with.
type appliedPenaltyLog struct {
	mu     sync.Mutex
	byID   map[uuid.UUID]float64
	calls  int
	failAs error
}

func (l *appliedPenaltyLog) record(id uuid.UUID, appliedPenalty float64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	if l.failAs != nil {
		return l.failAs
	}
	if l.byID == nil {
		l.byID = map[uuid.UUID]float64{}
	}
	l.byID[id] = appliedPenalty
	return nil
}

// stored returns the applied penalty stored for id, and whether one was.
func (l *appliedPenaltyLog) stored(id uuid.UUID) (float64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	value, ok := l.byID[id]
	return value, ok
}
