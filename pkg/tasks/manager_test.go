package tasks

import (
	"sync"
	"testing"
)

func TestTaskManager_Lifecycle(t *testing.T) {
	tm := NewTaskManager(t.TempDir())

	task, err := tm.CreateTask("book table", "alice@s.whatsapp.net", "book for 2", "")
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if task.ID != 1 || task.Status != StatusUnconfirmed {
		t.Fatalf("unexpected task: %+v", task)
	}

	if err := tm.ConfirmTask(task.ID); err != nil {
		t.Fatalf("ConfirmTask: %v", err)
	}
	if err := tm.SetTaskRunning(task.ID); err != nil {
		t.Fatalf("SetTaskRunning: %v", err)
	}
	found, err := tm.GetTaskByContact("alice@s.whatsapp.net")
	if err != nil || found == nil || found.ID != task.ID {
		t.Fatalf("GetTaskByContact failed: found=%+v err=%v", found, err)
	}

	if err := tm.PauseTask(task.ID); err != nil {
		t.Fatalf("PauseTask: %v", err)
	}
	if err := tm.ResumeTask(task.ID); err != nil {
		t.Fatalf("ResumeTask: %v", err)
	}
	if err := tm.DeleteTask(task.ID); err != nil {
		t.Fatalf("DeleteTask: %v", err)
	}
	if _, err := tm.LoadTask(task.ID); err == nil {
		t.Fatal("expected deleted task to not be found")
	}
}

func TestTaskManager_ConcurrentCreateTask(t *testing.T) {
	tm := NewTaskManager(t.TempDir())
	const n = 20
	ids := make(chan int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			task, err := tm.CreateTask("obj", "c@s.whatsapp.net", "orders", "")
			if err != nil {
				t.Errorf("CreateTask: %v", err)
				return
			}
			ids <- task.ID
		}()
	}
	wg.Wait()
	close(ids)

	seen := make(map[int]bool)
	for id := range ids {
		if seen[id] {
			t.Fatalf("duplicate task ID generated: %d", id)
		}
		seen[id] = true
	}
	if len(seen) != n {
		t.Fatalf("expected %d unique IDs, got %d", n, len(seen))
	}
}
