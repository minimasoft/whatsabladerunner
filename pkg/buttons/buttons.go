package buttons

import (
	"context"
	"encoding/base64"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	waAdv "go.mau.fi/whatsmeow/proto/waAdv"
	waProto "go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"whatsabladerunner/pkg/whatsapp"
)

// ButtonsContext stores the context needed for button responses
type ButtonsContext struct {
	MessageID string
	ChatJID   types.JID // The origin chat (LID or Group or PN)
	SenderJID types.JID // The actual sender (LID or PN)
	SenderAlt types.JID // The alternative JID (PN if Sender is LID)
	Message   *waProto.Message
}

type Manager struct {
	mu           sync.RWMutex
	lastMessages map[string]*ButtonsContext
}

func NewManager() *Manager {
	return &Manager{
		lastMessages: make(map[string]*ButtonsContext),
	}
}

func (m *Manager) Store(chatJID string, ctx *ButtonsContext) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lastMessages == nil {
		m.lastMessages = make(map[string]*ButtonsContext)
	}
	m.lastMessages[chatJID] = ctx
}

func (m *Manager) Get(chatJID string) *ButtonsContext {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.lastMessages == nil {
		return nil
	}
	return m.lastMessages[chatJID]
}

// ButtonOption represents a single interactive button or list row option.
type ButtonOption struct {
	DisplayText string `json:"display_text"`
	ID          string `json:"id"`
}

// ButtonContextSummary is a read-only summary of stored interactive options for a chat.
type ButtonContextSummary struct {
	ChatJID    string         `json:"chat_jid"`
	MessageID  string         `json:"message_id"`
	SenderJID  string         `json:"sender_jid"`
	Kind       string         `json:"kind"`
	PromptText string         `json:"prompt_text"`
	Options    []ButtonOption `json:"options"`
}

func summarizeButtonsContext(chatJID string, ctx *ButtonsContext) ButtonContextSummary {
	summary := ButtonContextSummary{
		ChatJID:   chatJID,
		MessageID: ctx.MessageID,
		SenderJID: ctx.SenderJID.String(),
		Options:   []ButtonOption{},
	}
	if ctx.Message == nil {
		return summary
	}
	if ctx.Message.ButtonsMessage != nil {
		bm := ctx.Message.ButtonsMessage
		summary.Kind = "buttons"
		summary.PromptText = bm.GetContentText()
		for _, btn := range bm.Buttons {
			summary.Options = append(summary.Options, ButtonOption{
				DisplayText: btn.GetButtonText().GetDisplayText(),
				ID:          btn.GetButtonID(),
			})
		}
	} else if ctx.Message.ListMessage != nil {
		lm := ctx.Message.ListMessage
		summary.Kind = "list"
		summary.PromptText = lm.GetDescription()
		for _, section := range lm.Sections {
			for _, row := range section.Rows {
				summary.Options = append(summary.Options, ButtonOption{
					DisplayText: row.GetTitle(),
					ID:          row.GetRowID(),
				})
			}
		}
	}
	return summary
}

// Snapshot returns summaries of all stored interactive button/list contexts, sorted by ChatJID.
func (m *Manager) Snapshot() []ButtonContextSummary {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]ButtonContextSummary, 0, len(m.lastMessages))
	for chatJID, ctx := range m.lastMessages {
		if ctx == nil {
			continue
		}
		out = append(out, summarizeButtonsContext(chatJID, ctx))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].ChatJID < out[j].ChatJID
	})
	return out
}

// SummaryForChat returns the stored button context summary for a specific chat, or nil.
func (m *Manager) SummaryForChat(chatJID string) *ButtonContextSummary {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.lastMessages == nil {
		return nil
	}
	ctx, ok := m.lastMessages[chatJID]
	if !ok || ctx == nil {
		return nil
	}
	summary := summarizeButtonsContext(chatJID, ctx)
	return &summary
}

func (m *Manager) Resolve(chatJID string, text string) (resolvedDisplayText, resolvedButtonID string, found bool) {
	btnCtx := m.Get(chatJID)
	if btnCtx == nil || btnCtx.Message == nil {
		return "", "", false
	}
	if btnCtx.Message.ButtonsMessage != nil {
		for _, btn := range btnCtx.Message.ButtonsMessage.Buttons {
			displayText := btn.GetButtonText().GetDisplayText()
			if displayText != "" && strings.EqualFold(strings.TrimSpace(displayText), strings.TrimSpace(text)) {
				return displayText, btn.GetButtonID(), true
			}
		}
	} else if btnCtx.Message.ListMessage != nil {
		for _, section := range btnCtx.Message.ListMessage.Sections {
			for _, row := range section.Rows {
				title := row.GetTitle()
				if title != "" && strings.EqualFold(strings.TrimSpace(title), strings.TrimSpace(text)) {
					return title, row.GetRowID(), true
				}
			}
		}
	}
	return "", "", false
}

