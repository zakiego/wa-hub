import { CheckCheckIcon, ImageIcon, SparklesIcon, UsersIcon } from "lucide-react"
import { WhatsAppIcon } from "@/components/brand-icons"

// The hero's drawing of the dashboard: the numbers down the side, one
// number's chats, and a chat with the reply advisor's drafts. Static, and
// every name and number is made up (the 62800000xxxx test range). It's a
// picture, so it's hidden from assistive tech and the caption says what it
// shows.

const NUMBERS = [
  { id: "shop", letter: "S", label: "Shop", unread: 3, active: true },
  { id: "personal", letter: "P", label: "Personal", unread: 0 },
  { id: "help", letter: "H", label: "Help desk", unread: 1 },
]

const CHATS = [
  { name: "Rina Demo", last: "And can you send it today?", at: "09:41", unread: 2, active: true },
  { name: "Order group", last: "Budi: I'll pick mine up Friday", at: "09:12", unread: 1, group: true },
  { name: "+62 800-0000-0101", last: "Thanks, got it", at: "08:57", read: true },
  { name: "Sari Contoh", last: "Photo", at: "Mon", photo: true },
]

const DRAFTS = ["Yes, the blue one is in stock. I can send it today after 3", "It is! Want me to hold one for you?"]

export function InboxDemo() {
  return (
    <figure className="lp-demo-fig">
      <div className="lp-inbox" aria-hidden="true">
        <div className="lp-rail">
          <span className="lp-rail-wa">
            <WhatsAppIcon />
          </span>
          {NUMBERS.map((n) => (
            <span key={n.id} className="lp-rail-num" data-active={n.active || undefined}>
              {n.letter}
              {n.unread > 0 && <span className="lp-rail-badge">{n.unread}</span>}
            </span>
          ))}
        </div>

        <div className="lp-list">
          <div className="lp-list-head">
            <span className="lp-list-title">Shop</span>
            <span className="lp-tabs">
              <span data-on>Unanswered</span>
              <span>All</span>
              <span>Snoozed</span>
            </span>
          </div>
          <ul className="lp-chats">
            {CHATS.map((c) => (
              <li key={c.name} className="lp-chat" data-active={c.active || undefined}>
                <span className="lp-avatar">{c.group ? <UsersIcon /> : c.name.startsWith("+") ? "#" : c.name[0]}</span>
                <span className="lp-chat-main">
                  <span className="lp-chat-top">
                    <span className="lp-chat-name">{c.name}</span>
                    <span className="lp-chat-at">{c.at}</span>
                  </span>
                  <span className="lp-chat-bottom">
                    <span className="lp-chat-last">
                      {c.read && <CheckCheckIcon className="lp-chat-tick" />}
                      {c.photo && <ImageIcon className="lp-chat-tick" />}
                      {c.last}
                    </span>
                    {c.unread ? <span className="lp-chat-badge">{c.unread}</span> : null}
                  </span>
                </span>
              </li>
            ))}
          </ul>
        </div>

        <div className="lp-thread">
          <div className="lp-thread-head">
            <span className="lp-avatar">R</span>
            <span>
              <span className="lp-chat-name">Rina Demo</span>
              <span className="lp-thread-num">+62 800-0000-0201</span>
            </span>
          </div>
          <div className="lp-thread-body">
            <p className="lp-bubble">
              Hi, is the blue one still in stock?<span className="lp-bubble-at">09:40</span>
            </p>
            <p className="lp-bubble">
              And can you send it today?<span className="lp-bubble-at">09:41</span>
            </p>
            <div className="lp-drafts">
              <span className="lp-drafts-label">
                <SparklesIcon />
                Drafts
              </span>
              {DRAFTS.map((d, i) => (
                <span key={d} className="lp-draft" data-picked={i === 0 || undefined}>
                  {d}
                </span>
              ))}
            </div>
          </div>
          <div className="lp-composer">
            <span className="lp-composer-text">Yes, the blue one is in stock. I can send it today after 3</span>
            <span className="lp-send">Send</span>
          </div>
        </div>
      </div>
      <figcaption className="sr-only">
        A drawing of the dashboard with three WhatsApp numbers down the side, the Shop number&apos;s unanswered chats, and one chat
        open with two reply drafts under it and the first draft in the message box.
      </figcaption>
    </figure>
  )
}
