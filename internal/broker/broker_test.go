package broker_test

import (
	"sync"
	"testing"
	"time"

	"github.com/zwpaper/convene/internal/broker"
)

func TestBrokerNotifyAndCoalesce(t *testing.T) {
	b := broker.New()

	ch1, unsub1 := b.Subscribe("task-1")
	defer unsub1()
	ch2, unsub2 := b.Subscribe("task-1")
	defer unsub2()
	chOther, unsubOther := b.Subscribe("task-2")
	defer unsubOther()

	// Multiple notifies before receive must not block and coalesce into one wakeup.
	b.Notify("task-1")
	b.Notify("task-1")
	b.Notify("task-1")

	for i, ch := range []<-chan struct{}{ch1, ch2} {
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Fatalf("subscriber %d timed out waiting for notify", i)
		}

		// Channel should now be empty (coalesced).
		select {
		case <-ch:
			t.Fatalf("subscriber %d received unexpected extra wakeup", i)
		default:
		}
	}

	// Unrelated task must not be woken.
	select {
	case <-chOther:
		t.Fatal("unrelated task received notify")
	default:
	}
}

func TestBrokerUnsubscribeAndConcurrency(t *testing.T) {
	b := broker.New()

	ch, unsub := b.Subscribe("task-x")
	unsub()
	unsub() // idempotent

	b.Notify("task-x")
	select {
	case <-ch:
		t.Fatal("unsubscribed channel should not receive notify")
	default:
	}

	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for range 50 {
				subCh, stop := b.Subscribe("task-concurrent")
				b.Notify("task-concurrent")
				select {
				case <-subCh:
				default:
				}
				stop()
			}
			_ = n
		}(i)
	}
	wg.Wait()
}
