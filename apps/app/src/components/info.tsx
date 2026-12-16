import type { ReactNode } from "react";
import { chatName, waNumber } from "../lib/format.ts";
import type { Chat } from "../lib/types.ts";
import { ChatAvatar } from "../ui/misc.tsx";

/** One property, label left and value right, as in Linear's issue sidebar. */
function Prop({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid min-h-8 grid-cols-[6rem_minmax(0,1fr)] items-center gap-2 text-sm">
      <dt className="text-subtle">{label}</dt>
      <dd className="flex min-w-0 items-center gap-1.5 text-text [&_svg]:size-3.5 [&_svg]:shrink-0">{children}</dd>
    </div>
  );
}

type InfoProps = { account: string; chat: Chat };

export const infoTitle = (chat: Chat) => (chat.kind === "group" ? "Info grup" : "Info kontak");

/** Who the chat is with, like WhatsApp Web's contact info: docked beside the thread on wide screens, in its place otherwise. */
export function InfoBody({ account, chat }: InfoProps) {
  const name = chatName(chat);
  const number = chat.kind === "dm" ? waNumber(chat.waId) : null;
  return (
    <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain pb-[env(safe-area-inset-bottom)]">
      <div className="flex items-center gap-3 px-4 pt-5 pb-4">
        <ChatAvatar account={account} chat={chat} size={40} />
        <div className="flex min-w-0 flex-col gap-0.5">
          <p className="line-clamp-2 text-base leading-5 font-semibold break-words text-strong [overflow-wrap:anywhere]">{name}</p>
          {chat.profileName && chat.profileName !== name && <p className="truncate text-xs text-subtle">~{chat.profileName}</p>}
        </div>
      </div>
      <dl className="flex flex-col px-4 pb-4">
        {number && number !== name && (
          <Prop label="Nomor">
            <span className="truncate tabular-nums">{number}</span>
          </Prop>
        )}
        {chat.kind === "group" && <Prop label="Jenis">Grup</Prop>}
      </dl>
    </div>
  );
}
