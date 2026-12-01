package broker

import "sync"

// Broker provides lightweight per-task in-process wakeups for long-polling /wait.
type Broker struct {
	mu     sync.RWMutex
	subs   map[string]map[uint64]chan struct{}
	nextID uint64
}

// New creates a new Broker.
func New() *Broker {
	return &Broker{
		subs: make(map[string]map[uint64]chan struct{}),
	}
}

// Subscribe registers a listener for taskID and returns a buffered (cap 1) notification
// channel along with an idempotent unsubscribe function.
func (b *Broker) Subscribe(taskID string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)

	b.mu.Lock()
	b.nextID++
	id := b.nextID
	taskSubs, ok := b.subs[taskID]
	if !ok {
		taskSubs = make(map[uint64]chan struct{})
		b.subs[taskID] = taskSubs
	}
	taskSubs[id] = ch
	b.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			b.mu.Lock()
			if m, exists := b.subs[taskID]; exists {
				delete(m, id)
				if len(m) == 0 {
					delete(b.subs, taskID)
				}
			}
			b.mu.Unlock()
		})
	}
	return ch, unsub
}

// Notify wakes all active subscribers for taskID without blocking.
func (b *Broker) Notify(taskID string) {
	b.mu.RLock()
	taskSubs := b.subs[taskID]
	for _, ch := range taskSubs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	b.mu.RUnlock()
}
