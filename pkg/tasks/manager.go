package tasks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"whatsabladerunner/pkg/safety"
)

// Task status constants
const (
	StatusUnconfirmed = "unconfirmed"
	StatusPending     = "pending"
	StatusRunning     = "running"
	StatusPaused      = "paused"
	StatusFinished    = "finished"
	StatusScheduled   = "scheduled"
)

// Task represents a task stored as a JSON file.
type Task struct {
	ID                     int    `json:"id"`
	Objective              string `json:"objective"`
	OriginalOrders         string `json:"original_orders"`
	Contact                string `json:"contact"`
	ChatID                 string `json:"chat_id,omitempty"` // Chat JID where task is active (may differ from Contact for bots)
	Status                 string `json:"status"`
	LastProcessedTimestamp int64  `json:"last_processed_timestamp,omitempty"` // Unix timestamp of last processed message
	ScheduleDatetime       string `json:"schedule_datetime,omitempty"`        // ISO 8601 formatted string (YYYY-MM-DDTHH:MM)
}

// CreateTaskContent represents the content of a create_task action.
type CreateTaskContent struct {
	Objective        string `json:"objective"`
	Contact          string `json:"contact"`
	OriginalOrders   string `json:"original_orders"`
	ScheduleDatetime string `json:"schedule_datetime,omitempty"`
}

// Reporter is an interface for reporting task status changes to the user via a kernel (e.g. Batata).
type Reporter interface {
	ReportTaskDeleted(id int, sendFunc func(string))
	ReportTaskPaused(id int, sendFunc func(string))
	ReportTaskResumed(id int, sendFunc func(string))
}

// TaskManager handles all task file operations with mutex synchronization and atomic writes.
type TaskManager struct {
	mu         sync.Mutex
	TasksDir   string
	DeletedDir string
	Reporter   Reporter
	SendFunc   func(string)
}

// NewTaskManager creates a new TaskManager for the given tasks directory.
func NewTaskManager(tasksDir string) *TaskManager {
	return &TaskManager{
		TasksDir:   tasksDir,
		DeletedDir: filepath.Join(tasksDir, "deleted"),
	}
}

func (tm *TaskManager) getNextIDLocked() (int, error) {
	lastIDPath := filepath.Join(tm.TasksDir, "_last_id")

	if err := os.MkdirAll(tm.TasksDir, 0755); err != nil {
		return 0, fmt.Errorf("failed to create tasks directory: %w", err)
	}

	data, err := os.ReadFile(lastIDPath)
	if err != nil {
		if os.IsNotExist(err) {
			if err := safety.WriteFileAtomic(lastIDPath, []byte("1"), 0600); err != nil {
				return 0, fmt.Errorf("failed to write initial _last_id: %w", err)
			}
			return 1, nil
		}
		return 0, fmt.Errorf("failed to read _last_id: %w", err)
	}

	idStr := strings.TrimSpace(string(data))
	lastID, err := strconv.Atoi(idStr)
	if err != nil {
		return 0, fmt.Errorf("failed to parse _last_id '%s': %w", idStr, err)
	}

	nextID := lastID + 1
	if err := safety.WriteFileAtomic(lastIDPath, []byte(strconv.Itoa(nextID)), 0600); err != nil {
		return 0, fmt.Errorf("failed to update _last_id: %w", err)
	}

	return nextID, nil
}

func (tm *TaskManager) taskPath(id int) string {
	return filepath.Join(tm.TasksDir, fmt.Sprintf("%d.json", id))
}

func (tm *TaskManager) loadTaskLocked(id int) (*Task, error) {
	filePath := tm.taskPath(id)
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to read task %d: %w", id, err)
	}

	var task Task
	if err := json.Unmarshal(data, &task); err != nil {
		return nil, fmt.Errorf("failed to parse task %d: %w", id, err)
	}

	return &task, nil
}

