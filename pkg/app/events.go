package app

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	waProto "go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"whatsabladerunner/pkg/batata"
	"whatsabladerunner/pkg/behaviors"
	"whatsabladerunner/pkg/buttons"
	"whatsabladerunner/pkg/safety"
	"whatsabladerunner/pkg/tasks"
	"whatsabladerunner/pkg/whatsapp"
	"whatsabladerunner/workflows"
)

// HandleEvent is registered as the whatsmeow event handler.
func (a *App) HandleEvent(evt interface{}) {
	switch v := evt.(type) {
	case *events.Connected:
		a.onWhatsAppConnected()
	case *events.Disconnected:
		a.updateWAHealth(func(h *WhatsAppHealth) {
			if h.AuthState == WAAuthConnected || h.AuthState == WAAuthConnecting {
				h.AuthState = WAAuthDisconnected
			}
			h.LastEvent = "disconnected"
		})
		a.Activity.Publish("whatsapp.disconnected", "", "WhatsApp disconnected", nil)
	case *events.LoggedOut:
		a.handleLoggedOut(v.PermanentDisconnectDescription())
	case *events.ConnectFailure:
		if v.Reason.IsLoggedOut() {
			a.handleLoggedOut(v.PermanentDisconnectDescription())
			return
		}
		desc := v.PermanentDisconnectDescription()
		fmt.Printf("[WhatsApp] Connect failure: %s\n", desc)
		a.updateWAHealth(func(h *WhatsAppHealth) {
			h.AuthState = WAAuthError
			h.LastEvent = "connect_failure"
			h.LastError = desc
			h.Reason = v.Reason.String()
		})
		a.Activity.Publish("whatsapp.auth_error", "", desc, map[string]any{"reason": v.Reason.String()})
	case *events.ClientOutdated:
		desc := "WhatsApp client outdated (405) — upgrade whatsmeow"
		fmt.Printf("[WhatsApp] %s\n", desc)
		a.updateWAHealth(func(h *WhatsAppHealth) {
			h.AuthState = WAAuthClientOutdated
			h.LastEvent = "client_outdated"
			h.LastError = desc
		})
		a.Activity.Publish("whatsapp.auth_error", "", desc, nil)
	case *events.TemporaryBan:
		desc := v.PermanentDisconnectDescription()
		fmt.Printf("[WhatsApp] Temporary ban: %s\n", desc)
		a.updateWAHealth(func(h *WhatsAppHealth) {
			h.AuthState = WAAuthTempBanned
			h.LastEvent = "temporary_ban"
			h.LastError = desc
		})
		a.Activity.Publish("whatsapp.auth_error", "", desc, nil)
	case *events.StreamReplaced:
		desc := "WhatsApp stream replaced by another connection"
		fmt.Printf("[WhatsApp] %s\n", desc)
		a.updateWAHealth(func(h *WhatsAppHealth) {
			h.AuthState = WAAuthStreamReplaced
			h.LastEvent = "stream_replaced"
			h.LastError = desc
		})
		a.Activity.Publish("whatsapp.auth_error", "", desc, nil)
	case *events.StreamError:
		fmt.Printf("[WhatsApp] Stream error: code=%s\n", v.Code)
		a.Activity.Publish("whatsapp.stream_error", "", fmt.Sprintf("WhatsApp stream error: %s", v.Code), map[string]any{"code": v.Code})
	case *events.Message:
		a.spawn("event-message", func(ctx context.Context) {
			a.handleMessage(ctx, v)
		})
	case *events.HistorySync:
		a.handleHistorySync(v)
	}
}

