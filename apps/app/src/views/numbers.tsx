import { DeviceMobileIcon, GearSixIcon, LinkIcon, PlusIcon, PulseIcon, TrashIcon } from "@phosphor-icons/react";
import { toast } from "@ui-sdk/react/toast";
import { useContext, useState } from "react";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { NumberSettingsDialog } from "../components/number-settings.tsx";
import { api, revalidate, useResource } from "../lib/api.ts";
import { compact } from "../lib/format.ts";
import { href, linkClick, navigate } from "../lib/router.ts";
import type { Account, AccountList } from "../lib/types.ts";
import { healthOf } from "../lib/health.ts";
import { Button, IconButton } from "../ui/button.tsx";
import { Dot, Empty } from "../ui/misc.tsx";
import { Monogram, PAGE_BODY, PageHeader, ShellContext } from "../ui/page.tsx";
import { Tip } from "../ui/popups.tsx";

function Row({
  account,
  current,
  onLink,
  onEdit,
  onRemove,
}: {
  account: Account;
  current: boolean;
  onLink: () => void;
  onEdit: () => void;
  onRemove: () => void;
}) {
  const s = healthOf(account);
  const unanswered = account.counts?.unanswered ?? 0;
  const traits = account.policy.send ? "Balas dari dashboard" : "";
  return (
    <li className="group relative flex items-center gap-4 px-5 py-4 has-[a:hover]:bg-elevated">
      <Monogram label={account.label} size={40} />
      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        <a
          href={href(account.id)}
          onClick={linkClick}
          aria-current={current ? "true" : undefined}
          className="min-w-0 truncate text-sm font-semibold text-strong outline-none after:absolute after:inset-0 focus-visible:after:rounded-xl focus-visible:after:outline-2 focus-visible:after:-outline-offset-2 focus-visible:after:outline-brand"
        >
          {account.label}
          {current && <span className="ml-2 text-xs font-normal text-subtle"> Dibuka</span>}
        </a>
        <span className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-0.5 text-[13px] text-subtle">
          <span className="flex items-center gap-1.5">
            <Dot tone={s.tone} />
            <span className={s.tone === "ok" ? undefined : s.tone === "bad" ? "text-bad-text" : "text-warn-text"}>{s.label}</span>
          </span>
          {unanswered > 0 && <span className="tabular-nums">{compact(unanswered)} belum dibalas</span>}
          {traits && <span className="truncate max-sm:hidden">{traits}</span>}
        </span>
      </div>
      <div className="relative z-10 flex shrink-0 items-center gap-1">
        {s.parked ? (
          <Button size="sm" onClick={onLink} aria-label={`Tautkan ${account.label}`}>
            <LinkIcon />
            Tautkan
          </Button>
        ) : (
          s.tone !== "ok" && (
            <Button size="sm" render={<a href={href(account.id, "status")} onClick={linkClick} />} aria-label={`Status ${account.label}`}>
              <PulseIcon />
              Status
            </Button>
          )
        )}
        <Tip label="Atur nomor">
          <IconButton aria-label={`Atur ${account.label}`} size="sm" className="text-subtle hover:text-text" onClick={onEdit}>
            <GearSixIcon />
          </IconButton>
        </Tip>
        <Tip label="Hapus nomor">
          <IconButton aria-label={`Hapus ${account.label}`} size="sm" className="text-subtle hover:text-bad-text" onClick={onRemove}>
            <TrashIcon />
          </IconButton>
        </Tip>
      </div>
    </li>
  );
}

/** Every WhatsApp number on this wa-hub: its state, and adding, linking or removing one. */
export function NumbersView({ account }: { account: Account }) {
  const { addNumber } = useContext(ShellContext);
  const res = useResource<AccountList>("/accounts", { poll: 15_000 });
  const list = res.data?.accounts ?? [];
  const [removing, setRemoving] = useState<Account | null>(null);
  const [editing, setEditing] = useState<Account | null>(null);

  async function remove(a: Account) {
    try {
      await api(`/accounts/${encodeURIComponent(a.id)}`, { method: "DELETE" });
      toast(`${a.label} dihapus`);
      if (a.id === account.id) {
        const next = list.find((x) => x.id !== a.id);
        navigate(next ? href(next.id, "numbers") : "/app/", { replace: true });
      }
      await revalidate("/accounts", { fresh: true });
    } catch (e) {
      toast.error((e as Error).message);
    }
  }

  return (
    <>
      <PageHeader title="Nomor" icon={<DeviceMobileIcon />}>
        <Button size="sm" variant="primary" onClick={() => addNumber()}>
          <PlusIcon />
          Tambah nomor
        </Button>
      </PageHeader>
      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
        <div className={PAGE_BODY}>
          {list.length === 0 ? (
            <Empty icon={<DeviceMobileIcon />} action={<Button variant="primary" onClick={() => addNumber()}>Tambah nomor</Button>}>
              Belum ada nomor
            </Empty>
          ) : (
            <ul aria-label="Daftar nomor" className="flex flex-col divide-y divide-hairline overflow-hidden rounded-2xl bg-control card-edge">
              {list.map((a) => (
                <Row
                  key={a.id}
                  account={a}
                  current={a.id === account.id}
                  onLink={() => addNumber(a)}
                  onEdit={() => setEditing(a)}
                  onRemove={() => setRemoving(a)}
                />
              ))}
            </ul>
          )}
        </div>
      </div>
      <NumberSettingsDialog account={editing} onOpenChange={(o) => !o && setEditing(null)} />
      <AlertDialog open={removing != null} onOpenChange={(o) => !o && setRemoving(null)}>
        <AlertDialogContent size="sm">
          <AlertDialogHeader>
            <AlertDialogTitle className="[overflow-wrap:anywhere]">Hapus {removing?.label}?</AlertDialogTitle>
            <AlertDialogDescription>Pesan baru berhenti masuk. Arsip tetap ada. Lepas juga dari Perangkat tertaut di HP.</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Batal</AlertDialogCancel>
            <AlertDialogCancel
              variant="destructive"
              value="confirm"
              data-agent-confirm={`Hapus ${removing?.label}`}
              onClick={() => {
                if (removing) void remove(removing);
              }}
            >
              Hapus nomor
            </AlertDialogCancel>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
