package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	waProto "go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"whatsabladerunner/pkg/tasks"
	"whatsabladerunner/pkg/whatsapp"
)

func (a *App) makeContactSenders(contactJID types.JID, chatID string) (func(string), func(string, string)) {
	sendToContact := func(msg string) {
		if wa := a.GetWhatsApp(); wa != nil {
			resp, err := whatsapp.SendWithStealth(a.rootCtx, wa, contactJID, &waProto.Message{
				Conversation: proto.String(msg),
			})
			if err != nil {
				fmt.Printf("Failed to send task message: %v\n", err)
			} else if err := a.History.SaveMessage(resp.ID, chatID, "Me", msg, time.Now(), true); err != nil {
				fmt.Printf("Failed to save task response to history: %v\n", err)
			}
		}
	}

	sendButtonResponse := func(displayText, buttonID string) {
		if wa := a.GetWhatsApp(); wa != nil {
			if buttonID == "" {
				if rd, rb, found := a.Buttons.Resolve(chatID, displayText); found {
					displayText = rd
					buttonID = rb
				}
			}
			msgID, err := a.Buttons.SendResponse(a.rootCtx, wa, chatID, displayText, buttonID)
			if err != nil {
				fmt.Printf("[ButtonResponse] Failed (Task), falling back to text: %v\n", err)
				_, _ = whatsapp.SendWithStealth(a.rootCtx, wa, contactJID, &waProto.Message{Conversation: proto.String(displayText)})
			} else {
				_ = a.History.SaveMessage(msgID, chatID, "Me", displayText, time.Now(), true)
			}
		}
	}

	return sendToContact, sendButtonResponse
}

func (a *App) StartTask(task *tasks.Task) {
	fmt.Printf("[TaskManager] Starting task %d for contact %s\n", task.ID, task.Contact)
	a.Activity.Publish("task.started", task.Contact, fmt.Sprintf("Started task #%d: %s", task.ID, truncatePreview(task.Objective, 100)), map[string]any{
		"task_id": task.ID,
	})

	contactJID, err := types.ParseJID(task.Contact)
	if err != nil {
		fmt.Printf("Failed to parse contact JID %s: %v\n", task.Contact, err)
		return
	}

	if err := a.Bot.TaskManager.SetTaskChatID(task.ID, task.Contact); err != nil {
		fmt.Printf("Failed to set task chat ID: %v\n", err)
	}

	contextMsgs, err := a.History.GetRecentMessages(task.Contact, 9)
	if err != nil {
		fmt.Printf("Failed to get context for task contact: %v\n", err)
		contextMsgs = []string{}
	}

	sendToContact, sendButtonResponse := a.makeContactSenders(contactJID, task.Contact)

	a.spawn(fmt.Sprintf("start-task-%d", task.ID), func(ctx context.Context) {
		if _, err := a.Bot.ProcessTask(ctx, task, "", contextMsgs, sendToContact, sendButtonResponse); err != nil {
			fmt.Printf("Task initial processing failed: %v\n", err)
		}
	})
}

func (a *App) ResumeTask(task *tasks.Task) {
	fmt.Printf("[TaskManager] Resuming task %d for contact %s\n", task.ID, task.Contact)
	a.Activity.Publish("task.resumed", task.Contact, fmt.Sprintf("Resumed task #%d: %s", task.ID, truncatePreview(task.Objective, 100)), map[string]any{
		"task_id": task.ID,
	})

	contactJID, err := types.ParseJID(task.Contact)
	if err != nil {
		fmt.Printf("Failed to parse contact JID %s: %v\n", task.Contact, err)
		return
	}

	chatID := task.Contact
	if task.ChatID != "" {
		chatID = task.ChatID
	}

	sendToContact, sendButtonResponse := a.makeContactSenders(contactJID, chatID)

	a.spawn(fmt.Sprintf("resume-task-%d", task.ID), func(ctx context.Context) {
		lockKey := fmt.Sprintf("task:%d", task.ID)
		a.TaskLocks.Lock(lockKey)
		defer a.TaskLocks.Unlock(lockKey)

		currentTask, err := a.Bot.TaskManager.LoadTask(task.ID)
		if err != nil {
			fmt.Printf("Failed to reload task %d: %v\n", task.ID, err)
			return
		}

		newMsgs, maxUnix, err := a.History.GetMessagesSince(chatID, currentTask.LastProcessedTimestamp)
		if err != nil {
			fmt.Printf("Failed to get pending messages for task %d: %v\n", task.ID, err)
			return
		}

		combinedMsg := strings.Join(newMsgs, "\n")
		if combinedMsg != "" {
			combinedMsg += "\n"
		}
		combinedMsg += "[task resumed]"

		fmt.Printf("Task %d: Resumed with %d new messages and trigger marker.\n", task.ID, len(newMsgs))

		if _, err := a.Bot.ProcessTask(ctx, currentTask, combinedMsg, []string{}, sendToContact, sendButtonResponse); err != nil {
			fmt.Printf("Task resumption processing failed: %v\n", err)
		}

		if err := a.Bot.TaskManager.SetTaskProcessedTimestamp(task.ID, maxUnix); err != nil {
			fmt.Printf("Failed to update task timestamp: %v\n", err)
		}
	})
}

// StartScheduledTasksTicker periodically starts due scheduled tasks until shutdown.
func (a *App) StartScheduledTasksTicker() {
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()

		fmt.Println("Starting scheduled tasks ticker...")

		for {
			select {
			case <-a.rootCtx.Done():
				return
			case <-ticker.C:
				if a.Bot != nil && a.Bot.TaskManager != nil {
					startedTasks, err := a.Bot.TaskManager.CheckScheduledTasks()
					if err != nil {
						fmt.Printf("Error checking scheduled tasks: %v\n", err)
						continue
					}
					for _, task := range startedTasks {
						if a.Bot.StartTaskCallback != nil {
							a.Bot.StartTaskCallback(task)
						}
					}
				}
			}
		}
	}()
}