func (tm *TaskManager) saveTaskLocked(task *Task) error {
	data, err := json.MarshalIndent(task, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal task %d: %w", task.ID, err)
	}

	filePath := tm.taskPath(task.ID)
	if err := safety.WriteFileAtomic(filePath, data, 0600); err != nil {
		return fmt.Errorf("failed to write task %d: %w", task.ID, err)
	}

	return nil
}

// LoadActiveTasks loads all tasks with active statuses (unconfirmed, pending, running, paused).
func (tm *TaskManager) LoadActiveTasks() ([]Task, error) {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	entries, err := os.ReadDir(tm.TasksDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Task{}, nil
		}
		return nil, fmt.Errorf("failed to read tasks directory: %w", err)
	}

	var tasks []Task
	activeStatuses := map[string]bool{
		StatusUnconfirmed: true,
		StatusPending:     true,
		StatusRunning:     true,
		StatusPaused:      true,
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") || name == "0_sample.json" {
			continue
		}

		filePath := filepath.Join(tm.TasksDir, name)
		data, err := os.ReadFile(filePath)
		if err != nil {
			fmt.Printf("Warning: failed to read task file %s: %v\n", name, err)
			continue
		}

		var task Task
		if err := json.Unmarshal(data, &task); err != nil {
			fmt.Printf("Warning: failed to parse task file %s: %v\n", name, err)
			continue
		}

		if activeStatuses[task.Status] {
			tasks = append(tasks, task)
		}
	}

	return tasks, nil
}

// LoadAllTasks loads all tasks from TasksDir (regardless of status), sorted by ID descending.
// If includeDeleted is true, it also loads tasks from DeletedDir sorted by ID descending.
func (tm *TaskManager) LoadAllTasks(includeDeleted bool) ([]Task, []Task, error) {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	readDirTasks := func(dir string) ([]Task, error) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				return []Task{}, nil
			}
			return nil, fmt.Errorf("failed to read tasks directory %s: %w", dir, err)
		}

		tasksList := make([]Task, 0, len(entries))
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !strings.HasSuffix(name, ".json") || name == "0_sample.json" {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				continue
			}
			var task Task
			if err := json.Unmarshal(data, &task); err != nil {
				continue
			}
			tasksList = append(tasksList, task)
		}

		sort.Slice(tasksList, func(i, j int) bool {
			return tasksList[i].ID > tasksList[j].ID
		})
		return tasksList, nil
	}

	allTasks, err := readDirTasks(tm.TasksDir)
	if err != nil {
		return nil, nil, err
	}

	var deletedTasks []Task
	if includeDeleted {
		deletedTasks, err = readDirTasks(tm.DeletedDir)
		if err != nil {
			return nil, nil, err
		}
	}

	return allTasks, deletedTasks, nil
}

// LoadTask loads a single task by ID.
func (tm *TaskManager) LoadTask(id int) (*Task, error) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.loadTaskLocked(id)
}

// SaveTask saves a task to its file atomically.
func (tm *TaskManager) SaveTask(task *Task) error {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.saveTaskLocked(task)
}

// CreateTask creates a new task with an auto-incremented ID and unconfirmed status.
func (tm *TaskManager) CreateTask(objective, contact, originalOrders, scheduleDatetime string) (*Task, error) {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	nextID, err := tm.getNextIDLocked()
	if err != nil {
		return nil, fmt.Errorf("failed to get next ID: %w", err)
	}

	task := &Task{
		ID:               nextID,
		Objective:        objective,
		Contact:          contact,
		OriginalOrders:   originalOrders,
		Status:           StatusUnconfirmed,
		ScheduleDatetime: scheduleDatetime,
	}

	if err := tm.saveTaskLocked(task); err != nil {
		return nil, err
	}

	fmt.Printf("[TaskManager] Created task %d: %s (status: %s)\n", task.ID, task.Objective, task.Status)
	return task, nil
}

