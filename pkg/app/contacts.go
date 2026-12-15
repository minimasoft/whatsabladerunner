package app

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

type ContactEntry struct {
	Number       string `json:"num"`
	PushName     string `json:"pub_name,omitempty"`
	FullName     string `json:"set_name,omitempty"`
	BusinessName string `json:"business,omitempty"`
	Type         string `json:"type,omitempty"`
	Topic        string `json:"topic,omitempty"`
	Name         string `json:"name,omitempty"`
}

// GetContactsCtx returns all locally known contacts and (when connected) joined groups.
func (a *App) GetContactsCtx(ctx context.Context) []ContactEntry {
	if a.WhatsApp == nil {
		return []ContactEntry{}
	}
	if ctx == nil {
		ctx = a.rootCtx
	}

	contacts := make([]ContactEntry, 0)

	if a.WhatsApp.IsConnected() {
		groupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		groups, err := a.WhatsApp.GetJoinedGroups(groupCtx)
		cancel()
		if err == nil {
			for _, g := range groups {
				contacts = append(contacts, ContactEntry{
					Name:   g.Name,
					Number: g.JID.String(),
					Type:   "group",
					Topic:  g.Topic,
				})
			}
		}
	}

	if a.WhatsApp.Store != nil && a.WhatsApp.Store.Contacts != nil {
		allContacts, err := a.WhatsApp.Store.Contacts.GetAllContacts(ctx)
		if err == nil {
			for jid, info := range allContacts {
				contacts = append(contacts, ContactEntry{
					Number:       jid.String(),
					PushName:     info.PushName,
					FullName:     info.FullName,
					BusinessName: info.BusinessName,
					Type:         "contact",
				})
			}
		}
	}

	sort.Slice(contacts, func(i, j int) bool {
		if contacts[i].Type != contacts[j].Type {
			return contacts[i].Type == "group"
		}
		ni := contactSortKey(contacts[i])
		nj := contactSortKey(contacts[j])
		if ni != nj {
			return ni < nj
		}
		return contacts[i].Number < contacts[j].Number
	})

	return contacts
}

func contactSortKey(c ContactEntry) string {
	for _, s := range []string{c.Name, c.FullName, c.PushName, c.BusinessName, c.Number} {
		if s != "" {
			return strings.ToLower(s)
		}
	}
	return ""
}

func (a *App) GetAllContactsJSON() string {
	contacts := a.GetContactsCtx(a.rootCtx)
	jsonData, err := json.Marshal(contacts)
	if err != nil {
		return "[]"
	}
	return string(jsonData)
}

func (a *App) SearchContacts(query string) string {
	if a.WhatsApp == nil || a.WhatsApp.Store == nil || a.WhatsApp.Store.Contacts == nil {
		return "Error: Contacts store not available."
	}

	queryLower := strings.ToLower(query)
	results := []string{}
	matches := func(s string) bool {
		return strings.Contains(strings.ToLower(s), queryLower)
	}

	allContacts, err := a.WhatsApp.Store.Contacts.GetAllContacts(a.rootCtx)
	if err == nil {
		for jid, info := range allContacts {
			if matches(info.PushName) || matches(info.FullName) || matches(info.BusinessName) || matches(jid.User) {
				name := info.FullName
				if name == "" {
					name = info.PushName
				}
				if name == "" {
					name = info.BusinessName
				}
				if name == "" {
					name = "Unknown"
				}
				results = append(results, fmt.Sprintf("- Name: %s | JID: %s", name, jid.ToNonAD().String()))
			}
		}
	}

	groups, err := a.WhatsApp.GetJoinedGroups(a.rootCtx)
	if err == nil {
		for _, g := range groups {
			if matches(g.Name) || matches(g.Topic) {
				results = append(results, fmt.Sprintf("- Group: %s | JID: %s", g.Name, g.JID.String()))
			}
		}
	}

	if len(results) == 0 {
		return "No contacts found matching '" + query + "'."
	}

	count := len(results)
	if count > 25 {
		results = results[:25]
		results = append(results, fmt.Sprintf("... and %d more.", count-25))
	}

	return strings.Join(results, "\n")
}
