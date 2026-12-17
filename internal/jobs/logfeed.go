package jobs

import "sync"

// LogFeed wakes the readers of a job's log when the job wrote a line or finished, so a
// log stream waits for news instead of polling the database and the file.
// The zero value is ready to use.
type LogFeed struct {
	mu      sync.Mutex
	readers map[string]map[chan struct{}]struct{}
}

// Subscribe returns a channel that receives after every Notify of jobID since the call, and
// the function that ends the subscription. A reader that is slow to wake is woken once for
// the news it missed: the channel holds one pending wake, never a backlog.
func (f *LogFeed) Subscribe(jobID string) (wake <-chan struct{}, unsubscribe func()) {
	ch := make(chan struct{}, 1)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readers == nil {
		f.readers = map[string]map[chan struct{}]struct{}{}
	}
	if f.readers[jobID] == nil {
		f.readers[jobID] = map[chan struct{}]struct{}{}
	}
	f.readers[jobID][ch] = struct{}{}
	return ch, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.readers[jobID], ch)
		if len(f.readers[jobID]) == 0 {
			delete(f.readers, jobID)
		}
	}
}

// Notify wakes every reader of jobID. It never blocks.
func (f *LogFeed) Notify(jobID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for ch := range f.readers[jobID] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
