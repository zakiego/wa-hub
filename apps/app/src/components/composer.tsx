import { LightbulbIcon, LockSimpleIcon, PaperPlaneRightIcon, WhatsappLogoIcon } from "@phosphor-icons/react";
import { useEffect, useImperativeHandle, useRef, useState, type Ref } from "react";
import { Button } from "@/components/ui/button";
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupTextarea } from "@/components/ui/input-group";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import { useMediaQuery } from "../lib/hooks.ts";

export const MAX_MESSAGE = 4096;

export type ComposerHandle = {
  /** Put a draft in the box, replacing what's there, and focus it at the end. */
  fill: (text: string) => void;
};

const draftKey = (account: string, chatId: number) => `wa-hub:draft:${account}:${chatId}`;

function readDraft(account: string, chatId: number): string {
  try {
    return sessionStorage.getItem(draftKey(account, chatId)) ?? "";
  } catch {
    return "";
  }
}

/** Where a reply is typed and sent. A half-written reply stays with its chat until the tab closes. */
export function Composer({
  ref,
  account,
  chatId,
  onSend,
  onAdvise,
  advising,
}: {
  ref?: Ref<ComposerHandle>;
  account: string;
  chatId: number;
  onSend: (text: string) => void;
  /** Opens the advisor; absent when the account has none. */
  onAdvise?: () => void;
  advising?: boolean;
}) {
  const [text, setText] = useState(() => readDraft(account, chatId));
  const box = useRef<HTMLTextAreaElement>(null);
  // A phone's Enter key starts a new line, as in WhatsApp; a keyboard's sends.
  const touch = useMediaQuery("(pointer: coarse)");

  useEffect(() => {
    try {
      if (text) sessionStorage.setItem(draftKey(account, chatId), text);
      else sessionStorage.removeItem(draftKey(account, chatId));
    } catch {
      // Private mode: the draft lasts while the chat stays open.
    }
  }, [account, chatId, text]);

  useImperativeHandle(ref, () => ({
    fill(next) {
      setText(next.slice(0, MAX_MESSAGE));
      requestAnimationFrame(() => {
        const el = box.current;
        if (!el) return;
        el.focus();
        el.setSelectionRange(el.value.length, el.value.length);
      });
    },
  }));

  const ready = text.trim().length > 0;
  function send() {
    if (!ready) return;
    onSend(text.trim());
    setText("");
    box.current?.focus();
  }

  return (
    <form
      aria-label="Tulis pesan"
      onSubmit={(e) => {
        e.preventDefault();
        send();
      }}
      className="shrink-0 border-t border-hairline bg-surface px-3 pt-2 pb-[max(0.5rem,env(safe-area-inset-bottom))] md:px-4"
    >
      <InputGroup className="h-auto min-h-11 items-end rounded-3xl border-transparent bg-tint py-0.5 dark:bg-tint">
        {onAdvise && (
          <InputGroupAddon align="inline-start" className="self-end">
            <Tooltip>
              <TooltipTrigger
                render={<InputGroupButton size="icon-sm" aria-label="Saran balasan" aria-pressed={advising} onClick={onAdvise} className="rounded-full aria-pressed:bg-muted aria-pressed:text-foreground" />}
              >
                <LightbulbIcon weight={advising ? "fill" : "regular"} />
              </TooltipTrigger>
              <TooltipContent>Saran balasan</TooltipContent>
            </Tooltip>
          </InputGroupAddon>
        )}
        <InputGroupTextarea
          ref={box}
          aria-label="Pesan"
          value={text}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key !== "Enter" || e.shiftKey || e.nativeEvent.isComposing || touch) return;
            e.preventDefault();
            send();
          }}
          rows={1}
          maxLength={MAX_MESSAGE}
          placeholder="Ketik pesan"
          enterKeyHint="send"
          className="max-h-40 min-h-10 py-2.5 text-base leading-[22px] md:text-base"
        />
        <InputGroupAddon align="inline-end" className="self-end">
          <InputGroupButton type="submit" variant="send" size="icon-sm" aria-label="Kirim" disabled={!ready} className="size-8 rounded-full disabled:bg-send disabled:text-on-send disabled:opacity-40">
            <PaperPlaneRightIcon weight="fill" />
          </InputGroupButton>
        </InputGroupAddon>
      </InputGroup>
    </form>
  );
}

/** The footer of a chat that can't be answered from here: it says so, and hands over to WhatsApp. */
export function ReadOnlyFooter({ link, why }: { link: string | null; why?: string }) {
  return (
    <footer className="flex min-h-11 shrink-0 items-center gap-2 border-t border-hairline bg-surface px-4 pt-1.5 pb-[max(0.375rem,env(safe-area-inset-bottom))] max-md:min-h-14 max-md:pt-2 max-md:pb-[max(0.5rem,env(safe-area-inset-bottom))]">
      <LockSimpleIcon aria-hidden="true" className="size-3.5 shrink-0 text-placeholder" />
      <p className="min-w-0 flex-1 text-xs text-muted-foreground">{why ?? "Hanya baca"}</p>
      {link && (
        <Button variant="outline" render={<a href={link} target="_blank" rel="noreferrer noopener" />}>
          <WhatsappLogoIcon data-icon="inline-start" />
          Balas di WhatsApp
        </Button>
      )}
    </footer>
  );
}
