package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/mdp/qrterminal/v3"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"
	waLog "go.mau.fi/whatsmeow/util/log"

	"whatsabladerunner/pkg/app"
	"whatsabladerunner/pkg/history"
	"whatsabladerunner/pkg/web"
	"whatsabladerunner/pkg/whatsapp"
)

func resolveWebAddr(flagVal string) string {
	addr := strings.TrimSpace(flagVal)
	if addr == "" {
		addr = strings.TrimSpace(os.Getenv("BLADY_WEB_ADDR"))
	}
	if addr == "" {
		return web.DefaultAddr
	}
	switch strings.ToLower(addr) {
	case "off", "false", "0", "none", "disabled":
		return ""
	default:
		return addr
	}
}

func main() {
	webAddrFlag := flag.String("web-addr", "", "Inspector HTTP listen address (default: BLADY_WEB_ADDR or 127.0.0.1:8787; 'off' disables)")
	flag.Parse()

	dbLog := waLog.Stdout("Database", "INFO", true)
	ctx := context.Background()

	container, err := sqlstore.New(ctx, "sqlite3", "file:blady_whatsmeow.db?_foreign_keys=on", dbLog)
	if err != nil {
		panic(err)
	}

	deviceStore, err := container.GetFirstDevice(ctx)
	if err != nil {
		panic(err)
	}

	clientLog := waLog.Stdout("Client", "INFO", true)
	client := whatsmeow.NewClient(deviceStore, clientLog)

	historyStore, err := history.New("history.db")
	if err != nil {
		panic(err)
	}

	application := app.New(client, historyStore, "config")
	client.AddEventHandler(application.HandleEvent)

	// Configure browser signature to avoid fingerprinting
	var seed string
	if deviceStore.ID != nil {
		seed = deviceStore.ID.User
	}
	sig := whatsapp.GetSignatureForSeed(seed)
	whatsapp.ApplySignature(sig)
	sigSummary := fmt.Sprintf("%s on %s", sig.PlatformType.String(), sig.OS)
	application.SetBrowserSignature(sigSummary)
	fmt.Printf("Using browser signature: %s\n", sigSummary)

	var webServer *web.Server
	if webAddr := resolveWebAddr(*webAddrFlag); webAddr != "" {
		webServer = web.NewServer(application, web.Config{
			Addr:  webAddr,
			Token: os.Getenv("BLADY_WEB_TOKEN"),
		})
		if err := webServer.Start(); err != nil {
			fmt.Printf("[Web] Failed to start inspector server: %v\n", err)
			webServer = nil
		}
	}

	if client.Store.ID == nil {
		fmt.Println("No ID stored, new login")
		qrChan, _ := client.GetQRChannel(ctx)
		if err := client.Connect(); err != nil {
			panic(err)
		}
		for evt := range qrChan {
			if evt.Event == "code" {
				qrterminal.GenerateHalfBlock(evt.Code, qrterminal.L, os.Stdout)
			} else {
				fmt.Println("Login event:", evt.Event)
			}
		}
	} else {
		if err := client.Connect(); err != nil {
			panic(err)
		}
	}

	application.StartPostConnectSetup()
	application.StartScheduledTasksTicker()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	select {
	case <-sigCh:
		fmt.Println("Signal received, shutting down gracefully...")
	case <-application.Done():
		fmt.Println("Shutdown requested, draining...")
	}

	if webServer != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := webServer.Shutdown(shutdownCtx); err != nil {
			fmt.Printf("[Web] Inspector shutdown error: %v\n", err)
		}
		cancel()
	}

	application.Shutdown(10 * time.Second)
}