func (a *App) handleMessage(ctx context.Context, v *events.Message) {
	fmt.Println("------------------------------------------------")
	fmt.Printf("Received message ID=%s Chat=%s Sender=%s FromMe=%v\n", v.Info.ID, v.Info.Chat, v.Info.Sender, v.Info.IsFromMe)
	fmt.Println("------------------------------------------------")

	msgText := a.extractMessageText(v)
	isSelfChat := v.Info.IsFromMe && !v.Info.IsGroup && v.Info.Chat.User == v.Info.Sender.User

	if v.Message != nil {
		isMedia := v.Message.ImageMessage != nil ||
			v.Message.VideoMessage != nil ||
			v.Message.AudioMessage != nil ||
			v.Message.DocumentMessage != nil ||
			v.Info.MediaType == "ptt" ||
			v.Info.MediaType == "media"

		var activeTask *tasks.Task
		activeTask, _ = a.Bot.TaskManager.GetTaskByContact(v.Info.Chat.String())
		if activeTask == nil && !v.Info.IsGroup && !v.Info.MessageSource.SenderAlt.IsEmpty() {
			activeTask, _ = a.Bot.TaskManager.GetTaskByContact(v.Info.MessageSource.SenderAlt.String())
		}

		if (isSelfChat || activeTask != nil) && isMedia {
			fmt.Printf("Processing media message (Self: %v, Task: %v)\n", isSelfChat, activeTask != nil)
			if mediaRef := a.processIncomingMedia(ctx, v, isSelfChat); mediaRef != "" {
				if msgText != "" {
					msgText += "\n" + mediaRef
				} else {
					msgText = mediaRef
				}
			}
		}
	}

	if msgText != "" {
		if err := a.History.SaveMessage(v.Info.ID, v.Info.Chat.String(), v.Info.Sender.String(), msgText, v.Info.Timestamp, v.Info.IsFromMe); err != nil {
			fmt.Printf("Failed to save message to history: %v\n", err)
		}
	}
	a.Activity.Publish("message.in", v.Info.Chat.String(), truncatePreview(msgText, 120), map[string]any{
		"sender":       v.Info.Sender.String(),
		"is_from_me":   v.Info.IsFromMe,
		"is_self_chat": isSelfChat,
	})

	if isSelfChat {
		a.handleSelfChat(ctx, v, msgText)
	} else {
		a.handleExternalChat(ctx, v, msgText)
	}
}

func (a *App) extractMessageText(v *events.Message) string {
	if v.Message == nil {
		return ""
	}
	if v.Message.ExtendedTextMessage != nil {
		return v.Message.ExtendedTextMessage.GetText()
	}
	if v.Message.Conversation != nil {
		return v.Message.GetConversation()
	}
	if v.Message.ButtonsMessage != nil {
		bm := v.Message.ButtonsMessage
		msgText := bm.GetContentText()
		if len(bm.Buttons) > 0 {
			msgText += "\n\n[Opciones de respuesta - responder con el buttonID JSON]:"
			for _, btn := range bm.Buttons {
				msgText += fmt.Sprintf("\n- \"%s\" -> buttonID: %s", btn.GetButtonText().GetDisplayText(), btn.GetButtonID())
			}
		}
		a.Buttons.Store(v.Info.Chat.String(), &buttons.ButtonsContext{
			MessageID: v.Info.ID,
			ChatJID:   v.Info.Chat,
			SenderJID: v.Info.Sender,
			SenderAlt: v.Info.MessageSource.SenderAlt,
			Message:   v.Message,
		})
		return msgText
	}
	if v.Message.ListMessage != nil {
		lm := v.Message.ListMessage
		msgText := lm.GetDescription()
		if len(lm.Sections) > 0 {
			msgText += "\n\n[Opciones de lista - responder con el rowID JSON]:"
			for _, section := range lm.Sections {
				for _, row := range section.Rows {
					msgText += fmt.Sprintf("\n- \"%s\" -> rowID: %s", row.GetTitle(), row.GetRowID())
				}
			}
		}
		a.Buttons.Store(v.Info.Chat.String(), &buttons.ButtonsContext{
			MessageID: v.Info.ID,
			ChatJID:   v.Info.Chat,
			SenderJID: v.Info.Sender,
			SenderAlt: v.Info.MessageSource.SenderAlt,
			Message:   v.Message,
		})
		return msgText
	}
	return ""
}

