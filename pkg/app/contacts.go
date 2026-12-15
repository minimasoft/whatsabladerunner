package app

import (
	"encoding/json"
	"fmt"
	"strings"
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

func (a *App) GetAllContactsJSON() string {
	if a.WhatsApp == nil {
		return "[]"
	}
	var contacts []ContactEntry

	groups, err := a.WhatsApp.GetJoinedGroups(a.rootCtx)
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

	if a.WhatsApp.Store != nil && a.WhatsApp.Store.Contacts != nil {
		allContacts, err := a.WhatsApp.Store.Contacts.GetAllContacts(a.rootCtx)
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

	jsonData, _ := json.Marshal(contacts)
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
