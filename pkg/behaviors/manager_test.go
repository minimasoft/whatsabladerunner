package behaviors

import (
	"sync"
	"testing"
)

func TestBehaviorManager_LifecycleAndConcurrency(t *testing.T) {
	bm := NewBehaviorManager(t.TempDir())

	const n = 15
	ids := make(chan int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := bm.EnableBehavior("alice@s.whatsapp.net", "sales_agent", "test")
			if err != nil {
				t.Errorf("EnableBehavior: %v", err)
				return
			}
			ids <- b.ID
		}()
	}
	wg.Wait()
	close(ids)

	seen := make(map[int]bool)
	for id := range ids {
		if seen[id] {
			t.Fatalf("duplicate behavior ID: %d", id)
		}
		seen[id] = true
	}

	active, err := bm.GetActiveBehaviors("alice@s.whatsapp.net")
	if err != nil || len(active) != n {
		t.Fatalf("expected %d active behaviors, got %d (err=%v)", n, len(active), err)
	}

	if err := bm.DisableBehavior(active[0].ID); err != nil {
		t.Fatalf("DisableBehavior: %v", err)
	}
	after, _ := bm.GetAllActiveBehaviors()
	if len(after) != n-1 {
		t.Fatalf("expected %d remaining behaviors, got %d", n-1, len(after))
	}
}
