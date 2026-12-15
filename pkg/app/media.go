package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"go.mau.fi/whatsmeow"
	waProto "go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"

	"whatsabladerunner/pkg/history"
	"whatsabladerunner/pkg/llm"
	"whatsabladerunner/pkg/safety"
	"whatsabladerunner/pkg/transcription"
	"whatsabladerunner/pkg/whatsapp"
)

func (a *App) downloadMedia(ctx context.Context, msg *events.Message) ([]byte, string, string, error) {
	wa := a.GetWhatsApp()
	if wa == nil {
		return nil, "", "", fmt.Errorf("whatsapp client not available")
	}
	var (
		data  []byte
		err   error
		ext   string
		mtype string
	)

	if msg.Message.ImageMessage != nil {
		data, err = wa.Download(ctx, msg.Message.ImageMessage)
		ext = "jpg"
		mtype = "image"
	} else if msg.Message.VideoMessage != nil {
		data, err = wa.Download(ctx, msg.Message.VideoMessage)
		ext = "mp4"
		mtype = "video"
	} else if msg.Message.AudioMessage != nil {
		data, err = wa.Download(ctx, msg.Message.AudioMessage)
		ext = "ogg"
		mtype = "audio"
	} else if msg.Message.DocumentMessage != nil {
		data, err = wa.Download(ctx, msg.Message.DocumentMessage)
		mtype = "docs"
		ext = safety.SanitizeMediaExt(msg.Message.DocumentMessage.GetMimetype())
	} else {
		return nil, "", "", fmt.Errorf("unsupported media type")
	}

	if err != nil {
		return nil, "", "", err
	}
	return data, mtype, ext, nil
}

func (a *App) processIncomingMedia(ctx context.Context, v *events.Message, isSelfChat bool) string {
	data, mtype, ext, err := a.downloadMedia(ctx, v)
	if err != nil {
		fmt.Printf("Failed to download media: %v\n", err)
		return ""
	}

	var mimetype string
	if v.Message.ImageMessage != nil {
		mimetype = v.Message.ImageMessage.GetMimetype()
	} else if v.Message.VideoMessage != nil {
		mimetype = v.Message.VideoMessage.GetMimetype()
	} else if v.Message.AudioMessage != nil {
		mimetype = v.Message.AudioMessage.GetMimetype()
	} else if v.Message.DocumentMessage != nil {
		mimetype = v.Message.DocumentMessage.GetMimetype()
	}

	mediaID, err := a.History.SaveMedia(history.MediaInfo{
		MessageID: v.Info.ID,
		ChatJID:   v.Info.Chat.String(),
		SenderJID: v.Info.Sender.String(),
		MediaType: mtype,
		MimeType:  mimetype,
		Filename:  ext,
		Timestamp: v.Info.Timestamp,
	})
	if err != nil {
		fmt.Printf("Failed to save media metadata: %v\n", err)
		return ""
	}

	dir := filepath.Join("plain_media", mtype)
	_ = os.MkdirAll(dir, 0755)
	filePath := filepath.Join(dir, fmt.Sprintf("%d.%s", mediaID, ext))
	if err := os.WriteFile(filePath, data, 0600); err != nil {
		fmt.Printf("Failed to save media file: %v\n", err)
		return ""
	}
	fmt.Printf("Media stored at %s\n", filePath)

	mediaRef := fmt.Sprintf("[Media: %s ID: %d]", mtype, mediaID)

	cfg := a.Batata.GetConfig()
	transcribed := false
	if mtype == "audio" && cfg.TranscriptionServer != "" {
		fmt.Println("Start transcription...")
		if wa := a.GetWhatsApp(); isSelfChat && wa != nil && wa.Store != nil && wa.Store.ID != nil {
			_, _ = whatsapp.SendWithStealth(ctx, wa, wa.Store.ID.ToNonAD(), &waProto.Message{
				Conversation: proto.String("🎙️ Transcribing audio..."),
			})
		}

		transcript, err := transcription.Transcribe(cfg.TranscriptionServer, cfg.TranscriptionServerKey, cfg.TranscriptionModel, data, fmt.Sprintf("%d.%s", mediaID, ext))
		if err != nil {
			fmt.Printf("Transcription failed: %v\n", err)
			if llm.IsAuthError(err) {
				fmt.Printf("[Transcription] DEAD API KEY DETECTED: %v\n", err)
				a.Activity.Publish("transcription.auth_error", v.Info.Chat.String(), "Transcription API token rejected (HTTP 401/403)", nil)
			}
			mediaRef += "\n[Transcription Failed]"
		} else {
			transcribed = true
			fmt.Printf("Transcription success: %s\n", transcript)
			mediaRef += "\n\n[Transcript]:\n" + transcript
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.transcript.txt", mediaID)), []byte(transcript), 0600); err != nil {
				fmt.Printf("Failed to save transcript file: %v\n", err)
			}
		}
	}

	a.Activity.Publish("media.stored", v.Info.Chat.String(), fmt.Sprintf("Stored %s #%d", mtype, mediaID), map[string]any{
		"media_id":    mediaID,
		"media_type":  mtype,
		"transcribed": transcribed,
	})

	if wa := a.GetWhatsApp(); wa != nil && wa.Store != nil && wa.Store.ID != nil {
		selfJID := wa.Store.ID.ToNonAD()
		replyFunc := func(msg string) {
			_, _ = whatsapp.SendWithStealth(ctx, wa, selfJID, &waProto.Message{
				Conversation: proto.String(msg),
			})
		}
		a.Batata.ReportMediaStored(mtype, mediaID, replyFunc)
	}

	return mediaRef
}