// DeleteTask moves a task file to the deleted directory.
func (tm *TaskManager) DeleteTask(id int) error {
	tm.mu.Lock()
	srcPath := tm.taskPath(id)
	if _, err := os.Stat(srcPath); os.IsNotExist(err) {
		tm.mu.Unlock()
		return fmt.Errorf("task %d not found", id)
	}

	if err := os.MkdirAll(tm.DeletedDir, 0755); err != nil {
		tm.mu.Unlock()
		return fmt.Errorf("failed to create deleted directory: %w", err)
	}

	dstPath := filepath.Join(tm.DeletedDir, fmt.Sprintf("%d.json", id))
	if err := os.Rename(srcPath, dstPath); err != nil {
		tm.mu.Unlock()
		return fmt.Errorf("failed to move task %d to deleted: %w", id, err)
	}
	reporter := tm.Reporter
	sendFn := tm.SendFunc
	tm.mu.Unlock()

	fmt.Printf("[TaskManager] Deleted task %d (moved to deleted/)\n", id)
	if reporter != nil && sendFn != nil {
		reporter.ReportTaskDeleted(id, sendFn)
	}
	return nil
}

// ConfirmTask changes task status from unconfirmed to pending (or scheduled).
func (tm *TaskManager) ConfirmTask(id int) error {
	_, err := tm.ConfirmTaskAndGet(id)
	return err
}

// ConfirmTaskAndGet changes status from unconfirmed to pending (or scheduled) and returns the task.
func (tm *TaskManager) ConfirmTaskAndGet(id int) (*Task, error) {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	task, err := tm.loadTaskLocked(id)
	if err != nil {
		return nil, err
	}

	if task.Status != StatusUnconfirmed {
		return nil, fmt.Errorf("task %d is not unconfirmed (current status: %s)", id, task.Status)
	}

	if task.ScheduleDatetime != "" {
		t, err := time.ParseInLocation("2006-01-02T15:04", task.ScheduleDatetime, time.Local)
		if err == nil && t.After(time.Now()) {
			task.Status = StatusScheduled
			fmt.Printf("[TaskManager] Task %d scheduled for %s\n", id, task.ScheduleDatetime)
		} else {
			task.Status = StatusPending
		}
	} else {
		task.Status = StatusPending
	}

	if err := tm.saveTaskLocked(task); err != nil {
		return nil, err
	}

	fmt.Printf("[TaskManager] Confirmed task %d: status changed to %s\n", id, task.Status)
	return task, nil
}

// PauseTask changes task status to paused.
func (tm *TaskManager) PauseTask(id int) error {
	tm.mu.Lock()
	task, err := tm.loadTaskLocked(id)
	if err != nil {
		tm.mu.Unlock()
		return err
	}

	if task.Status != StatusRunning && task.Status != StatusPending {
		tm.mu.Unlock()
		return fmt.Errorf("task %d cannot be paused (current status: %s)", id, task.Status)
	}

	task.Status = StatusPaused
	if err := tm.saveTaskLocked(task); err != nil {
		tm.mu.Unlock()
		return err
	}
	reporter := tm.Reporter
	sendFn := tm.SendFunc
	tm.mu.Unlock()

	fmt.Printf("[TaskManager] Paused task %d: status changed to %s\n", id, task.Status)
	if reporter != nil && sendFn != nil {
		reporter.ReportTaskPaused(id, sendFn)
	}
	return nil
}

// ResumeTask changes task status from paused to running.
func (tm *TaskManager) ResumeTask(id int) error {
	tm.mu.Lock()
	task, err := tm.loadTaskLocked(id)
	if err != nil {
		tm.mu.Unlock()
		return err
	}

	if task.Status != StatusPaused {
		tm.mu.Unlock()
		return fmt.Errorf("task %d is not paused (current status: %s)", id, task.Status)
	}

	task.Status = StatusRunning
	if err := tm.saveTaskLocked(task); err != nil {
		tm.mu.Unlock()
		return err
	}
	reporter := tm.Reporter
	sendFn := tm.SendFunc
	tm.mu.Unlock()

	fmt.Printf("[TaskManager] Resumed task %d: status changed to %s\n", id, task.Status)
	if reporter != nil && sendFn != nil {
		reporter.ReportTaskResumed(id, sendFn)
	}
	return nil
}

