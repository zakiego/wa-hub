import { Menu, MenuTrigger } from "@ui-sdk/react/menu";
import { toast } from "@ui-sdk/react/toast";
import { ArrowCounterClockwiseIcon, BellSlashIcon, CheckCircleIcon } from "@phosphor-icons/react";
import { useShortcut } from "@ui-sdk/react/shortcuts";
import { clsx } from "clsx";
import { useRef, useState } from "react";
import { post } from "../lib/api.ts";
import { fromLocalInput, isSnoozed, snoozePresets, stamp, toLocalInput, zoneLabel } from "../lib/format.ts";
import type { Chat, ChatState } from "../lib/types.ts";
import { Button, buttonClass } from "../ui/button.tsx";
import { Field, Input } from "../ui/form.tsx";
import { Kbd } from "../ui/page.tsx";
import { MenuLine, MenuPopup, MenuRow, Modal } from "../ui/popups.tsx";

type Change = { state: ChatState; until?: number };

// The key shows inside the button, not in a tooltip: a tooltip on the same button would give agents two "Selesai".
const KeyHint = ({ k }: { k: string }) => (
  <span aria-hidden="true" className="-mr-1 ml-0.5 max-lg:hidden @max-[560px]/head:hidden">
    <Kbd>{k}</Kbd>
  </span>
);

/**
 * Selesai, Tunda and Buka lagi on one chat. Each shows a toast that can undo it.
 * E marks done (or reopens), H opens Tunda; done or snoozed from the keyboard moves on to the next chat.
 */
export function TriageActions({
  account,
  chat,
  tz,
  onChat,
  onAdvance,
}: {
  account: string;
  chat: Chat;
  tz: string;
  onChat: (chat: Chat) => void;
  onAdvance?: (from: number) => void;
}) {
  const [custom, setCustom] = useState(false);
  const [until, setUntil] = useState("");
  const byKey = useRef(false);
  const [instant, setInstant] = useState(false);
  const pending = useRef(false);
  const now = Date.now();
  const path = `/accounts/${account}/chats/${chat.id}/state`;
  const closed = chat.state === "done" || isSnoozed(chat, now);

  useShortcut("e", () => void apply(closed ? { state: "open" } : { state: "done" }, true, !closed), {
    description: closed ? "Buka lagi" : "Tandai selesai",
    when: () => !pending.current && !document.activeElement?.closest('[role="menu"]'),
  });

  async function apply(next: Change, undoable = true, advance = false) {
    const before: Change = isSnoozed(chat, Date.now()) ? { state: "snoozed", until: chat.snoozedUntil! } : { state: chat.state === "snoozed" ? "open" : chat.state };
    if (pending.current) return;
    pending.current = true;
    try {
      const res = await post<{ chat: Chat }>(path, next);
      onChat(res.chat);
      if (advance) onAdvance?.(chat.id);
      if (!undoable) return;
      const title =
        next.state === "done" ? "Ditandai selesai" : next.state === "snoozed" ? `Ditunda sampai ${stamp(next.until!, Date.now(), tz)}` : "Dibuka lagi";
      toast(title, {
        action: {
          label: "Batalkan",
          onAction: async () => {
            const back = before.state === "snoozed" && (before.until ?? 0) <= Date.now() ? { state: "open" as const } : before;
            const res2 = await post<{ chat: Chat }>(path, back);
            onChat(res2.chat);
          },
        },
      });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      pending.current = false;
    }
  }

  if (closed) {
    return (
      <Button onClick={() => apply({ state: "open" })} aria-label="Buka lagi" aria-keyshortcuts="E" className="@max-[440px]/head:w-8 @max-[440px]/head:px-0 max-sm:size-9 max-sm:rounded-[10px] max-sm:[&_svg]:size-[18px]">
        <ArrowCounterClockwiseIcon aria-hidden="true" />
        <span className="@max-[440px]/head:sr-only">Buka lagi</span>
        <KeyHint k="E" />
      </Button>
    );
  }

  const presets = snoozePresets(now, tz);
  const customAt = fromLocalInput(until, tz);
  return (
    <>
      <Menu
        onOpenChange={(open, details) => {
          if (!open) return;
          byKey.current = details.reason === "shortcut";
          // Opened from the keyboard, the menu shows at once: an action done many times a day doesn't animate.
          setInstant(byKey.current);
        }}
        onAction={(v) => {
          if (v === "custom") {
            setUntil(toLocalInput(Date.now() + 3 * 3_600_000, tz));
            setCustom(true);
            return;
          }
          const p = presets.find((x) => x.id === v);
          if (p) return apply({ state: "snoozed", until: p.until }, true, byKey.current);
        }}
      >
        <MenuTrigger shortcut="h" aria-label="Tunda" className={buttonClass("secondary", "md", "@max-[440px]/head:w-8 @max-[440px]/head:px-0 max-sm:size-9 max-sm:rounded-[10px] max-sm:[&_svg]:size-[18px]")}>
          <BellSlashIcon aria-hidden="true" />
          <span className="@max-[440px]/head:sr-only">Tunda</span>
          <KeyHint k="H" />
        </MenuTrigger>
        <MenuPopup align="end" className={clsx(instant && "transition-none")}>
          {presets.map((p) => (
            <MenuRow key={p.id} value={p.id} label={p.label} className="justify-between gap-6">
              {p.label}
              <span className="sr-only">, </span>
              <span className="text-xs text-subtle tabular-nums">{stamp(p.until, now, tz)}</span>
            </MenuRow>
          ))}
          <MenuLine />
          <MenuRow value="custom">Pilih waktu…</MenuRow>
        </MenuPopup>
      </Menu>
      <Button onClick={() => apply({ state: "done" })} aria-label="Selesai" aria-keyshortcuts="E" className="@max-[440px]/head:w-8 @max-[440px]/head:px-0 max-sm:size-9 max-sm:rounded-[10px] max-sm:[&_svg]:size-[18px]">
        <CheckCircleIcon aria-hidden="true" className="text-ok" />
        <span className="@max-[440px]/head:sr-only">Selesai</span>
        <KeyHint k="E" />
      </Button>
      <Modal open={custom} onOpenChange={setCustom} title="Tunda sampai">
        <form
          className="flex flex-col gap-5"
          onSubmit={(e) => {
            e.preventDefault();
            if (!customAt || customAt <= Date.now()) return;
            setCustom(false);
            void apply({ state: "snoozed", until: customAt });
          }}
        >
          <Field label={`Waktu (${zoneLabel(tz)})`}>
            <Input type="datetime-local" required value={until} min={toLocalInput(now, tz)} onValueChange={setUntil} />
          </Field>
          <div className="flex justify-end gap-2">
            <Button variant="ghost" onClick={() => setCustom(false)}>
              Batal
            </Button>
            <Button type="submit" variant="primary" disabled={!customAt || customAt <= Date.now()}>
              Tunda
            </Button>
          </div>
        </form>
      </Modal>
    </>
  );
}
