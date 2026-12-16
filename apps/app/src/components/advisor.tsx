import { useChat } from "@ai-sdk/react";
import { toast } from "@ui-sdk/react/toast";
import { ArrowCounterClockwiseIcon, CaretDownIcon, CopySimpleIcon, LightbulbIcon, PencilSimpleLineIcon, TextboxIcon } from "@phosphor-icons/react";
import { DefaultChatTransport, type UIMessage } from "ai";
import { useEffect, useMemo, useState } from "react";
import { Conversation, ConversationContent, ConversationEmptyState, ConversationScrollButton } from "@/components/ai-elements/conversation";
import { Message, MessageAction, MessageActions, MessageContent, MessageResponse } from "@/components/ai-elements/message";
import {
  PromptInput,
  PromptInputActionMenu,
  PromptInputActionMenuContent,
  PromptInputActionMenuItem,
  PromptInputActionMenuTrigger,
  PromptInputBody,
  PromptInputFooter,
  PromptInputSubmit,
  PromptInputTextarea,
  PromptInputTools,
} from "@/components/ai-elements/prompt-input";
import { Source, Sources, SourcesContent, SourcesTrigger } from "@/components/ai-elements/sources";
import { Suggestion, Suggestions } from "@/components/ai-elements/suggestion";
import { Button } from "@/components/ui/button";
import { ShimmeringText } from "@/components/ui/shimmering-text";
import { API, api, useResource } from "../lib/api.ts";
import type { AdvisorThread, AdvisorTurn, Draft } from "../lib/types.ts";

const advisorPath = (account: string, chatId: number) => `/accounts/${account}/chats/${chatId}/advisor`;

/** The parts the advisor's stream carries: drafts as the suggest_replies tool, lookups as dynamic tools, sources as data. */
type AdvisorMessage = UIMessage<
  never,
  { looked: string[]; status: { status: string } },
  { suggest_replies: { input: { replies: Draft[] }; output: string } }
>;

/** What the advisor is doing right now, in the owner's words. */
const WORKING: Record<string, string> = {
  start: "Membaca chat",
  learning: "Mempelajari gaya tulismu",
  search_messages: "Mencari di WhatsApp",
  read_chat: "Membaca chat lain",
  find_context_tools: "Mencari di MCP",
  call_context_tool: "Membaca MCP",
  suggest_replies: "Menulis draf",
};

/** One-tap ways to steer the drafts, so a revision needs no typing. */
const NUDGES = [
  { label: "Singkat", ask: "Lebih singkat" },
  { label: "Santai", ask: "Lebih santai" },
  { label: "Sopan", ask: "Lebih sopan" },
  { label: "Tolak halus", ask: "Tolak dengan halus" },
];

/** The stored thread, as the messages useChat starts from. */
function toMessages(turns: AdvisorTurn[]): AdvisorMessage[] {
  return turns.map((t, i): AdvisorMessage => {
    const id = `stored-${i}-${t.at}`;
    if (t.role === "owner") return { id, role: "user", parts: [{ type: "text", text: t.text }] };
    const parts: AdvisorMessage["parts"] = [];
    if (t.replies?.length) {
      parts.push({ type: "tool-suggest_replies", toolCallId: `${id}-drafts`, state: "output-available", input: { replies: t.replies }, output: "" });
    }
    if (t.text) parts.push({ type: "text", text: t.text });
    if (t.looked?.length) parts.push({ type: "data-looked", data: [...new Set(t.looked)] });
    return { id, role: "assistant", parts };
  });
}

const textOf = (m: AdvisorMessage) => m.parts.map((p) => (p.type === "text" ? p.text : "")).join("");

/** The answer is the words after the last tool call; words before one were the model thinking aloud. */
function answerText(m: AdvisorMessage): string {
  let last = -1;
  m.parts.forEach((p, i) => {
    if (p.type === "dynamic-tool" || p.type === "tool-suggest_replies") last = i;
  });
  return m.parts
    .slice(last + 1)
    .map((p) => (p.type === "text" ? p.text : ""))
    .join("")
    .trim();
}

function drafts(m: AdvisorMessage): Draft[] {
  for (const p of m.parts) if (p.type === "tool-suggest_replies" && p.state !== "input-streaming" && p.input?.replies) return p.input.replies;
  return [];
}

/** What the advisor is doing while it works: the newest tool still running, else reading or writing. */
function working(m: AdvisorMessage | undefined, status: string, learning: boolean): string | null {
  if (status !== "submitted" && status !== "streaming") return null;
  if (learning) return WORKING.learning!;
  if (!m || m.role !== "assistant") return WORKING.start!;
  for (let i = m.parts.length - 1; i >= 0; i--) {
    const p = m.parts[i]!;
    if (p.type === "dynamic-tool" && p.state !== "output-available" && p.state !== "output-error") return WORKING[p.toolName] ?? WORKING.call_context_tool!;
    if (p.type === "tool-suggest_replies" && p.state !== "output-available") return WORKING.suggest_replies!;
  }
  return answerText(m) || drafts(m).length ? null : WORKING.start!;
}

