package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"github.com/mdp/qrterminal/v3"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"
	waLog "go.mau.fi/whatsmeow/util/log"

	"whatsabladerunner/pkg/app"
	"whatsabladerunner/pkg/history"
	"whatsabladerunner/pkg/whatsapp"
)

func main() {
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
	fmt.Printf("Using browser signature: %s on %s\n", sig.PlatformType.String(), sig.OS)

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

	application.Shutdown(10 * time.Second)
}
