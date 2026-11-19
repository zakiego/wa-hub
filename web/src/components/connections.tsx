import { CheckIcon, CopyIcon } from "@phosphor-icons/react";
import {
  AlertDialog,
  AlertDialogBackdrop,
  AlertDialogClose,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@ui-sdk/react/alert-dialog";
import { toast } from "@ui-sdk/react/toast";
import { clsx } from "clsx";
import { useEffect, useState, type ReactNode } from "react";
import { api, useResource } from "../lib/api.ts";
import { stamp } from "../lib/format.ts";
import type { AccountList, Connection, Connections } from "../lib/types.ts";
import { Button, buttonClass, IconButton } from "../ui/button.tsx";

export const CONNECTIONS = "/connections";

const HIDDEN = "opacity-0 motion-safe:scale-[0.8] motion-safe:blur-[2px]";

function CopyUrl({ url }: { url: string }) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const t = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(t);
  }, [copied]);
  return (
    <span className="flex min-w-0 items-center justify-end gap-1">
      <code translate="no" className="truncate font-mono text-xs text-text">
        {url}
      </code>
      <IconButton
        size="sm"
        aria-label="Salin URL MCP"
        className="text-subtle"
        onClick={async () => {
          try {
            await navigator.clipboard.writeText(url);
            setCopied(true);
          } catch {
            toast.error("Tidak bisa menyalin");
          }
        }}
      >
        <span className="relative size-4 [&>svg]:absolute [&>svg]:inset-0 [&>svg]:transition-[opacity,scale,filter] [&>svg]:duration-150 [&>svg]:ease-(--ease-out)">
          <CopyIcon aria-hidden="true" className={clsx(copied && HIDDEN)} />
          <CheckIcon aria-hidden="true" className={clsx("text-ok", !copied && HIDDEN)} />
        </span>
      </IconButton>
      <span role="status" className="sr-only">
        {copied ? "URL tersalin" : ""}
      </span>
    </span>
  );
}

function ConnectionRow({ c, labels, tz, now, onRevoke }: { c: Connection; labels: Map<string, string>; tz: string; now: number; onRevoke: () => void }) {
  const used = c.lastUsedAt ? `dipakai ${stamp(c.lastUsedAt, now, tz)}` : "belum dipakai";
  return (
    <li className="flex min-h-12 items-center justify-between gap-4 border-t border-hairline py-2 text-[13px]">
      <div className="min-w-0">
        <p className="line-clamp-2 text-text [overflow-wrap:anywhere]">
          {c.client} <span className="text-xs text-subtle">{c.host}</span>
        </p>
        <p className="text-xs text-subtle tabular-nums [overflow-wrap:anywhere]">
          {c.accounts.map((id) => labels.get(id) ?? id).join(", ")} <span className="whitespace-nowrap">· {used}</span>
        </p>
      </div>
      <AlertDialog>
        <AlertDialogTrigger aria-label={`Cabut ${c.client}`} className={buttonClass("secondary", "sm")}>
          Cabut
        </AlertDialogTrigger>
        <AlertDialogBackdrop className="fixed inset-0 z-40 bg-(--scrim) transition-opacity duration-150 data-starting-style:opacity-0 data-ending-style:opacity-0 motion-reduce:transition-none" />
        <AlertDialogContent className="popup fixed top-16 left-1/2 z-50 flex w-[min(24rem,calc(100vw-2rem))] -translate-x-1/2 flex-col gap-5 rounded-xl bg-control p-6 text-text shadow-[0_0_0_1px_var(--line),var(--shadow-lg)] outline-none [--transform-origin:top]">
          <div className="flex flex-col gap-1.5">
            <AlertDialogTitle className="text-base font-semibold text-strong [overflow-wrap:anywhere]">Cabut akses {c.client}?</AlertDialogTitle>
            <AlertDialogDescription className="text-[13px] text-label">Aplikasi ini harus dihubungkan ulang untuk membaca lagi.</AlertDialogDescription>
          </div>
          <div className="flex justify-end gap-2">
            <AlertDialogClose className={buttonClass("ghost")}>Batal</AlertDialogClose>
            <AlertDialogClose value="confirm" className={buttonClass("danger")} data-agent-confirm={`Mencabut akses ${c.client} ke arsip WhatsApp`} onClick={onRevoke}>
              Cabut
            </AlertDialogClose>
          </div>
        </AlertDialogContent>
      </AlertDialog>
    </li>
  );
}

export function McpSection({ tz, frame }: { tz: string; frame: (children: ReactNode) => ReactNode }) {
  const res = useResource<Connections>(CONNECTIONS, { poll: 60_000 });
  const accounts = useResource<AccountList>("/accounts", { maxAge: 60_000 }).data?.accounts ?? [];
  // 503 or 404: this server has OAuth off, or predates it.
  if (res.error?.status === 503 || res.error?.status === 404 || (!res.data && !res.error)) return null;
  const labels = new Map(accounts.map((a) => [a.id, a.label]));
  const now = Date.now();

  async function revoke(c: Connection) {
    try {
      await api(`${CONNECTIONS}/${encodeURIComponent(c.id)}`, { method: "DELETE" });
      toast(`Akses ${c.client} dicabut`);
    } catch (e) {
      toast.error((e as Error).message);
    }
    await res.reload();
  }

  if (!res.data) {
    return frame(
      <div className="flex min-h-10 items-center justify-between gap-4 py-2 text-[13px]">
        <p className="text-bad-text">{res.error?.message}</p>
        <Button size="sm" onClick={() => res.reload()}>
          Coba lagi
        </Button>
      </div>,
    );
  }
  return frame(
    <>
      <div className="flex min-h-10 items-center justify-between gap-4 py-2 text-[13px]">
        <span className="shrink-0 text-label">URL</span>
        <CopyUrl url={res.data.mcpUrl} />
      </div>
      {res.data.connections.length === 0 ? (
        <p className="flex min-h-10 items-center border-t border-hairline py-2 text-[13px] text-subtle">Belum ada aplikasi terhubung</p>
      ) : (
        <ul aria-label="Aplikasi terhubung">
          {res.data.connections.map((c) => (
            <ConnectionRow key={c.id} c={c} labels={labels} tz={tz} now={now} onRevoke={() => void revoke(c)} />
          ))}
        </ul>
      )}
    </>,
  );
}
