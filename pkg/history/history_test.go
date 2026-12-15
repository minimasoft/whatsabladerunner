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
}