// checkMediaAccess ensures media sent to a 3rd party originated in that chat or in master's self-chat.
func (a *App) checkMediaAccess(targetChatID string, mediaID int64) error {
	if a.History == nil {
		return fmt.Errorf("history store not available")
	}
	info, err := a.History.GetMedia(mediaID)
	if err != nil {
		return err
	}
	if info == nil {
		return fmt.Errorf("media %d not found", mediaID)
	}
	if targetChatID == "" || targetChatID == "master" {
		return nil
	}
	if info.ChatJID == targetChatID {
		return nil
	}
	if wa := a.GetWhatsApp(); wa != nil && wa.Store != nil && wa.Store.ID != nil {
		selfJID := wa.Store.ID.ToNonAD().String()
		if info.ChatJID == selfJID {
			return nil
		}
	}
	return fmt.Errorf("media %d belongs to another conversation and cannot be sent to %s", mediaID, targetChatID)
}

func (a *App) SendMedia(chatJID string, mediaID int64) {
	wa := a.GetWhatsApp()
	if wa == nil {
		return
	}

	info, err := a.History.GetMedia(mediaID)
	if err != nil || info == nil {
		fmt.Printf("Failed to get media info for ID %d: %v\n", mediaID, err)
		return
	}

	var target types.JID
	if chatJID == "master" || chatJID == "" {
		if wa.Store == nil || wa.Store.ID == nil {
			return
		}
		target = wa.Store.ID.ToNonAD()
	} else {
		target, err = types.ParseJID(chatJID)
		if err != nil {
			fmt.Printf("Failed to parse JID %s: %v\n", chatJID, err)
			return
		}
	}

	ext := info.Filename
	if ext == "" {
		ext = "bin"
		switch info.MediaType {
		case "image":
			ext = "jpg"
		case "video":
			ext = "mp4"
		case "audio":
			ext = "ogg"
		}
	}

	dir := filepath.Join("plain_media", info.MediaType)
	filePath := filepath.Join(dir, fmt.Sprintf("%d.%s", mediaID, ext))
	data, err := os.ReadFile(filePath)
	if err != nil {
		fmt.Printf("Failed to read media file %s: %v\n", filePath, err)
		return
	}

	var mtype whatsmeow.MediaType
	switch info.MediaType {
	case "image":
		mtype = whatsmeow.MediaImage
	case "video":
		mtype = whatsmeow.MediaVideo
	case "audio":
		mtype = whatsmeow.MediaAudio
	default:
		mtype = whatsmeow.MediaDocument
	}

	resp, err := wa.Upload(a.rootCtx, data, mtype)
	if err != nil {
		fmt.Printf("Failed to upload media: %v\n", err)
		return
	}

	msg := &waProto.Message{}
	switch info.MediaType {
	case "image":
		msg.ImageMessage = &waProto.ImageMessage{
			URL:           proto.String(resp.URL),
			DirectPath:    proto.String(resp.DirectPath),
			MediaKey:      resp.MediaKey,
			Mimetype:      proto.String(info.MimeType),
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(data))),
		}
	case "video":
		msg.VideoMessage = &waProto.VideoMessage{
			URL:           proto.String(resp.URL),
			DirectPath:    proto.String(resp.DirectPath),
			MediaKey:      resp.MediaKey,
			Mimetype:      proto.String(info.MimeType),
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(data))),
		}
	case "audio":
		msg.AudioMessage = &waProto.AudioMessage{
			URL:           proto.String(resp.URL),
			DirectPath:    proto.String(resp.DirectPath),
			MediaKey:      resp.MediaKey,
			Mimetype:      proto.String(info.MimeType),
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(data))),
		}
	default:
		msg.DocumentMessage = &waProto.DocumentMessage{
			URL:           proto.String(resp.URL),
			DirectPath:    proto.String(resp.DirectPath),
			MediaKey:      resp.MediaKey,
			Mimetype:      proto.String(info.MimeType),
			FileEncSHA256: resp.FileEncSHA256,
			FileSHA256:    resp.FileSHA256,
			FileLength:    proto.Uint64(uint64(len(data))),
		}
	}

	_, err = whatsapp.SendWithStealth(a.rootCtx, wa, target, msg)
	if err != nil {
		fmt.Printf("Failed to send media message to %s: %v\n", target, err)
	} else {
		fmt.Printf("Media %d sent to %s\n", mediaID, target)
		a.Activity.Publish("media.sent", target.String(), fmt.Sprintf("Sent media #%d", mediaID), map[string]any{
			"media_id": mediaID,
		})
	}
}
