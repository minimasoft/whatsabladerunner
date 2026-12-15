package app

import (
	"fmt"
	"os"
	"time"

	"github.com/mdp/qrterminal/v3"
	"go.mau.fi/whatsmeow"
)

// GetWhatsApp returns the active whatsmeow client safely.
func (a *App) GetWhatsApp() *whatsmeow.Client {
	a.waMu.RLock()
	defer a.waMu.RUnlock()
	return a.WhatsApp
}

// SetWhatsApp atomically replaces the active whatsmeow client.
func (a *App) SetWhatsApp(c *whatsmeow.Client) {
	a.waMu.Lock()
	defer a.waMu.Unlock()
	a.WhatsApp = c
}

// SetClientFactory configures the factory used to create a fresh whatsmeow.Client
// when recovering from a dead/logged-out WhatsApp session.
func (a *App) SetClientFactory(fn func() (*whatsmeow.Client, error)) {
	a.waMu.Lock()
	defer a.waMu.Unlock()
	a.newClientFactory = fn
}

func (a *App) getClientFactory() func() (*whatsmeow.Client, error) {
	a.waMu.RLock()
	defer a.waMu.RUnlock()
	return a.newClientFactory
}

// StartWhatsAppSession connects the WhatsApp client or launches non-blocking QR pairing
// if no stored device ID exists.
func (a *App) StartWhatsAppSession() error {
	client := a.GetWhatsApp()
	if client == nil {
		return nil
	}

	if client.Store == nil || client.Store.ID == nil {
		fmt.Println("[WhatsApp] No stored session found, starting QR login...")
		a.updateWAHealth(func(h *WhatsAppHealth) {
			h.AuthState = WAAuthQRRequired
			h.LastEvent = "no_session"
			h.LastError = ""
		})
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			a.runQRPairingLoop(client)
		}()
		return nil
	}

	a.updateWAHealth(func(h *WhatsAppHealth) {
		h.AuthState = WAAuthConnecting
		h.LastEvent = "connecting"
		h.LastError = ""
	})
	if err := client.Connect(); err != nil {
		a.updateWAHealth(func(h *WhatsAppHealth) {
			h.AuthState = WAAuthError
			h.LastEvent = "connect_error"
			h.LastError = err.Error()
		})
		return err
	}
	return nil
}

func (a *App) onWhatsAppConnected() {
	a.updateWAHealth(func(h *WhatsAppHealth) {
		h.AuthState = WAAuthConnected
		h.LastEvent = "connected"
		h.LastError = ""
		h.Reason = ""
		h.QRAvailable = false
		h.QRCode = ""
		h.QRExpiresAt = nil
	})
	a.Activity.Publish("whatsapp.connected", "", "WhatsApp connected", nil)

	a.repairMu.Lock()
	alreadyRan := a.postConnectDone
	a.postConnectDone = true
	a.repairMu.Unlock()

	if !alreadyRan {
		a.StartPostConnectSetup()
	}
}

func (a *App) handleLoggedOut(reason string) {
	a.repairMu.Lock()
	if a.repairing {
		a.repairMu.Unlock()
		return
	}
	a.repairing = true
	a.postConnectDone = false
	a.repairMu.Unlock()

	fmt.Printf("[WhatsApp] Session logged out / token dead (%s). Clearing dead device and starting fresh QR login...\n", reason)
	a.updateWAHealth(func(h *WhatsAppHealth) {
		h.AuthState = WAAuthLoggedOut
		h.LastEvent = "logged_out"
		h.LastError = reason
		h.Reason = reason
		h.QRAvailable = false
		h.QRCode = ""
		h.QRExpiresAt = nil
	})
	a.Activity.Publish("whatsapp.logged_out", "", fmt.Sprintf("WhatsApp session logged out (%s); starting fresh QR login", reason), map[string]any{
		"reason": reason,
	})

	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer func() {
			a.repairMu.Lock()
			a.repairing = false
			a.repairMu.Unlock()
		}()

		old := a.GetWhatsApp()
		if old != nil {
			old.RemoveEventHandlers()
			old.Disconnect()
			if old.Store != nil && !old.Store.Deleted {
				if err := old.Store.Delete(a.rootCtx); err != nil {
					fmt.Printf("[WhatsApp] Warning: failed to delete dead device from store: %v\n", err)
				}
			}
		}

		factory := a.getClientFactory()
		if factory == nil {
			fmt.Println("[WhatsApp] No client factory configured; cannot auto-start QR re-pairing.")
			return
		}

		newClient, err := factory()
		if err != nil {
			fmt.Printf("[WhatsApp] Failed to create fresh client for QR re-pairing: %v\n", err)
			a.updateWAHealth(func(h *WhatsAppHealth) {
				h.AuthState = WAAuthError
				h.LastError = fmt.Sprintf("failed to create fresh client: %v", err)
			})
			return
		}

		a.SetWhatsApp(newClient)
		newClient.AddEventHandler(a.HandleEvent)
		a.runQRPairingLoop(newClient)
	}()
}