/** One draft, shown on the owner's side as the message it would be. Using it fills the message box; it never sends. */
function DraftMessage({ draft, index, onUse }: { draft: Draft; index: number; onUse: (text: string) => void }) {
  return (
    <Message from="user" className="rise-in max-w-full" style={{ animationDelay: `${index * 40}ms` }}>
      <p className="ml-auto text-xs font-medium text-muted-foreground">{draft.label || `Opsi ${index + 1}`}</p>
      <MessageContent className="bubble-shadow group-[.is-user]:bg-bubble-out group-[.is-user]:px-3 group-[.is-user]:py-2 group-[.is-user]:text-base group-[.is-user]:leading-[1.45] group-[.is-user]:text-foreground">
        <button type="button" onClick={() => onUse(draft.text)} aria-label={`Pakai: ${draft.text}`} className="min-w-0 cursor-pointer text-left break-words whitespace-pre-wrap outline-none [overflow-wrap:anywhere] focus-visible:underline">
          {draft.text}
        </button>
      </MessageContent>
      <MessageActions className="ml-auto">
        {draft.note && <span className="mr-auto line-clamp-2 text-xs text-muted-foreground">{draft.note}</span>}
        <MessageAction tooltip="Pakai" label={`Pakai draf ${index + 1}`} onClick={() => onUse(draft.text)}>
          <TextboxIcon />
        </MessageAction>
        <MessageAction
          tooltip="Salin"
          label={`Salin draf ${index + 1}`}
          onClick={() => void navigator.clipboard.writeText(draft.text).then(() => toast("Tersalin"), () => toast.error("Tidak bisa menyalin"))}
        >
          <CopySimpleIcon />
        </MessageAction>
      </MessageActions>
    </Message>
  );
}

function AdvisorReply({ m, latest, onUse }: { m: AdvisorMessage; latest: boolean; onUse: (text: string) => void }) {
  const replies = drafts(m);
  const text = answerText(m);
  const looked = m.parts.flatMap((p) => (p.type === "data-looked" ? p.data : []));
  return (
    <div className={latest ? "flex flex-col gap-4" : "flex flex-col gap-4 opacity-60"}>
      {replies.map((d, i) => (
        <DraftMessage key={`${i}-${d.text}`} draft={d} index={i} onUse={onUse} />
      ))}
      {text && (
        <Message from="assistant">
          <MessageContent>
            <MessageResponse>{text}</MessageResponse>
          </MessageContent>
        </Message>
      )}
      {looked.length > 0 && (
        <Sources>
          <SourcesTrigger count={looked.length} className="text-xs text-muted-foreground">
            <span>Dibaca {looked.length}</span>
            <CaretDownIcon aria-hidden="true" className="size-3.5" />
          </SourcesTrigger>
          <SourcesContent>
            {looked.map((l) => (
              <Source key={l} title={l} />
            ))}
          </SourcesContent>
        </Sources>
      )}
    </div>
  );
}

/** The reply advisor: drafts in the owner's voice, and a place to talk them over. */
export function AdvisorBody({ account, chatId, onUse }: { account: string; chatId: number; onUse: (text: string) => void }) {
  const path = advisorPath(account, chatId);
  const stored = useResource<AdvisorThread>(path, { maxAge: 0 });
  // useChat takes its messages once, so it waits for this mount's own fetch: a cached
  // copy from before the last run would start it on an old thread.
  const [fresh, setFresh] = useState(false);
  useEffect(() => {
    if (!stored.loading && stored.data) setFresh(true);
  }, [stored.loading, stored.data]);
  if (!stored.data || !fresh) {
    return stored.error ? (
      <ConversationEmptyState title={stored.error.message} description="" icon={<LightbulbIcon />} />
    ) : (
      <p role="status" className="flex flex-1 items-center justify-center text-sm">
        <ShimmeringText text="Memuat saran" />
      </p>
    );
  }
  return <AdvisorChat key={path} account={account} path={path} initial={stored.data.turns} onUse={onUse} />;
}

