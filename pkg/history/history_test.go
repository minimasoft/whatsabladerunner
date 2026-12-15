package history

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestHistoryStore_MessagesMediaAndConcurrency(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "history.db")
	store, err := New(dbPath)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer store.Close()

	base := time.Now().Truncate(time.Second)
	var wg sync.WaitGroup
	for i := 0; i < 15; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if err := store.SaveMessage(fmt.Sprintf("m-%d", idx), "chat@s.whatsapp.net", "user", fmt.Sprintf("msg %d", idx), base.Add(time.Duration(idx)*time.Second), false); err != nil {
				t.Errorf("SaveMessage: %v", err)
			}
		}(i)
	}
	wg.Wait()

	recent, err := store.GetRecentMessages("chat@s.whatsapp.net", 5)
	if err != nil || len(recent) != 5 {
		t.Fatalf("expected 5 recent messages, got %d (err=%v)", len(recent), err)
	}

	sinceMsgs, maxUnix, err := store.GetMessagesSince("chat@s.whatsapp.net", base.Add(10*time.Second).Unix())
	if err != nil || len(sinceMsgs) != 4 || maxUnix <= base.Add(10*time.Second).Unix() {
		t.Fatalf("unexpected GetMessagesSince: len=%d maxUnix=%d err=%v", len(sinceMsgs), maxUnix, err)
	}

	mediaID, err := store.SaveMedia(MediaInfo{
		MessageID: "media-1",
		ChatJID:   "chat@s.whatsapp.net",
		SenderJID: "user",
		MediaType: "image",
		MimeType:  "image/jpeg",
		Filename:  "jpg",
		Timestamp: base,
	})
	if err != nil || mediaID <= 0 {
		t.Fatalf("SaveMedia: id=%d err=%v", mediaID, err)
	}

	got, err := store.GetMedia(mediaID)
	if err != nil || got == nil || got.Filename != "jpg" {
		t.Fatalf("GetMedia: got=%+v err=%v", got, err)
	}

	stats, err := store.GetStats()
	if err != nil {
		t.Fatalf("GetStats: %v", err)
	}
	if stats.TotalMessages != 15 || stats.TotalChats != 1 || stats.TotalMedia != 1 || stats.NewestMessageAt == nil {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	chats, err := store.ListChats("chat@", 10)
	if err != nil || len(chats) != 1 || chats[0].MessageCount != 15 || chats[0].MediaCount != 1 {
		t.Fatalf("unexpected ListChats: %+v err=%v", chats, err)
	}

	msgs, err := store.GetChatMessages("chat@s.whatsapp.net", 5, 0, "")
	if err != nil || len(msgs) != 5 {
		t.Fatalf("GetChatMessages: len=%d err=%v", len(msgs), err)
	}
	if msgs[0].Timestamp.After(msgs[len(msgs)-1].Timestamp) {
		t.Fatalf("expected chronological order")
	}

	older, err := store.GetChatMessages("chat@s.whatsapp.net", 5, msgs[0].ID, "")
	if err != nil || len(older) != 5 {
		t.Fatalf("GetChatMessages(beforeID): len=%d err=%v", len(older), err)
	}

	mediaList, err := store.ListMedia("chat@s.whatsapp.net", "image", 10)
	if err != nil || len(mediaList) != 1 {
		t.Fatalf("ListMedia: %+v err=%v", mediaList, err)
	}
}