func (a *App) handleSelfChat(ctx context.Context, v *events.Message, msgText string) {
	if msgText == "" {
		return
	}
	if strings.HasPrefix(msgText, BotPrefix) {
		return
	}

	if msgText == "LET IT BE" || strings.HasPrefix(msgText, "LET IT BE ") {
		var withheld *safety.WithheldAction
		var found bool
		if msgText == "LET IT BE" {
			withheld, found = a.Withheld.PopLatest()
		} else {
			idPart := strings.TrimSpace(strings.TrimPrefix(msgText, "LET IT BE "))
			if id, err := strconv.Atoi(idPart); err == nil {
				withheld, found = a.Withheld.PopByID(id)
			}
		}
		if found && withheld != nil && withheld.Replay != nil {
			fmt.Printf("[LET IT BE] Overriding watcher block #%d (%s)\n", withheld.ID, withheld.ActionType)
			a.Activity.Publish("watcher.released", withheld.TargetChatID, fmt.Sprintf("Released action #%d (%s)", withheld.ID, withheld.ActionType), map[string]any{
				"withheld_id": withheld.ID,
				"action_type": withheld.ActionType,
			})
			if err := withheld.Replay(); err != nil {
				fmt.Printf("[LET IT BE] Replay failed: %v\n", err)
			}
			if wa := a.GetWhatsApp(); wa != nil {
				_, _ = whatsapp.SendWithStealth(ctx, wa, v.Info.Chat, &waProto.Message{
					Conversation: proto.String(fmt.Sprintf("[Blady][Watcher] : Action #%d released.", withheld.ID)),
				})
			}
		} else if wa := a.GetWhatsApp(); wa != nil {
			_, _ = whatsapp.SendWithStealth(ctx, wa, v.Info.Chat, &waProto.Message{
				Conversation: proto.String("[Blady][Watcher] : No blocked action to release."),
			})
		}
		return
	}

	chatID := v.Info.Chat.String()
	replyFunc := func(msg string) {
		if wa := a.GetWhatsApp(); wa != nil {
			if _, err := whatsapp.SendWithStealth(ctx, wa, v.Info.Chat, &waProto.Message{
				Conversation: proto.String(msg),
			}); err != nil {
				fmt.Printf("Failed to send Batata message: %v\n", err)
			}
		}
	}
	killFunc := func() {
		fmt.Println("Batata requested kill. Initiating graceful shutdown...")
		a.RequestShutdown()
	}

	if a.Batata.HandleMessage(msgText, v.Info.Sender, v.Info.Chat, replyFunc, killFunc) {
		if a.Batata.GetState() == batata.StateIdle {
			a.ReinitLLM(v.Info.Chat)
		}
		return
	}

	a.ConvManager.StartWorkflow(chatID, func(wfCtx context.Context) {
		sendFunc := func(msg string) {
			if wa := a.GetWhatsApp(); wa != nil {
				resp, err := whatsapp.SendWithStealth(wfCtx, wa, v.Info.Chat, &waProto.Message{
					Conversation: proto.String(msg),
				})
				if err != nil {
					fmt.Printf("Failed to send message: %v\n", err)
				} else if err := a.History.SaveMessage(resp.ID, v.Info.Chat.String(), v.Info.Sender.String(), msg, time.Now(), true); err != nil {
					fmt.Printf("Failed to save bot response to history: %v\n", err)
				}
			}
		}

		sendMasterFunc := func(msg string) {
			if wa := a.GetWhatsApp(); wa != nil {
				targetJID := v.Info.Sender.ToNonAD()
				if _, err := whatsapp.SendWithStealth(wfCtx, wa, targetJID, &waProto.Message{
					Conversation: proto.String(msg),
				}); err != nil {
					fmt.Printf("Failed to send master message: %v\n", err)
				}
			}
		}

		contextMsgs, err := a.History.GetRecentMessages(chatID, 9)
		if err != nil {
			fmt.Printf("Failed to get recent messages: %v\n", err)
			contextMsgs = []string{}
		}

		wf := workflows.NewCommandWorkflowWithBot(a.Bot, sendFunc, sendMasterFunc)
		wf.Run(wfCtx, msgText, contextMsgs)
	})
}