function AdvisorChat({ account, path, initial, onUse }: { account: string; path: string; initial: AdvisorTurn[]; onUse: (text: string) => void }) {
  const [learning, setLearning] = useState(false);
  const [relearning, setRelearning] = useState(false);
  const [problem, setProblem] = useState<string | null>(null);
  const transport = useMemo(
    () =>
      new DefaultChatTransport<AdvisorMessage>({
        api: API + path,
        // The server keeps the thread; it needs only what the owner just said.
        prepareSendMessagesRequest: ({ messages }) => ({ body: { message: messages.at(-1) ? textOf(messages.at(-1)!) : "" } }),
      }),
    [path],
  );
  const { messages, sendMessage, status, stop, setMessages, error, clearError } = useChat<AdvisorMessage>({
    id: path,
    messages: toMessages(initial),
    transport,
    onData: (part) => {
      if (part.type === "data-status") setLearning(part.data.status === "learning");
    },
    onFinish: ({ message, isAbort, isError }) => {
      setLearning(false);
      // A stream that ended with nothing to show (a cut connection) leaves no half turn.
      if (!isAbort && !isError && message.role === "assistant" && !answerText(message) && drafts(message).length === 0) {
        setProblem("Tidak ada jawaban. Coba lagi");
        setMessages((have) => have.filter((m) => m.id !== message.id).slice(0, -1));
      }
    },
  });

  // A failed ask isn't part of the thread: the server didn't keep it either.
  useEffect(() => {
    if (!error) return;
    setProblem(error.message || "Gagal");
    setMessages((have) => {
      const out = [...have];
      while (out.length && out.at(-1)!.role !== "user") out.pop();
      return out.slice(0, -1);
    });
    clearError();
    setLearning(false);
  }, [error, setMessages, clearError]);

  const busy = status === "submitted" || status === "streaming";
  const lastAssistant = messages.findLastIndex((m) => m.role === "assistant");
  const hasDrafts = lastAssistant >= 0 && drafts(messages[lastAssistant]!).length > 0;
  const now = working(messages.at(-1), status, learning);

  function ask(text: string) {
    if (busy) return;
    setProblem(null);
    void sendMessage({ text });
  }

  async function reset() {
    await stop();
    setMessages([]);
    setProblem(null);
    try {
      await api(path, { method: "DELETE" });
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  async function relearn() {
    setRelearning(true);
    try {
      await api(`/accounts/${account}/advisor/style`, { method: "POST" });
      toast("Gaya tulis diperbarui");
    } catch (e) {
      toast.error((e as Error).message);
    }
    setRelearning(false);
  }

  // The panel's own first ask has no words; it isn't shown as a message.
  const shown = messages.filter((m) => m.role === "assistant" || textOf(m).trim());

  if (shown.length === 0 && !busy) {
    return (
      <ConversationEmptyState title="" description="">
        <LightbulbIcon aria-hidden="true" className="size-6 text-muted-foreground" />
        <Button onClick={() => ask("")}>Sarankan balasan</Button>
        {problem && (
          <p role="alert" className="max-w-64 text-xs text-destructive text-pretty">
            {problem}
          </p>
        )}
      </ConversationEmptyState>
    );
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <Conversation className="min-h-0 flex-1">
        <ConversationContent className="gap-5 px-4 py-4" aria-label="Saran balasan">
          {shown.map((m) =>
            m.role === "user" ? (
              <Message key={m.id} from="user">
                <MessageContent className="group-[.is-user]:rounded-2xl group-[.is-user]:px-3.5 group-[.is-user]:py-2.5 break-words whitespace-pre-wrap [overflow-wrap:anywhere]">{textOf(m)}</MessageContent>
              </Message>
            ) : (
              <AdvisorReply key={m.id} m={m} latest={busy || m.id === messages[lastAssistant]?.id} onUse={onUse} />
            ),
          )}
          {now && (
            <p role="status" className="text-sm">
              <ShimmeringText key={now} text={`${now}…`} />
            </p>
          )}
          {problem && !busy && (
            <p role="alert" className="text-xs text-destructive">
              {problem}
            </p>
          )}
        </ConversationContent>
        <ConversationScrollButton aria-label="Ke saran terbaru" />
      </Conversation>

      <div className="flex shrink-0 flex-col gap-2 border-t border-hairline px-3 pt-2.5 pb-[max(0.625rem,env(safe-area-inset-bottom))]">
        {hasDrafts && !busy && (
          <Suggestions aria-label="Ubah draf">
            {NUDGES.map((n) => (
              <Suggestion key={n.label} suggestion={n.label} onClick={() => ask(n.ask)} />
            ))}
          </Suggestions>
        )}
        <PromptInput
          aria-label="Bicara dengan penasihat"
          onSubmit={(m) => {
            if (busy) return void stop();
            if (m.text.trim()) ask(m.text);
          }}
        >
          <PromptInputBody>
            <PromptInputTextarea aria-label="Pesan untuk penasihat" placeholder="Minta ubah atau tanya" maxLength={4000} className="min-h-10 text-sm max-md:text-base" />
          </PromptInputBody>
          <PromptInputFooter>
            <PromptInputTools>
              <PromptInputActionMenu>
                <PromptInputActionMenuTrigger aria-label="Lainnya" />
                <PromptInputActionMenuContent>
                  <PromptInputActionMenuItem onClick={() => void reset()}>
                    <ArrowCounterClockwiseIcon />
                    Mulai ulang
                  </PromptInputActionMenuItem>
                  <PromptInputActionMenuItem disabled={relearning} onClick={() => void relearn()}>
                    <PencilSimpleLineIcon />
                    Pelajari ulang gaya tulis
                  </PromptInputActionMenuItem>
                </PromptInputActionMenuContent>
              </PromptInputActionMenu>
            </PromptInputTools>
            <PromptInputSubmit status={status} aria-label={busy ? "Berhenti" : "Kirim ke penasihat"} />
          </PromptInputFooter>
        </PromptInput>
      </div>
    </div>
  );
}
