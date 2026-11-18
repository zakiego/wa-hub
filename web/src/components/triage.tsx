import { Menu, MenuTrigger } from "@ui-sdk/react/menu";
import { toast } from "@ui-sdk/react/toast";
import { ArrowCounterClockwiseIcon, BellSlashIcon, CaretDownIcon, CheckIcon } from "@phosphor-icons/react";
import { useState } from "react";
import { post } from "../lib/api.ts";
import { fromLocalInput, snoozePresets, stamp, toLocalInput, zoneLabel } from "../lib/format.ts";
import type { Chat, ChatState } from "../lib/types.ts";
import { Button, buttonClass } from "../ui/button.tsx";
import { Field, Input } from "../ui/form.tsx";
import { MenuLine, MenuPopup, MenuRow, Modal } from "../ui/popups.tsx";

type Change = { state: ChatState; until?: number };

export function isSnoozed(chat: Chat, now: number) {
  return chat.state === "snoozed" && chat.snoozedUntil != null && chat.snoozedUntil > now;
}

/** Selesai, Tunda and Buka lagi on one chat. Each shows a toast that can undo it. */
export function TriageActions({
  account,
  chat,
  tz,
  onChat,
}: {
  account: string;
  chat: Chat;
  tz: string;
  onChat: (chat: Chat) => void;
}) {
  const [custom, setCustom] = useState(false);
  const [until, setUntil] = useState("");
  const now = Date.now();
  const path = `/accounts/${account}/chats/${chat.id}/state`;

  async function apply(next: Change, undoable = true) {
    const before: Change = isSnoozed(chat, Date.now()) ? { state: "snoozed", until: chat.snoozedUntil! } : { state: chat.state === "snoozed" ? "open" : chat.state };
    try {
      const res = await post<{ chat: Chat }>(path, next);
      onChat(res.chat);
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
    }
  }

  if (chat.state === "done" || isSnoozed(chat, now)) {
    return (
      <Button onClick={() => apply({ state: "open" })} aria-label="Buka lagi" className="max-sm:w-8 max-sm:px-0">
        <ArrowCounterClockwiseIcon aria-hidden="true" />
        <span className="max-sm:sr-only">Buka lagi</span>
      </Button>
    );
  }

  const presets = snoozePresets(now, tz);
  const customAt = fromLocalInput(until, tz);
  return (
    <>
      <Menu
        onAction={(v) => {
          if (v === "custom") {
            setUntil(toLocalInput(Date.now() + 3 * 3_600_000, tz));
            setCustom(true);
            return;
          }
          const p = presets.find((x) => x.id === v);
          if (p) return apply({ state: "snoozed", until: p.until });
        }}
      >
        <MenuTrigger aria-label="Tunda" className={buttonClass("secondary", "md", "max-sm:w-8 max-sm:px-0")}>
          <BellSlashIcon aria-hidden="true" />
          <span className="max-sm:sr-only">Tunda</span>
          <CaretDownIcon aria-hidden="true" className="max-sm:hidden" />
        </MenuTrigger>
        <MenuPopup align="end">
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
      <Button variant="primary" onClick={() => apply({ state: "done" })} aria-label="Selesai" className="max-sm:w-8 max-sm:px-0">
        <CheckIcon aria-hidden="true" weight="bold" />
        <span className="max-sm:sr-only">Selesai</span>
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
