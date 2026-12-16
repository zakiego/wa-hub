// The shapes /app/api answers with: src/api/queries.ts, stats.ts and app.ts.

export type ChatState = "open" | "snoozed" | "done";
export type Tab = "unanswered" | "all";
export type MediaStatus = "deferred" | "pending" | "expired" | "stored" | "placeholder" | "failed";

export type Preview = {
  type: string;
  body: string | null;
  direction: "in" | "out";
  revoked: boolean;
  voiceNote: boolean;
  senderName: string | null;
  senderJid: string | null;
};

export type Chat = {
  id: number;
  kind: "dm" | "group";
  jid: string;
  waId: string | null;
  lid: string | null;
  title: string | null;
  savedName: string | null;
  profileName: string | null;
  lastMessageAt: number | null;
  lastPreview: Preview | null;
  awaitingSince: number | null;
  needsReply: boolean;
  unansweredCount: number;
  state: ChatState;
  stateAt: number | null;
  snoozedUntil: number | null;
  avatarKey: string | null;
};

export type Media = {
  id: number;
  kind: string;
  mime: string | null;
  bytes: number | null;
  filename: string | null;
  seconds: number | null;
  width: number | null;
  height: number | null;
  voiceNote: boolean;
  status: MediaStatus;
  objectKey: string | null;
};

export type Message = {
  id: number;
  waMessageId: string;
  direction: "in" | "out";
  origin: string;
  senderJid: string | null;
  senderName: string | null;
  type: string;
  body: string | null;
  originalBody: string | null;
  editedAt: number | null;
  revokedAt: number | null;
  sentAt: number;
  quoted: { waMessageId: string; body: string | null; type: string | null; direction: string | null } | null;
  media: Media | null;
  reactions: Array<{ emoji: string; fromMe: boolean; senderName: string | null }>;
};

export type ChatEvent = { id: number; kind: string; body: string | null; actor: string; createdAt: number };
export type ExternalRef = { id: number; system: string; ref: string; url: string | null; actor: string; createdAt: number };
export type Counts = { unanswered: number; snoozed: number; all: number };

export type Health = {
  ok: boolean;
  socket: string;
  socketAt: number | null;
  stale: boolean;
  heartbeatAt: number | null;
  lastEventAt: number | null;
  error?: string;
};

export type Account = {
  id: string;
  label: string;
  policy: { timezone: string; media: "all" | "on-demand" | "none"; groups: boolean; send?: boolean; advisor?: boolean };
  scopes: string[];
  health: Health;
  counts: Counts | null;
  /** Added from the dashboard (not accounts.json): it can be removed there too. */
  added?: boolean;
};

export type AccountList = { accounts: Account[]; now: number };
export type ChatPage = { chats: Chat[]; nextCursor: string | null; counts: Counts; now: number };
export type Thread = {
  chat: Chat;
  messages: Message[];
  hasOlder: boolean;
  hasNewer: boolean;
  events: ChatEvent[];
  refs: ExternalRef[];
  now: number;
};

export type SearchHit = {
  id: number;
  chatId: number;
  chat: Chat | null;
  direction: string;
  type: string;
  sentAt: number;
  senderName: string | null;
  revoked: boolean;
  snippet: string;
};
export type SearchResult = { q: string; chats: Chat[]; messages: SearchHit[] };

export type DaySeries = { day: string; in: number; out: number; newChats: number; medianResponseMs: number | null; responses: number };
export type Stats = {
  days: number;
  from: number;
  businessHours: { open: number; close: number; tz: string };
  totals: { in: number; out: number; newChats: number; medianResponseMs: number | null; responses: number; waitingOver2h: number };
  historyPending: number;
  series: DaySeries[];
};

export type Status = {
  health: Health & { detail: string | null; now: number };
  account: {
    label: string;
    meWaId: string | null;
    status: string;
    statusReason: string | null;
    statusAt: number | null;
    historySync: string;
    historySyncAt: number | null;
    historyMessages: number;
  };
  totals: {
    chats: number;
    groups: number;
    messages: number;
    contacts: number;
    rawEvents: number;
    rawErrors: number;
    pendingPatches: number;
    backfillPending: number;
    avatarsStored: number;
    avatarsNone: number;
    avatarsPending: number;
    dbBytes: number;
  };
  media: { pending: number; stored: number; placeholder: number; failed: number; deferred: number };
  policy: {
    timezone: string;
    businessHours: { open: number; close: number };
    quietHours: { from: number; until: number };
    media: string;
    groups: boolean;
    transcription: string | null;
  };
};

export type Connection = {
  id: string;
  client: string;
  email: string;
  host: string;
  accounts: string[];
  scopes: string[];
  createdAt: number;
  lastUsedAt: number | null;
};

export type ApiKey = { id: string; name: string; accounts: string[]; scopes: string[]; createdBy: string; createdAt: number; lastUsedAt: number | null };
export type McpServer = { name: string; url: string; hasAuth: boolean; enabled: boolean; allowWrite: boolean; createdBy: string; createdAt: number };
export type Connections = {
  connections: Connection[];
  keys?: ApiKey[];
  servers?: McpServer[];
  mcpUrl?: string;
  advisor?: { on: boolean; model?: string };
};

export type OutboxStatus = "queued" | "sending" | "sent" | "failed";
export type OutboxItem = {
  id: number;
  chatId: number;
  body: string;
  status: OutboxStatus;
  waMessageId: string | null;
  error: string | null;
  /** Failed, but may have reached the person anyway: never offered for a one-tap resend. */
  uncertain?: boolean;
  actor: string;
  createdAt: number;
  updatedAt: number;
};
export type Outbox = { messages: OutboxItem[]; now: number };

export type Draft = { label: string; text: string; note: string };
export type AdvisorTurn = { role: "owner" | "advisor"; text: string; auto?: boolean; replies?: Draft[]; looked?: string[]; at: number };
export type AdvisorStyle = { profile: string; messages: number; model: string; builtAt: number };
export type AdvisorThread = { turns: AdvisorTurn[]; style: AdvisorStyle | null; model: string };

export type PairStatus = "requested" | "taken" | "code" | "paired" | "failed" | "expired" | "cancelled";
export type PairRequest = {
  id: string;
  status: PairStatus;
  phone: string | null;
  code: string | null;
  codeAt: number | null;
  codeExpiresAt: number | null;
  detail: string | null;
  actor: string;
  createdAt: number;
  expiresAt: number;
  updatedAt: number;
};
export type PairState = { pair: PairRequest | null; relinkable: boolean; socket: string; previous: string | null; now: number };
