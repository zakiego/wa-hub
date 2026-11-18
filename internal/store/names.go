package store

import (
	"go.mau.fi/whatsmeow/proto/waHistorySync"

	"github.com/zakiego/wa-hub/internal/event"
	"github.com/zakiego/wa-hub/internal/jid"
)

// applyName is a push name (what a person set on WhatsApp) or a business's
// verified name, for one person under one or two addresses.
func (t *tx) applyName(kind string, n event.Name, now int64) error {
	name := strP(n.Name)
	if name == nil {
		return nil
	}
	var pn, lid string
	for _, j := range []string{n.JID, n.JIDAlt} {
		p := jid.Person(j)
		if p == "" {
			continue
		}
		if jid.Kind(p) == jid.KindPN {
			if pn == "" {
				pn = jid.Digits(p)
			}
		} else if lid == "" {
			lid = jid.Digits(p)
		}
	}
	if pn == "" && lid == "" {
		return nil
	}
	if pn != "" && lid != "" {
		if err := t.learn(lid, pn, now); err != nil {
			return err
		}
	}
	nm := names{profile: name}
	if kind == event.KindBizName {
		nm = names{verified: name}
	}
	return t.upsertContact(pn, lid, nm, now)
}

// applyTitles gives chats the names a history blob carries, as applyChats
// did: a group's subject replaces its title, a DM's name fills an empty one.
// Neither creates a chat.
func (t *tx) applyTitles(convs []*waHistorySync.Conversation) error {
	for _, c := range convs {
		name := c.GetName()
		if name == "" {
			name = c.GetDisplayName()
		}
		if name == "" {
			continue
		}
		id := c.GetID()
		switch jid.Kind(id) {
		case jid.KindGroup:
			if err := t.setGroupTitle(id, name, nil); err != nil {
				return err
			}
		case jid.KindPN, jid.KindLID:
			d := jid.Digits(id)
			if d == "" {
				continue
			}
			col := "lid"
			if jid.Kind(id) == jid.KindPN {
				col = "wa_id"
			}
			if _, err := t.q.Run(t.ctx, "UPDATE chats SET title = coalesce(title, ?) WHERE account_id = ? AND "+col+" = ?", name, t.s.account, d); err != nil {
				return err
			}
		}
	}
	return nil
}
