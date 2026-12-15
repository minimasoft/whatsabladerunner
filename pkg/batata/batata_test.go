package batata

import (
	"os"
	"sync"
	"testing"

	"go.mau.fi/whatsmeow/types"
)

func TestLanguagePromptName(t *testing.T) {
	if got := LangSpanish.PromptName(); got != "Spanish" {
		t.Fatalf("expected Spanish, got %q", got)
	}
	if got := LangEnglish.PromptName(); got != "English" {
		t.Fatalf("expected English, got %q", got)
	}
	if got := Language(999).PromptName(); got != "English" {
		t.Fatalf("expected fallback English, got %q", got)
	}
}

func TestKernel_SavePermissionsAndConcurrency(t *testing.T) {
	k := NewKernel(t.TempDir())
	k.Config.BrainProvider = "ollama"
	if err := k.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	info, err := os.Stat(k.ConfigPath)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Fatalf("expected 0600 permissions on batata.json, got %o", perm)
	}

	selfJID := types.NewJID("12345", types.DefaultUserServer)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = k.GetState()
			_ = k.GetConfig()
		}()
		go func() {
			defer wg.Done()
			k.HandleMessage("Batata help", selfJID, selfJID, func(string) {}, func() {})
		}()
	}
	wg.Wait()
}

func TestKernel_LegacyOllamaMigration(t *testing.T) {
	dir := t.TempDir()
	k := NewKernel(dir)
	legacy := `{"language":2,"ollama_host":"http://localhost","ollama_port":"11434","ollama_model":"qwen3:8b","brain_provider":"ollama"}`
	if err := os.WriteFile(k.ConfigPath, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	if err := k.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	cfg := k.GetConfig()
	if cfg.BrainProvider != "openai" || cfg.OpenAIBaseURL != "http://localhost:11434/v1" || cfg.OpenAIModel != "qwen3:8b" {
		t.Fatalf("unexpected migrated config: %+v", cfg)
	}
}