func (m *Manager) SendResponse(ctx context.Context, client *whatsmeow.Client, chatJID string, displayText, buttonID string) (string, error) {
	btnCtx := m.Get(chatJID)
	if btnCtx == nil {
		return "", fmt.Errorf("no buttons context found for chat %s", chatJID)
	}

	cleanQuote := getCleanQuotedMessage(btnCtx.Message)
	cleanQuote.MessageContextInfo = &waProto.MessageContextInfo{}

	var hash []byte
	var ts uint64 = uint64(time.Now().Unix())
	if btnCtx.Message.MessageContextInfo != nil && btnCtx.Message.MessageContextInfo.DeviceListMetadata != nil {
		hash = btnCtx.Message.MessageContextInfo.DeviceListMetadata.RecipientKeyHash
		if btnCtx.Message.MessageContextInfo.DeviceListMetadata.RecipientTimestamp != nil {
			ts = *btnCtx.Message.MessageContextInfo.DeviceListMetadata.RecipientTimestamp
		}
	}

	partPN := btnCtx.SenderAlt.ToNonAD().String()
	if btnCtx.SenderAlt.IsEmpty() {
		partPN = btnCtx.SenderJID.ToNonAD().String()
	}

	target := btnCtx.ChatJID

	protoMsg := &waProto.Message{
		// Conversation: proto.String("\t\t\t\t\t\t\t\t\t\t"), // REMOVED: Suspicious fingerprint
		MessageContextInfo: &waProto.MessageContextInfo{
			DeviceListMetadataVersion: proto.Int32(2),
			DeviceListMetadata: &waProto.DeviceListMetadata{
				SenderKeyHash:       hash,
				SenderTimestamp:     proto.Uint64(ts),
				SenderAccountType:   waAdv.ADVEncryptionType_E2EE.Enum(),
				ReceiverAccountType: waAdv.ADVEncryptionType_E2EE.Enum(),
			},
		},
		ButtonsResponseMessage: &waProto.ButtonsResponseMessage{
			SelectedButtonID: proto.String(buttonID),
			Response: &waProto.ButtonsResponseMessage_SelectedDisplayText{
				SelectedDisplayText: displayText,
			},
			ContextInfo: &waProto.ContextInfo{
				StanzaID:      proto.String(btnCtx.MessageID),
				Participant:   proto.String(partPN),
				QuotedMessage: cleanQuote,
			},
			Type: waProto.ButtonsResponseMessage_DISPLAY_TEXT.Enum(),
		},
	}

	marshaled, _ := proto.Marshal(protoMsg)
	fmt.Printf("[ButtonResponse] Proto Base64 Mirror V4: %s\n", base64.StdEncoding.EncodeToString(marshaled))
	fmt.Printf("[ButtonResponse] Sending Mirror Response (V4): Dest=%s, Part=%s, StanzaID=%s\n",
		target, partPN, btnCtx.MessageID)

	resp, err := whatsapp.SendWithStealth(ctx, client, target, protoMsg)
	if err != nil {
		fmt.Printf("[ButtonResponse] Failed with Dest=%s: %v\n", target, err)
		if target.String() != btnCtx.SenderAlt.String() && !btnCtx.SenderAlt.IsEmpty() {
			targetPN := btnCtx.SenderAlt
			fmt.Printf("[ButtonResponse] Retry with Dest=PN: %s\n", targetPN)
			resp, err = whatsapp.SendWithStealth(ctx, client, targetPN, protoMsg)
			if err != nil {
				return "", fmt.Errorf("failed after PN retry: %w", err)
			}
			return resp.ID, nil
		}
		return "", err
	}

	return resp.ID, nil
}

// Helper to strip metadata from quoted messages
func getCleanQuotedMessage(orig *waProto.Message) *waProto.Message {
	if orig == nil {
		return nil
	}
	clean := &waProto.Message{}
	// Copy only content fields, ignore transport metadata or context info wrapper
	if orig.Conversation != nil {
		clean.Conversation = orig.Conversation
	}
	if orig.ExtendedTextMessage != nil {
		clean.ExtendedTextMessage = &waProto.ExtendedTextMessage{
			Text: orig.ExtendedTextMessage.Text,
			// Ignore ContextInfo, PreviewType, etc.
		}
	}
	if orig.ButtonsMessage != nil {
		// Deep copy ButtonsMessage content, EXCLUDING ContextInfo
		bm := orig.ButtonsMessage
		clean.ButtonsMessage = &waProto.ButtonsMessage{
			ContentText: bm.ContentText,
			FooterText:  bm.FooterText,
			Buttons:     bm.Buttons, // Buttons themselves are simple structs usually
			HeaderType:  bm.HeaderType,
			// explicit: ContextInfo: nil
		}
	}
	if orig.ListMessage != nil {
		lm := orig.ListMessage
		clean.ListMessage = &waProto.ListMessage{
			Title:       lm.Title,
			Description: lm.Description,
			ButtonText:  lm.ButtonText,
			ListType:    lm.ListType,
			Sections:    lm.Sections,
			FooterText:  lm.FooterText,
			// explicit: ContextInfo: nil
		}
	}
	// ... (other types simplified for now, focusing on text/buttons/list)

	// Ensure MessageContextInfo is nil or empty to avoid 479 on re-send
	return clean
}