func (a *App) handleExternalChat(ctx context.Context, v *events.Message, msgText string) {
	if v.Info.IsFromMe || msgText == "" || a.Bot == nil {
		return
	}

	chatJID := v.Info.Chat.String()

	// 1. Check for Active Behaviors
	activeBehaviors, err := a.Bot.BehaviorManager.GetActiveBehaviors(chatJID)
	if err == nil && len(activeBehaviors) == 0 && !v.Info.IsGroup && !v.Info.MessageSource.SenderAlt.IsEmpty() {
		activeBehaviors, err = a.Bot.BehaviorManager.GetActiveBehaviors(v.Info.MessageSource.SenderAlt.String())
	}

	if err == nil && len(activeBehaviors) > 0 {
		fmt.Printf("Active behaviors found for %s: %d\n", chatJID, len(activeBehaviors))
		behaviorsCopy := append([]behaviors.Behavior(nil), activeBehaviors...)
		a.spawn("behavior-"+chatJID, func(runCtx context.Context) {
			select {
			case <-time.After(5 * time.Second):
			case <-runCtx.Done():
				return
			}

			lockKey := fmt.Sprintf("behavior:%s", chatJID)
			a.TaskLocks.Lock(lockKey)
			defer a.TaskLocks.Unlock(lockKey)

			contextMsgs, err := a.History.GetRecentMessages(chatJID, 10)
			if err != nil {
				fmt.Printf("Failed to get context for behaviors: %v\n", err)
				return
			}

			latestText := ""
			if len(contextMsgs) > 0 {
				latestText = contextMsgs[len(contextMsgs)-1]
			}

			sendToContact := func(msg string) {
				if wa := a.GetWhatsApp(); wa != nil {
					contactJID, _ := types.ParseJID(chatJID)
					resp, err := whatsapp.SendWithStealth(runCtx, wa, contactJID, &waProto.Message{
						Conversation: proto.String(msg),
					})
					if err != nil {
						fmt.Printf("Failed to send behavior message: %v\n", err)
					} else {
						_ = a.History.SaveMessage(resp.ID, chatJID, "Me", msg, time.Now(), true)
					}
				}
			}

			if _, err := a.Bot.ProcessBehaviors(runCtx, behaviorsCopy, chatJID, latestText, contextMsgs, sendToContact); err != nil {
				fmt.Printf("Behavior processing failed: %v\n", err)
			}
		})
	}

	// 2. Check for Active Task
	task, err := a.Bot.TaskManager.GetTaskByContact(chatJID)
	if err == nil && task == nil && !v.Info.IsGroup && !v.Info.MessageSource.SenderAlt.IsEmpty() {
		task, err = a.Bot.TaskManager.GetTaskByContact(v.Info.MessageSource.SenderAlt.String())
	}
	if err != nil || task == nil {
		return
	}

	fmt.Printf("Active task %d found for chat %s - routing to task mode\n", task.ID, chatJID)
	if task.ChatID != chatJID {
		if err := a.Bot.TaskManager.SetTaskChatID(task.ID, chatJID); err != nil {
			fmt.Printf("Failed to update task chat ID: %v\n", err)
		}
	}

	taskID := task.ID
	chatTarget := v.Info.Chat
	a.spawn(fmt.Sprintf("task-%d", taskID), func(runCtx context.Context) {
		select {
		case <-time.After(5 * time.Second):
		case <-runCtx.Done():
			return
		}

		lockKey := fmt.Sprintf("task:%d", taskID)
		a.TaskLocks.Lock(lockKey)
		defer a.TaskLocks.Unlock(lockKey)

		currentTask, err := a.Bot.TaskManager.LoadTask(taskID)
		if err != nil {
			fmt.Printf("Failed to reload task %d: %v\n", taskID, err)
			return
		}

		newMsgs, maxUnix, err := a.History.GetMessagesSince(chatJID, currentTask.LastProcessedTimestamp)
		if err != nil || len(newMsgs) == 0 {
			return
		}

		combinedMsg := strings.Join(newMsgs, "\n")
		sendToContact, sendButtonResp := a.makeContactSenders(chatTarget, chatJID)

		if _, err := a.Bot.ProcessTask(runCtx, currentTask, combinedMsg, []string{}, sendToContact, sendButtonResp); err != nil {
			fmt.Printf("Task processing failed: %v\n", err)
		}

		if err := a.Bot.TaskManager.SetTaskProcessedTimestamp(taskID, maxUnix); err != nil {
			fmt.Printf("Failed to update task timestamp: %v\n", err)
		}
	})
}

func (a *App) handleHistorySync(v *events.HistorySync) {
	id := v.Data.GetSyncType()
	if id != waHistorySync.HistorySync_FULL && id != waHistorySync.HistorySync_RECENT {
		return
	}

	fmt.Printf("Received History Sync (Type: %s)\n", id)
	for _, conv := range v.Data.GetConversations() {
		chatJID := conv.GetID()
		for _, msg := range conv.GetMessages() {
			ts := time.Unix(int64(msg.GetMessage().GetMessageTimestamp()), 0)
			isFromMe := msg.GetMessage().GetKey().GetFromMe()

			var senderJID string
			if isFromMe {
				senderJID = "Me"
			} else if p := msg.GetMessage().GetKey().GetParticipant(); p != "" {
				senderJID = p
			} else {
				senderJID = chatJID
			}

			waMsg := msg.GetMessage().GetMessage()
			text := ""
			if waMsg != nil {
				if waMsg.ExtendedTextMessage != nil {
					text = waMsg.ExtendedTextMessage.GetText()
				} else if waMsg.Conversation != nil {
					text = waMsg.GetConversation()
				}
			}

			if text != "" {
				msgID := msg.GetMessage().GetKey().GetID()
				if err := a.History.SaveMessage(msgID, chatJID, senderJID, text, ts, isFromMe); err != nil {
					fmt.Printf("Failed to save history sync message: %v\n", err)
				}
			}
		}
	}
	fmt.Println("History Sync processing complete.")
	a.Activity.Publish("history.sync", "", fmt.Sprintf("History sync (%s): %d conversations", id, len(v.Data.GetConversations())), map[string]any{
		"sync_type":     id.String(),
		"conversations": len(v.Data.GetConversations()),
	})
}
