// Package schema holds the archive's migrations, copied verbatim from
// src/shared/schema.ts (ADR 0007: the schema and every row stay as they are),
// so sqlite_master matches the Node database byte for byte.
//
// The inbox database is the vorneo-wa database in Lumbung on the Mac mini,
// shared by the ingest and api containers over libSQL. Dev and tests use a
// local file instead.
//
// Each entry is a list of single statements, run once, in order, in one
// transaction, and PRAGMA user_version records how many entries ran. Single
// statements because Lumbung takes one per request, and a trigger's inner ;
// means a script can't be split on semicolons. Never edit one that has
// shipped; add the next one.
//
// Times are epoch milliseconds UTC. Phone numbers and LIDs are stored as digits.
package schema

// Migrations is every migration, oldest first.
var Migrations = [][]string{
	{
		`CREATE TABLE accounts (
      id              TEXT PRIMARY KEY,
      label           TEXT NOT NULL,
      source          TEXT NOT NULL DEFAULT 'baileys',
      me_wa_id        TEXT,
      me_lid          TEXT,
      status          TEXT NOT NULL DEFAULT 'disconnected', -- connecting|open|closed|parked|disconnected
      status_reason   TEXT,
      status_at       INTEGER,
      history_sync    TEXT NOT NULL DEFAULT 'pending',      -- pending|running|done
      history_sync_at INTEGER,
      history_messages INTEGER NOT NULL DEFAULT 0
    )`,
		// What WhatsApp told us about LID <-> phone number pairs. Digits on both sides.
		`CREATE TABLE lid_map (
      lid        TEXT PRIMARY KEY,
      pn         TEXT NOT NULL,
      learned_at INTEGER NOT NULL
    )`,
		`CREATE INDEX lid_map_pn ON lid_map (pn)`,
		// One row per address a person was seen under: a phone JID or a LID. Names only;
		// the chat carries the identity that matters for the inbox.
		`CREATE TABLE contacts (
      account_id     TEXT NOT NULL,
      jid            TEXT NOT NULL,          -- <digits>@s.whatsapp.net or <digits>@lid
      wa_id          TEXT,                   -- phone digits when known
      lid            TEXT,                   -- LID digits when known
      profile_name   TEXT,                   -- what they set on WhatsApp (push name)
      saved_name     TEXT,                   -- the name in the phone's contact book
      verified_name  TEXT,                   -- a business's verified name
      first_seen_at  INTEGER NOT NULL,
      last_seen_at   INTEGER NOT NULL,
      PRIMARY KEY (account_id, jid)
    )`,
		`CREATE INDEX contacts_wa ON contacts (account_id, wa_id)`,
		`CREATE INDEX contacts_lid ON contacts (account_id, lid)`,
		`CREATE TABLE chats (
      id               INTEGER PRIMARY KEY,
      account_id       TEXT NOT NULL,
      kind             TEXT NOT NULL,         -- dm|group
      jid              TEXT NOT NULL,         -- phone JID when known, else the LID JID, or the group JID
      wa_id            TEXT,                  -- dm: phone digits when known
      lid              TEXT,                  -- dm: LID digits when known
      title            TEXT,                  -- group subject, or the chat name history sync gave
      created_at       INTEGER NOT NULL,
      last_message_at  INTEGER,
      last_message_id  INTEGER,
      last_direction   TEXT,
      last_inbound_at  INTEGER,
      last_outbound_at INTEGER,
      -- reply state, derived from messages by the ingest store on every insert
      awaiting_since   INTEGER,
      needs_reply      INTEGER NOT NULL DEFAULT 0,
      unanswered_count INTEGER NOT NULL DEFAULT 0,
      -- triage state, set by people through the api
      state            TEXT NOT NULL DEFAULT 'open',  -- open|snoozed|done
      state_at         INTEGER,
      snoozed_until    INTEGER,
      assignee         TEXT,
      vorneo_deal_ref  TEXT,
      UNIQUE (account_id, jid)
    )`,
		`CREATE INDEX chats_unanswered ON chats (account_id, needs_reply, awaiting_since)`,
		`CREATE INDEX chats_recent ON chats (account_id, last_message_at DESC)`,
		`CREATE INDEX chats_wa ON chats (account_id, wa_id)`,
		`CREATE INDEX chats_lid ON chats (account_id, lid)`,
		`CREATE TABLE messages (
      id                   INTEGER PRIMARY KEY,
      account_id           TEXT NOT NULL,
      chat_id              INTEGER NOT NULL REFERENCES chats (id),
      wa_message_id        TEXT NOT NULL,
      direction            TEXT NOT NULL,     -- in|out
      origin               TEXT NOT NULL,     -- customer|phone_app|history
      sender_jid           TEXT,
      sender_name          TEXT,
      type                 TEXT NOT NULL,     -- text|image|video|audio|document|sticker|location|contacts|poll|reaction|interactive|system|unsupported
      body                 TEXT,              -- latest text or caption
      original_body        TEXT,              -- the text before the first edit
      quoted_wa_message_id TEXT,
      reaction_emoji       TEXT,
      reaction_to          TEXT,              -- wa_message_id the reaction targets
      sent_at              INTEGER NOT NULL,
      received_at          INTEGER NOT NULL,
      edited_at            INTEGER,
      revoked_at           INTEGER,           -- the row and its body stay, flagged
      raw_event_id         INTEGER,
      UNIQUE (account_id, wa_message_id)
    )`,
		`CREATE INDEX messages_chat_time ON messages (chat_id, sent_at)`,
		`CREATE INDEX messages_chat_dir ON messages (chat_id, direction, sent_at)`,
		`CREATE INDEX messages_reaction_to ON messages (reaction_to) WHERE reaction_to IS NOT NULL`,
		`CREATE TABLE media (
      id              INTEGER PRIMARY KEY,
      message_id      INTEGER NOT NULL UNIQUE REFERENCES messages (id),
      kind            TEXT NOT NULL,          -- image|video|audio|document|sticker
      mime            TEXT,
      bytes           INTEGER,
      sha256          TEXT,                   -- hex of the decrypted bytes, set once stored
      filename        TEXT,
      seconds         INTEGER,
      width           INTEGER,
      height          INTEGER,
      voice_note      INTEGER NOT NULL DEFAULT 0,
      object_key      TEXT,
      status          TEXT NOT NULL DEFAULT 'pending', -- pending|stored|placeholder|failed
      priority        INTEGER NOT NULL DEFAULT 1,      -- 0 live, 1 history
      attempts        INTEGER NOT NULL DEFAULT 0,
      next_attempt_at INTEGER NOT NULL DEFAULT 0,
      error           TEXT,
      fetched_at      INTEGER,
      source          TEXT                    -- the WAMessage as BufferJSON, kept until stored
    )`,
		`CREATE INDEX media_queue ON media (status, priority, next_attempt_at)`,
		// Every Baileys event we handled, as it arrived, for replay into a fresh file.
		`CREATE TABLE raw_events (
      id           INTEGER PRIMARY KEY,
      kind         TEXT NOT NULL,
      received_at  INTEGER NOT NULL,
      payload      TEXT NOT NULL,
      processed_at INTEGER,
      error        TEXT
    )`,
		`CREATE INDEX raw_events_errors ON raw_events (processed_at) WHERE processed_at IS NULL`,
		// Edits and revokes whose target hasn't arrived yet. Applied when it does.
		`CREATE TABLE pending_patches (
      id            INTEGER PRIMARY KEY,
      account_id    TEXT NOT NULL,
      wa_message_id TEXT NOT NULL,
      kind          TEXT NOT NULL,           -- edit|revoke
      body          TEXT,
      at            INTEGER NOT NULL
    )`,
		`CREATE INDEX pending_patches_target ON pending_patches (account_id, wa_message_id)`,
		// Notes and triage changes. One timeline per chat, every row attributed.
		`CREATE TABLE chat_events (
      id         INTEGER PRIMARY KEY,
      chat_id    INTEGER NOT NULL REFERENCES chats (id),
      kind       TEXT NOT NULL,              -- note|state
      body       TEXT,
      actor      TEXT NOT NULL,
      created_at INTEGER NOT NULL
    )`,
		`CREATE INDEX chat_events_chat ON chat_events (chat_id, created_at)`,
		// The ingest process's pulse. Written when the socket changes state and at most
		// every 10 minutes otherwise, never on start.
		`CREATE TABLE health (
      account_id   TEXT PRIMARY KEY,
      socket       TEXT NOT NULL,
      socket_at    INTEGER NOT NULL,
      heartbeat_at INTEGER,
      detail       TEXT
    )`,
		`CREATE VIRTUAL TABLE messages_fts USING fts5 (
      body,
      content = 'messages',
      content_rowid = 'id',
      tokenize = 'unicode61 remove_diacritics 2'
    )`,
		`CREATE TRIGGER messages_fts_insert AFTER INSERT ON messages WHEN new.body IS NOT NULL BEGIN
      INSERT INTO messages_fts (rowid, body) VALUES (new.id, new.body);
    END`,
		`CREATE TRIGGER messages_fts_delete AFTER DELETE ON messages WHEN old.body IS NOT NULL BEGIN
      INSERT INTO messages_fts (messages_fts, rowid, body) VALUES ('delete', old.id, old.body);
    END`,
		`CREATE TRIGGER messages_fts_update AFTER UPDATE OF body ON messages BEGIN
      INSERT INTO messages_fts (messages_fts, rowid, body)
        SELECT 'delete', old.id, old.body WHERE old.body IS NOT NULL;
      INSERT INTO messages_fts (rowid, body)
        SELECT new.id, new.body WHERE new.body IS NOT NULL;
    END`,
	},
	// History backfill (src/ingest/backfill.ts): a linked "Chrome" device gets only the
	// last message of each chat on pairing, so ingest asks the phone for older pages,
	// chat by chat, until a request brings nothing older.
	{
		`ALTER TABLE chats ADD COLUMN backfill TEXT NOT NULL DEFAULT 'pending'`, // pending|done
		`ALTER TABLE chats ADD COLUMN backfill_at INTEGER`,                      // last request, or when it finished
		`ALTER TABLE chats ADD COLUMN backfill_pages INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE chats ADD COLUMN backfill_misses INTEGER NOT NULL DEFAULT 0`,
		`CREATE INDEX chats_backfill ON chats (account_id, backfill, last_message_at)`,
	},
	// Profile photos (src/ingest/avatars.ts): one lookup per chat, refreshed about
	// weekly, the bytes in the bucket under avatars/. A chat whose photo is hidden or
	// unset has avatar_at set and avatar_key NULL until the next refresh.
	{
		`ALTER TABLE chats ADD COLUMN avatar_key TEXT`,                           // avatars/<account>/<sha256>, or NULL
		`ALTER TABLE chats ADD COLUMN avatar_at INTEGER`,                         // last answer from WhatsApp; NULL = never asked
		`ALTER TABLE chats ADD COLUMN avatar_next_at INTEGER NOT NULL DEFAULT 0`, // when the next lookup is due
		`CREATE INDEX chats_avatar ON chats (account_id, avatar_next_at)`,
	},
	// Media re-upload (src/ingest/reupload.ts): a history photo or file whose CDN link
	// has expired (403/404/410) waits as status 'expired' until ingest asks the
	// account's own phone to upload it again, paced like the backfill.
	{
		`ALTER TABLE media ADD COLUMN reupload_tries INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE media ADD COLUMN reupload_next_at INTEGER NOT NULL DEFAULT 0`,
		`CREATE INDEX media_reupload ON media (status, reupload_next_at)`,
		// Before this, an expired link (403) was retried six times and marked failed,
		// its source kept. One more go each: an expired link now goes to the phone.
		`UPDATE media SET status = 'pending', attempts = 0, next_attempt_at = 0, error = NULL WHERE status = 'failed' AND source IS NOT NULL`,
	},
	// wa-hub (ADR 0006): a client's own reference on a chat (a deal in vorneo, a
	// ticket elsewhere), instead of client-named columns. chats.assignee and
	// chats.vorneo_deal_ref stay in old databases, unread.
	{
		`CREATE TABLE external_refs (
      id         INTEGER PRIMARY KEY,
      chat_id    INTEGER NOT NULL REFERENCES chats (id),
      system     TEXT NOT NULL,              -- who owns the ref: vorneo, linear, ...
      ref        TEXT NOT NULL,              -- its id there
      url        TEXT,
      actor      TEXT NOT NULL,
      created_at INTEGER NOT NULL,
      UNIQUE (chat_id, system, ref)
    )`,
		`CREATE INDEX external_refs_lookup ON external_refs (system, ref)`,
	},
	// Relink from the dashboard (internal/pairing): the app writes a request with the
	// number, the parked ingest takes it, asks WhatsApp for a pairing code and writes the
	// code back. One row per account, so there is never more than one pairing in flight.
	// The number is cleared once the request ends (paired, failed, expired, cancelled).
	{
		`CREATE TABLE pair_requests (
      account_id      TEXT PRIMARY KEY,
      id              TEXT NOT NULL,          -- a fresh random id per request
      status          TEXT NOT NULL,          -- requested|taken|code|paired|failed|expired|cancelled
      phone           TEXT,                   -- digits with the country code; NULL once ended
      code            TEXT,                   -- the pairing code WhatsApp gave; NULL once ended
      code_at         INTEGER,
      code_expires_at INTEGER,
      detail          TEXT,
      actor           TEXT NOT NULL,
      created_at      INTEGER NOT NULL,
      expires_at      INTEGER NOT NULL,       -- the whole request's deadline
      updated_at      INTEGER NOT NULL
    )`,
	},
	// Sending (ADR 0009, internal/outbox): the app queues a text a person or a
	// client with the send scope wrote, the account's ingest takes it, sends it
	// once and records how it went. A row is never sent twice: one the ingest
	// was sending when it stopped ends as failed.
	{
		`CREATE TABLE outbox (
      id            INTEGER PRIMARY KEY,
      account_id    TEXT NOT NULL,
      chat_id       INTEGER NOT NULL REFERENCES chats (id),
      body          TEXT NOT NULL,
      status        TEXT NOT NULL,          -- queued|sending|sent|failed
      wa_message_id TEXT,                   -- the id WhatsApp gave, once sent
      error         TEXT,
      actor         TEXT NOT NULL,          -- who asked: an email, or a token's x-actor
      created_at    INTEGER NOT NULL,
      updated_at    INTEGER NOT NULL
    )`,
		`CREATE INDEX outbox_queue ON outbox (account_id, status, id)`,
		`CREATE INDEX outbox_chat ON outbox (chat_id, id)`,
	},
}