func (a *App) runQRPairingLoop(client *whatsmeow.Client) {
	for {
		if a.rootCtx.Err() != nil {
			return
		}
		if client == nil {
			return
		}

		qrChan, err := client.GetQRChannel(a.rootCtx)
		if err != nil {
			fmt.Printf("[WhatsApp] Failed to open QR channel: %v\n", err)
			a.updateWAHealth(func(h *WhatsAppHealth) {
				h.AuthState = WAAuthError
				h.LastError = fmt.Sprintf("QR channel error: %v", err)
			})
			return
		}

		if err := client.Connect(); err != nil {
			fmt.Printf("[WhatsApp] Failed to connect for QR login: %v\n", err)
			a.updateWAHealth(func(h *WhatsAppHealth) {
				h.AuthState = WAAuthError
				h.LastError = fmt.Sprintf("QR connect error: %v", err)
			})
			select {
			case <-time.After(15 * time.Second):
				continue
			case <-a.rootCtx.Done():
				return
			}
		}

		restart := false
		for evt := range qrChan {
			switch evt.Event {
			case "code":
				timeout := evt.Timeout
				if timeout <= 0 {
					timeout = 20 * time.Second
				}
				exp := time.Now().Add(timeout)
				a.SetQRCode(evt.Code, &exp)
				fmt.Println("\n[WhatsApp] Scan this QR code in WhatsApp -> Linked Devices (or open the Web Inspector Overview tab):")
				qrterminal.GenerateHalfBlock(evt.Code, qrterminal.L, os.Stdout)
				a.Activity.Publish("whatsapp.qr", "", "New WhatsApp QR pairing code generated", map[string]any{
					"expires_at": exp,
				})
			case "success":
				a.SetQRCode("", nil)
				fmt.Println("[WhatsApp] QR pairing succeeded!")
				a.Activity.Publish("whatsapp.paired", "", "WhatsApp QR pairing succeeded", nil)
				return
			case "timeout":
				a.SetQRCode("", nil)
				fmt.Println("[WhatsApp] QR pairing timed out; generating fresh pairing session in 5s...")
				restart = true
			case "client-outdated":
				a.SetQRCode("", nil)
				msg := "WhatsApp client outdated (405) — upgrade whatsmeow"
				fmt.Printf("[WhatsApp] %s\n", msg)
				a.updateWAHealth(func(h *WhatsAppHealth) {
					h.AuthState = WAAuthClientOutdated
					h.LastEvent = "client_outdated"
					h.LastError = msg
				})
				a.Activity.Publish("whatsapp.auth_error", "", msg, nil)
				return
			default:
				fmt.Printf("[WhatsApp] Login event: %s (err=%v)\n", evt.Event, evt.Error)
				if evt.Error != nil {
					a.SetQRCode("", nil)
					a.updateWAHealth(func(h *WhatsAppHealth) {
						h.AuthState = WAAuthError
						h.LastError = evt.Error.Error()
					})
					restart = true
				}
			}
		}

		if !restart || a.rootCtx.Err() != nil {
			return
		}

		client.Disconnect()
		select {
		case <-time.After(5 * time.Second):
		case <-a.rootCtx.Done():
			return
		}

		if factory := a.getClientFactory(); factory != nil {
			client.RemoveEventHandlers()
			fresh, err := factory()
			if err == nil && fresh != nil {
				a.SetWhatsApp(fresh)
				fresh.AddEventHandler(a.HandleEvent)
				client = fresh
			}
		}
	}
}
