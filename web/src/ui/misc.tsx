import { Avatar, AvatarFallback, AvatarImage } from "@ui-sdk/react/avatar";
import { Toast, ToastAction, ToastRegion, ToastTitle } from "@ui-sdk/react/toast";
import { CloudSlashIcon, UserIcon, UsersThreeIcon } from "@phosphor-icons/react";
import { clsx } from "clsx";
import { Component, type ReactNode } from "react";
import { mediaUrl } from "../lib/api.ts";
import { Button } from "./button.tsx";
import { chatName, initials } from "../lib/format.ts";
import type { Chat } from "../lib/types.ts";

export function ChatAvatar({
  account,
  chat,
  size = 40,
  className,
}: {
  account: string;
  chat: Pick<Chat, "kind" | "title" | "savedName" | "profileName" | "waId" | "avatarKey">;
  size?: 28 | 32 | 40 | 64;
  /** Responsive size classes; they replace `size`. */
  className?: string;
}) {
  const name = chatName(chat);
  const named = chat.kind === "dm" && (chat.savedName || chat.profileName);
  const letters = named ? initials(name) : "";
  return (
    <Avatar
      aria-hidden="true"
      className={clsx("relative flex shrink-0 items-center justify-center overflow-hidden rounded-full bg-recessed font-medium text-label select-none", className)}
      style={className ? undefined : { width: size, height: size, fontSize: size >= 64 ? 20 : size >= 40 ? 14 : 11 }}
    >
      {chat.avatarKey && <AvatarImage src={mediaUrl(account, chat.avatarKey)} alt="" loading="lazy" decoding="async" draggable={false} className="size-full object-cover" />}
      <AvatarFallback className="flex size-full items-center justify-center">
        {chat.kind === "group" ? <UsersThreeIcon size="50%" /> : letters || <UserIcon size="50%" />}
      </AvatarFallback>
    </Avatar>
  );
}

export function Skeleton({ className }: { className?: string }) {
  return <span aria-hidden="true" className={clsx("skeleton block h-2", className)} />;
}

/** A calm, specific empty state: an icon and one line. */
export function Empty({ icon, children, action }: { icon: ReactNode; children: ReactNode; action?: ReactNode }) {
  return (
    <div className="flex flex-col items-center justify-center gap-3 px-6 py-16 text-center">
      <span className="text-subtle [&_svg]:size-5">{icon}</span>
      <p className="max-w-72 text-sm text-label text-pretty">{children}</p>
      {action}
    </div>
  );
}

export function Dot({ tone }: { tone: "ok" | "bad" | "warn" | "idle" }) {
  return (
    <span
      aria-hidden="true"
      className={clsx(
        "inline-block size-[7px] shrink-0 rounded-full",
        tone === "ok" ? "bg-ok" : tone === "bad" ? "bg-bad" : tone === "warn" ? "bg-warn" : "bg-inactive",
      )}
    />
  );
}

export function Toasts() {
  return (
    <ToastRegion
      side="bottom"
      align="end"
      data-agent-hidden
      className="fixed right-4 bottom-4 z-[60] h-(--toast-front-height) w-[min(340px,calc(100vw-2rem))] max-lg:bottom-[calc(4.5rem+env(safe-area-inset-bottom))] max-sm:right-4 max-sm:left-4 max-sm:w-auto"
    >
      {() => (
        <Toast className="absolute inset-x-0 bottom-0 flex h-(--toast-height) translate-y-[calc(var(--toast-index)*-8px+var(--toast-swipe-y,0px))] scale-[calc(1-var(--toast-index)*0.05)] items-center gap-3 overflow-hidden rounded-xl bg-control px-4 py-3 text-sm shadow-[0_0_0_1px_var(--line),var(--shadow-lg)] transition-[translate,scale,opacity,height] duration-500 ease-toast select-none data-ending-style:opacity-0 data-starting-style:translate-y-[calc(100%+1rem)] motion-reduce:transition-opacity [&:not([data-front])]:h-(--toast-front-height)">
          <ToastTitle className="min-w-0 flex-1 font-medium text-text" />
          <ToastAction className="h-[26px] shrink-0 rounded-md px-2 text-xs font-medium text-link hover:bg-tint data-pending:opacity-60" />
        </Toast>
      )}
    </ToastRegion>
  );
}

const BUBBLES = [
  { w: "56%", out: false },
  { w: "40%", out: false },
  { w: "48%", out: true },
  { w: "64%", out: false },
  { w: "32%", out: true },
];

export function ThreadSkeleton() {
  return (
    <div aria-busy="true" aria-label="Memuat pesan" className="mx-auto flex max-w-3xl flex-col justify-end gap-3 pt-10">
      {BUBBLES.map((b) => (
        <span key={b.w} className={clsx("flex", b.out ? "justify-end" : "justify-start")}>
          <span className="skeleton block h-9 rounded-[14px]" style={{ width: b.w }} />
        </span>
      ))}
    </div>
  );
}

// A lazy page whose file is gone (a deploy since this tab opened) offers a reload instead of a blank screen.
export class PageBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false };
  static getDerivedStateFromError() {
    return { failed: true };
  }
  render() {
    if (!this.state.failed) return this.props.children;
    return (
      <Empty icon={<CloudSlashIcon />} action={<Button onClick={() => location.reload()}>Muat ulang</Button>}>
        Halaman gagal dimuat
      </Empty>
    );
  }
}
