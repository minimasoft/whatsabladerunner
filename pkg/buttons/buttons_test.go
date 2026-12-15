package buttons

import (
	"fmt"
	"sync"
	"testing"

	waProto "go.mau.fi/whatsmeow/proto/waE2E"
	"google.golang.org/protobuf/proto"
)

func TestManager_ResolveNilSafeAndConcurrent(t *testing.T) {
	m := NewManager()

	// Button with nil ButtonID must not panic
	m.Store("chat1", &ButtonsContext{
		MessageID: "id1",
		Message: &waProto.Message{
			ButtonsMessage: &waProto.ButtonsMessage{
				Buttons: []*waProto.ButtonsMessage_Button{
					{
						ButtonText: &waProto.ButtonsMessage_Button_ButtonText{
							DisplayText: proto.String("Confirm"),
						},
						ButtonID: nil,
					},
				},
			},
		},
	})

	disp, btnID, found := m.Resolve("chat1", "confirm")
	if !found || disp != "Confirm" || btnID != "" {
		t.Fatalf("unexpected Resolve: disp=%q id=%q found=%v", disp, btnID, found)
	}

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(2)
		go func(idx int) {
			defer wg.Done()
			m.Store(fmt.Sprintf("chat-%d", idx%4), &ButtonsContext{MessageID: fmt.Sprintf("m-%d", idx)})
		}(i)
		go func(idx int) {
			defer wg.Done()
			_ = m.Get(fmt.Sprintf("chat-%d", idx%4))
		}(i)
	}
	wg.Wait()
}
