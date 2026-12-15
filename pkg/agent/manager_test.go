package agent

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestConversationManager_CancelAndCleanup(t *testing.T) {
	cm := NewConversationManager()

	firstCancelled := make(chan struct{})
	secondDone := make(chan struct{})

	cm.StartWorkflow("chat1", func(ctx context.Context) {
		<-ctx.Done()
		close(firstCancelled)
	})

	cm.StartWorkflow("chat1", func(ctx context.Context) {
		close(secondDone)
	})

	select {
	case <-firstCancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("first workflow was not cancelled when second started")
	}

	select {
	case <-secondDone:
	case <-time.After(2 * time.Second):
		t.Fatal("second workflow did not finish")
	}

	// Wait briefly for defer cleanup
	deadline := time.Now().Add(2 * time.Second)
	for cm.ActiveCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := cm.ActiveCount(); got != 0 {
		t.Fatalf("expected 0 active workflows after completion, got %d", got)
	}

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cm.StartWorkflow("shared", func(ctx context.Context) {
				select {
				case <-ctx.Done():
				case <-time.After(20 * time.Millisecond):
				}
			})
		}()
	}
	wg.Wait()
	cm.CancelAll()
}