// GetTaskByContact finds an active (running or pending) task for the given contact or chat ID.
func (tm *TaskManager) GetTaskByContact(contactOrChatID string) (*Task, error) {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	entries, err := os.ReadDir(tm.TasksDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read tasks directory: %w", err)
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") || name == "0_sample.json" {
			continue
		}

		filePath := filepath.Join(tm.TasksDir, name)
		data, err := os.ReadFile(filePath)
		if err != nil {
			continue
		}

		var task Task
		if err := json.Unmarshal(data, &task); err != nil {
			continue
		}

		if (task.Contact == contactOrChatID || task.ChatID == contactOrChatID) && (task.Status == StatusRunning || task.Status == StatusPending) {
			return &task, nil
		}
	}

	return nil, nil
}

// SetTaskRunning changes task status from pending to running.
func (tm *TaskManager) SetTaskRunning(id int) error {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	task, err := tm.loadTaskLocked(id)
	if err != nil {
		return err
	}

	if task.Status != StatusPending {
		if task.Status == StatusRunning {
			return nil
		}
		return fmt.Errorf("task %d is not pending (current status: %s)", id, task.Status)
	}

	task.Status = StatusRunning
	if err := tm.saveTaskLocked(task); err != nil {
		return err
	}

	fmt.Printf("[TaskManager] Task %d now running\n", id)
	return nil
}

// SetTaskChatID sets the chat ID for a task.
func (tm *TaskManager) SetTaskChatID(id int, chatID string) error {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	task, err := tm.loadTaskLocked(id)
	if err != nil {
		return err
	}

	oldChatID := task.ChatID
	task.ChatID = chatID
	if err := tm.saveTaskLocked(task); err != nil {
		return err
	}

	fmt.Printf("[TaskManager] Task %d chat ID updated: '%s' -> '%s'\n", id, oldChatID, chatID)
	return nil
}

// SetTaskProcessedTimestamp updates the last processed timestamp for a task.
func (tm *TaskManager) SetTaskProcessedTimestamp(id int, timestamp int64) error {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	task, err := tm.loadTaskLocked(id)
	if err != nil {
		return err
	}

	task.LastProcessedTimestamp = timestamp
	return tm.saveTaskLocked(task)
}

// CheckScheduledTasks checks for scheduled tasks that are due to start.
func (tm *TaskManager) CheckScheduledTasks() ([]*Task, error) {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	entries, err := os.ReadDir(tm.TasksDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []*Task{}, nil
		}
		return nil, fmt.Errorf("failed to read tasks directory: %w", err)
	}

	var startedTasks []*Task

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") || name == "0_sample.json" {
			continue
		}

		filePath := filepath.Join(tm.TasksDir, name)
		data, err := os.ReadFile(filePath)
		if err != nil {
			continue
		}

		var task Task
		if err := json.Unmarshal(data, &task); err != nil {
			continue
		}

		if task.Status == StatusScheduled && task.ScheduleDatetime != "" {
			t, err := time.ParseInLocation("2006-01-02T15:04", task.ScheduleDatetime, time.Local)
			if err != nil || !t.After(time.Now()) {
				task.Status = StatusPending
				if err := tm.saveTaskLocked(&task); err != nil {
					fmt.Printf("Failed to update scheduled task %d: %v\n", task.ID, err)
					continue
				}
				fmt.Printf("[TaskManager] Scheduled task %d started (due: %s)\n", task.ID, task.ScheduleDatetime)
				taskCopy := task
				startedTasks = append(startedTasks, &taskCopy)
			}
		}
	}

	return startedTasks, nil
}
