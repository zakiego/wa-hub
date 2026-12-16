import { toast } from "@ui-sdk/react/toast";
import { HardDrivesIcon, KeyIcon, PlugsConnectedIcon, PlugsIcon, PlusIcon, WarningCircleIcon } from "@phosphor-icons/react";
import { clsx } from "clsx";
import { useState, type ComponentType, type ReactNode } from "react";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
  AlertDialogTrigger,
} from "@/components/ui/alert-dialog";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import { Card, CardAction, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Empty, EmptyContent, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Field, FieldError, FieldGroup, FieldLabel, FieldLegend, FieldSet } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { api, post, useResource } from "../lib/api.ts";
import { compact, stamp } from "../lib/format.ts";
import { href, navigate } from "../lib/router.ts";
import type { Account, AccountList, ApiKey, Connection, Connections, McpServer } from "../lib/types.ts";
import { CopyButton } from "../ui/copy.tsx";
import { PageHeader } from "../ui/page.tsx";

export const CONNECTIONS = "/connections";

type SectionId = "apps" | "keys" | "sources";

const SECTIONS: Array<{
  id: SectionId;
  label: string;
  Icon: ComponentType<{ weight?: "regular" | "fill" }>;
}> = [
  { id: "apps", label: "Aplikasi", Icon: PlugsIcon },
  { id: "keys", label: "API key", Icon: KeyIcon },
  { id: "sources", label: "MCP", Icon: HardDrivesIcon },
];

/** One section: a card with its title, one short line and the primary action on top, its rows inside. */
function Section({ title, line, action, children }: { title: string; line?: string; action?: ReactNode; children: ReactNode }) {
  return (
    <div className="w-full max-w-[760px] px-4 py-6 md:px-8 md:py-8">
      <Card className="gap-0 py-0">
        <CardHeader className="gap-0.5 px-5 pt-5 pb-4">
          <CardTitle className={clsx(action && line && "max-sm:row-span-2 max-sm:self-center")}>{title}</CardTitle>
          {/* Beside an action on a phone the line has no room; the title and the button say enough. */}
          {line && <CardDescription className={clsx("text-sm text-subtle", action && "max-sm:hidden")}>{line}</CardDescription>}
          {action && <CardAction className="self-center">{action}</CardAction>}
        </CardHeader>
        {children}
      </Card>
    </div>
  );
}

/** The rows of a section, a hairline between two. */
function Rows({ label, children }: { label: string; children: ReactNode[] }) {
  return (
    <div role="list" aria-label={label} className="divide-y divide-hairline border-t border-hairline px-5">
      {children.map((row, i) => (
        <div role="listitem" key={i}>
          {row}
        </div>
      ))}
    </div>
  );
}

/** One row: the name with a mono id or url under it, tags below, actions on the right (under it on a phone). */
function Row({ title, meta, tags, children }: { title: ReactNode; meta: ReactNode; tags?: ReactNode; children: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center gap-x-6 gap-y-3 py-4">
      <div className="flex min-w-[min(100%,14rem)] flex-1 flex-col gap-1">
        <div className="line-clamp-2 text-sm font-medium text-strong [overflow-wrap:anywhere]">{title}</div>
        <div className="flex min-w-0 items-baseline gap-1 text-xs text-subtle tabular-nums">{meta}</div>
        {tags && <div className="mt-1 flex flex-wrap gap-1">{tags}</div>}
      </div>
      <div className="ml-auto flex flex-wrap items-center justify-end gap-x-5 gap-y-2">{children}</div>
    </div>
  );
}

/** The accounts a key or app reaches, as small neutral tags. */
function AccountTags({ ids, labels }: { ids: string[]; labels: Map<string, string> }) {
  const names = ids.includes("*") ? ["Semua nomor"] : ids.map((id) => labels.get(id) ?? id);
  return names.map((n) => (
    <Badge key={n} variant="secondary" className="h-[22px] max-w-full rounded-md px-1.5 font-normal text-label ring-1 ring-hairline" title={n}>
      <span className="truncate">{n}</span>
    </Badge>
  ));
}

/** A mono id or url, cut to fit, then when it was last used. */
function Meta({ mono, used }: { mono: string; used: string }) {
  return (
    <>
      <span translate="no" className="min-w-0 truncate font-mono">
        {mono}
      </span>
      <span className="shrink-0 whitespace-nowrap">· {used}</span>
    </>
  );
}

/** A read-only value with a copy button: the MCP URL, a new key. */
function CopyField({ id, label, value, copyLabel, done, wrap }: { id: string; label?: string; value: string; copyLabel: string; done: string; wrap?: boolean }) {
  return (
    <div className="flex flex-col gap-1.5">
      {label && (
        <span id={id} className="text-xs font-medium text-label">
          {label}
        </span>
      )}
      <div aria-labelledby={label ? id : undefined} role="group" className="flex min-h-9 items-center gap-1 rounded-xl bg-tint py-1 pr-1 pl-3 shadow-[inset_0_0_0_1px_var(--line)]">
        <code
          translate="no"
          className={wrap ? "min-w-0 flex-1 py-1 font-mono text-xs break-all text-text select-all" : "min-w-0 flex-1 truncate font-mono text-xs text-text select-all"}
        >
          {value}
        </code>
        <CopyButton text={value} label={copyLabel} done={done} />
      </div>
    </div>
  );
}

/** An empty state: one icon tile, one line, the primary action. `bare` when it stands outside a card. */
function None({ icon, children, action, bare }: { icon: ReactNode; children: ReactNode; action?: ReactNode; bare?: boolean }) {
  return (
    <Empty className={bare ? "gap-4 px-5 py-16" : "gap-4 rounded-none border-t border-solid border-hairline px-5 py-12"}>
      <EmptyHeader className="gap-3">
        <EmptyMedia variant="icon" className="mb-0 size-10 rounded-xl bg-tint text-label shadow-[inset_0_0_0_1px_var(--hairline)] [&_svg:not([class*='size-'])]:size-5">
          {icon}
        </EmptyMedia>
        <EmptyTitle className="text-sm font-normal text-subtle">{children}</EmptyTitle>
      </EmptyHeader>
      {action && <EmptyContent>{action}</EmptyContent>}
    </Empty>
  );
}

/** One on/off setting: its name beside the switch, the same in both states. */
function Toggle({ label, checked, onChange, name }: { label: string; checked: boolean; onChange: (next: boolean) => void; name: string }) {
  return (
    <Field orientation="horizontal" className="w-auto gap-2">
      <FieldLabel className="text-xs font-normal whitespace-nowrap text-muted-foreground">{label}</FieldLabel>
      <Switch checked={checked} onCheckedChange={(c) => onChange(c)} aria-label={`${label}: ${name}`} />
    </Field>
  );
}

/** A step that's hard to undo asks once before it happens. */
function Confirm({
  triggerLabel,
  trigger,
  title,
  body,
  action,
  onConfirm,
}: {
  triggerLabel: string;
  trigger: string;
  title: string;
  body: string;
  action: string;
  onConfirm: () => void;
}) {
  return (
    <AlertDialog>
      <AlertDialogTrigger render={<Button variant="outline" size="sm" aria-label={triggerLabel} />}>{trigger}</AlertDialogTrigger>
      <AlertDialogContent size="sm">
        <AlertDialogHeader>
          <AlertDialogTitle className="[overflow-wrap:anywhere]">{title}</AlertDialogTitle>
          <AlertDialogDescription>{body}</AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>Batal</AlertDialogCancel>
          <AlertDialogCancel variant="destructive" value="confirm" data-agent-confirm={title} onClick={onConfirm}>
            {action}
          </AlertDialogCancel>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  );
}

/** A switch whose "on" reaches outside wa-hub: turning it on asks first, turning it off doesn't. */
function GuardedToggle({
  label,
  name,
  on,
  title,
  body,
  agent,
  onChange,
}: {
  label: string;
  name: string;
  on: boolean;
  title: string;
  body: string;
  agent: string;
  onChange: (next: boolean) => void;
}) {
  const [asking, setAsking] = useState(false);
  return (
    <>
      <Toggle label={label} name={name} checked={on} onChange={(next) => (next ? setAsking(true) : onChange(false))} />
      <Dialog open={asking} onOpenChange={setAsking}>
        <DialogContent showCloseButton={false} className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle className="[overflow-wrap:anywhere]">{title}</DialogTitle>
            <DialogDescription>{body}</DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="outline" onClick={() => setAsking(false)}>
              Batal
            </Button>
            <Button
              data-agent-confirm={agent}
              onClick={() => {
                setAsking(false);
                onChange(true);
              }}
            >
              Izinkan
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}

function useActions(reload: () => Promise<void>) {
  return async (run: () => Promise<unknown>, done?: string) => {
    try {
      await run();
      if (done) toast(done);
    } catch (e) {
      toast.error((e as Error).message);
    }
    await reload();
  };
}

type Act = ReturnType<typeof useActions>;

function SendToggle({ name, on, path, act }: { name: string; on: boolean; path: string; act: Act }) {
  return (
    <GuardedToggle
      label="Boleh kirim"
      name={name}
      on={on}
      title={`Izinkan ${name} mengirim pesan?`}
      body="Pesan terkirim dari nomor WhatsApp-mu."
      agent={`Mengizinkan ${name} mengirim pesan WhatsApp`}
      onChange={(send) => void act(() => api(path, { method: "PATCH", body: JSON.stringify({ send }) }))}
    />
  );
}

function AppRow({ c, labels, tz, now, act }: { c: Connection; labels: Map<string, string>; tz: string; now: number; act: Act }) {
  const used = c.lastUsedAt ? `dipakai ${stamp(c.lastUsedAt, now, tz)}` : "belum dipakai";
  const path = `${CONNECTIONS}/${encodeURIComponent(c.id)}`;
  return (
    <Row title={c.client} meta={<Meta mono={c.host} used={used} />} tags={<AccountTags ids={c.accounts} labels={labels} />}>
      <SendToggle name={c.client} on={c.scopes.includes("send")} path={path} act={act} />
      <Confirm
        trigger="Cabut"
        triggerLabel={`Cabut ${c.client}`}
        title={`Cabut akses ${c.client}?`}
        body="Aplikasi ini harus dihubungkan ulang."
        action="Cabut"
        onConfirm={() => void act(() => api(path, { method: "DELETE" }), `Akses ${c.client} dicabut`)}
      />
    </Row>
  );
}

function KeyRow({ k, labels, tz, now, act }: { k: ApiKey; labels: Map<string, string>; tz: string; now: number; act: Act }) {
  const used = k.lastUsedAt ? `dipakai ${stamp(k.lastUsedAt, now, tz)}` : "belum dipakai";
  const path = `/keys/${encodeURIComponent(k.id)}`;
  return (
    <Row title={k.name} meta={<Meta mono={k.id} used={used} />} tags={<AccountTags ids={k.accounts} labels={labels} />}>
      <SendToggle name={k.name} on={k.scopes.includes("send")} path={path} act={act} />
      <Confirm
        trigger="Cabut"
        triggerLabel={`Cabut ${k.name}`}
        title={`Cabut key ${k.name}?`}
        body="Key ini langsung berhenti berfungsi."
        action="Cabut"
        onConfirm={() => void act(() => api(path, { method: "DELETE" }), `Key ${k.name} dicabut`)}
      />
    </Row>
  );
}

function ServerRow({ s, act }: { s: McpServer; act: Act }) {
  const path = `/servers/${encodeURIComponent(s.name)}`;
  const patch = (body: Partial<Pick<McpServer, "enabled" | "allowWrite">>) => void act(() => api(path, { method: "PATCH", body: JSON.stringify(body) }));
  return (
    <Row
      title={s.name}
      meta={
        <span translate="no" className="min-w-0 truncate font-mono" title={s.url}>
          {s.url}
        </span>
      }
    >
      <GuardedToggle
        label="Boleh menulis"
        name={s.name}
        on={s.allowWrite}
        title={`Izinkan penasihat menulis ke ${s.name}?`}
        body="Ia bisa mengubah data di sana saat kamu memintanya."
        agent={`Mengizinkan penasihat menulis ke ${s.name}`}
        onChange={(allowWrite) => patch({ allowWrite })}
      />
      <Toggle label="Aktif" name={s.name} checked={s.enabled} onChange={(enabled) => patch({ enabled })} />
      <Confirm
        trigger="Hapus"
        triggerLabel={`Hapus ${s.name}`}
        title={`Hapus ${s.name}?`}
        body="Penasihat berhenti membaca MCP ini."
        action="Hapus"
        onConfirm={() => void act(() => api(path, { method: "DELETE" }), `${s.name} dihapus`)}
      />
    </Row>
  );
}

/** A new key: named, tied to accounts, reading only unless send is ticked. The key itself is shown once. */
function NewKey({ accounts, onDone, primary }: { accounts: Account[]; onDone: () => Promise<void>; primary?: boolean }) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [picked, setPicked] = useState<string[]>([]);
  const [send, setSend] = useState(false);
  const [token, setToken] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  function close(next: boolean) {
    setOpen(next);
    if (!next) {
      setName("");
      setPicked([]);
      setSend(false);
      setToken(null);
      setError(null);
    }
  }

  async function create() {
    setSaving(true);
    setError(null);
    try {
      const out = await post<{ token: string }>("/keys", {
        name: name.trim(),
        accounts: picked,
        send,
      });
      setToken(out.token);
      await onDone();
    } catch (e) {
      setError((e as Error).message);
    }
    setSaving(false);
  }

  return (
    <>
      <Button variant={primary ? "default" : "outline"} onClick={() => setOpen(true)}>
        <PlusIcon data-icon="inline-start" />
        Buat key
      </Button>
      <Dialog open={open} onOpenChange={close}>
        <DialogContent className="sm:max-w-sm">
          {token ? (
            <>
              <DialogHeader>
                <DialogTitle>Simpan key ini sekarang</DialogTitle>
              </DialogHeader>
              <CopyField id="new-key" value={token} copyLabel="Salin key" done="Key tersalin" wrap />
              <p className="flex items-center gap-1.5 text-sm text-warn-text">
                <WarningCircleIcon aria-hidden="true" className="size-4 shrink-0" />
                Hanya tampil sekali, salin sebelum menutup
              </p>
              <DialogFooter>
                <Button
                  onClick={async () => {
                    try {
                      await navigator.clipboard.writeText(token);
                      toast("Key tersalin");
                    } catch {
                      toast.error("Tidak bisa menyalin, salin dari kolom di atas");
                      return;
                    }
                    close(false);
                  }}
                >
                  Salin dan tutup
                </Button>
              </DialogFooter>
            </>
          ) : (
            <form
              className="flex flex-col gap-4"
              onSubmit={(e) => {
                e.preventDefault();
                void create();
              }}
            >
              <DialogHeader>
                <DialogTitle>Key baru</DialogTitle>
              </DialogHeader>
              <FieldGroup>
                <Field data-invalid={error ? true : undefined}>
                  <FieldLabel htmlFor="key-name">Nama</FieldLabel>
                  <Input
                    id="key-name"
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    maxLength={60}
                    placeholder="palui"
                    autoComplete="off"
                    required
                    aria-invalid={error ? true : undefined}
                  />
                  {error && <FieldError>{error}</FieldError>}
                </Field>
                <FieldSet>
                  <FieldLegend variant="label">Nomor</FieldLegend>
                  {accounts.map((a) => (
                    <Field key={a.id} orientation="horizontal">
                      <Checkbox
                        id={`key-acc-${a.id}`}
                        checked={picked.includes(a.id)}
                        onCheckedChange={(c) => setPicked((p) => (c === true ? [...p, a.id] : p.filter((x) => x !== a.id)))}
                      />
                      <FieldLabel htmlFor={`key-acc-${a.id}`} className="font-normal">
                        {a.label}
                      </FieldLabel>
                    </Field>
                  ))}
                </FieldSet>
                <Field orientation="horizontal">
                  <Checkbox id="key-send" checked={send} onCheckedChange={(c) => setSend(c === true)} />
                  <FieldLabel htmlFor="key-send" className="font-normal">
                    Boleh kirim pesan
                  </FieldLabel>
                </Field>
              </FieldGroup>
              <DialogFooter>
                <Button type="button" variant="outline" onClick={() => close(false)}>
                  Batal
                </Button>
                <Button type="submit" disabled={!name.trim() || picked.length === 0 || saving}>
                  Buat
                </Button>
              </DialogFooter>
            </form>
          )}
        </DialogContent>
      </Dialog>
    </>
  );
}

/** A new MCP server for the advisor to read. It starts read-only. */
function NewServer({ onDone, primary }: { onDone: () => Promise<void>; primary?: boolean }) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const [auth, setAuth] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);

  function close(next: boolean) {
    setOpen(next);
    if (!next) {
      setName("");
      setUrl("");
      setAuth("");
      setError(null);
    }
  }

  async function save() {
    setSaving(true);
    setError(null);
    try {
      const out = await post<{
        tools?: number;
        readOnly?: number;
        error?: string;
      }>("/servers", {
        name: name.trim().toLowerCase(),
        url: url.trim(),
        auth: auth.trim(),
      });
      await onDone();
      close(false);
      if (out.error) toast.error("Tersimpan, tapi belum bisa dihubungi");
      else if (out.tools != null) toast(`${out.readOnly} dari ${out.tools} alat bisa dibaca`);
    } catch (e) {
      setError((e as Error).message);
    }
    setSaving(false);
  }

  return (
    <>
      <Button variant={primary ? "default" : "outline"} onClick={() => setOpen(true)}>
        <PlusIcon data-icon="inline-start" />
        Tambah MCP
      </Button>
      <Dialog open={open} onOpenChange={close}>
        <DialogContent className="sm:max-w-sm">
          <form
            className="flex flex-col gap-4"
            onSubmit={(e) => {
              e.preventDefault();
              void save();
            }}
          >
            <DialogHeader>
              <DialogTitle>MCP baru</DialogTitle>
            </DialogHeader>
            <FieldGroup>
              <Field data-invalid={error ? true : undefined}>
                <FieldLabel htmlFor="src-name">Nama</FieldLabel>
                <Input
                  id="src-name"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  maxLength={31}
                  pattern="[a-zA-Z0-9][a-zA-Z0-9-]*"
                  placeholder="mcp-hub"
                  autoComplete="off"
                  autoCapitalize="none"
                  required
                  aria-invalid={error ? true : undefined}
                />
                {error && <FieldError>{error}</FieldError>}
              </Field>
              <Field>
                <FieldLabel htmlFor="src-url">URL MCP</FieldLabel>
                <Input
                  id="src-url"
                  value={url}
                  onChange={(e) => setUrl(e.target.value)}
                  type="url"
                  inputMode="url"
                  placeholder="https://mcp-hub.zakiego.com/mcp"
                  autoComplete="off"
                  required
                />
              </Field>
              <Field>
                <FieldLabel htmlFor="src-auth">Token</FieldLabel>
                <Input id="src-auth" value={auth} onChange={(e) => setAuth(e.target.value)} type="password" placeholder="Opsional" autoComplete="off" />
              </Field>
            </FieldGroup>
            <DialogFooter>
              <Button type="button" variant="outline" onClick={() => close(false)}>
                Batal
              </Button>
              <Button type="submit" disabled={!name.trim() || !url.trim() || saving}>
                Simpan
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </>
  );
}

export function ConnectionsView({ account, params }: { account: Account; params: URLSearchParams }) {
  const res = useResource<Connections>(CONNECTIONS, { poll: 60_000 });
  const accounts = useResource<AccountList>("/accounts", { maxAge: 60_000 }).data?.accounts ?? [];
  const act = useActions(res.reload);
  const tz = account.policy.timezone;
  const labels = new Map(accounts.map((a) => [a.id, a.label]));
  const now = Date.now();
  const d = res.data;

  if (!d) {
    return (
      <>
        <PageHeader title="Koneksi" icon={<PlugsConnectedIcon />} />
        {res.error ? (
          <None
            icon={<WarningCircleIcon />}
            bare
            action={
              <Button variant="outline" onClick={() => res.reload()}>
                Coba lagi
              </Button>
            }
          >
            {res.error.status === 503 ? "Koneksi belum diaktifkan di server ini" : res.error.message}
          </None>
        ) : (
          <div aria-busy="true" aria-label="Memuat koneksi" className="flex min-h-0 flex-1 max-md:flex-col">
            <div className="flex shrink-0 flex-col gap-1 p-3 max-md:px-4 max-md:pt-4 max-md:pb-0 md:w-[220px]">
              <Skeleton className="h-9 w-full rounded-full md:hidden" />
              {[0, 1, 2].map((i) => (
                <Skeleton key={i} className="h-8 w-full rounded-lg max-md:hidden" />
              ))}
            </div>
            <div className="flex w-full max-w-[760px] flex-col gap-4 px-4 py-6 md:px-8 md:py-8">
              <Skeleton className="h-44 w-full rounded-2xl" />
            </div>
          </div>
        )}
      </>
    );
  }

  const counts: Record<SectionId, number> = {
    apps: d.connections.length,
    keys: d.keys?.length ?? 0,
    sources: d.servers?.length ?? 0,
  };
  const shown = SECTIONS.filter((x) => (x.id === "apps" ? d.mcpUrl != null : x.id === "keys" ? d.keys != null : d.servers != null));
  const asked = params.get("tab");
  const tab = shown.find((x) => x.id === asked)?.id ?? shown[0]?.id ?? "apps";

  return (
    <>
      <PageHeader title="Koneksi" icon={<PlugsConnectedIcon />} />
      <Tabs
        value={tab}
        onValueChange={(v) =>
          v &&
          navigate(
            href(account.id, "connections", {
              tab: v === shown[0]?.id ? null : (v as string),
            }),
            { replace: true },
          )
        }
        orientation="vertical"
        className="min-h-0 flex-1 gap-0 max-md:flex-col"
      >
        <TabsList
          aria-label="Bagian koneksi"
          className={clsx(
            "shrink-0",
            // Phones: a pill segmented control across the top.
            "max-md:mx-4 max-md:mt-4 max-md:h-9! max-md:w-[calc(100%-2rem)] max-md:flex-row! max-md:rounded-full max-md:bg-tint max-md:p-[3px] max-md:shadow-[inset_0_0_0_1px_var(--hairline)]",
            // Wider: the section sidebar, 32px rows, the active one a raised chip.
            "md:w-[220px] md:items-stretch md:justify-start md:gap-0.5 md:rounded-none md:bg-transparent md:p-3",
          )}
        >
          {shown.map(({ id, label, Icon }) => (
            <TabsTrigger
              key={id}
              value={id}
              className={clsx(
                "gap-2 text-label! transition-[background-color,box-shadow,color] duration-150 ease-out after:hidden! hover:text-text! focus-visible:ring-0! focus-visible:outline-2! focus-visible:outline-brand! data-[selected]:border-transparent! data-[selected]:bg-surface! data-[selected]:text-strong! data-[selected]:shadow-[0_0_0_1px_var(--line),var(--shadow-xs)]! motion-reduce:transition-none",
                "max-md:h-full! max-md:rounded-full! max-md:px-3",
                "md:h-8! md:flex-none md:justify-start md:rounded-lg! md:px-2.5! md:hover:bg-tint! md:data-[selected]:hover:bg-surface!",
              )}
            >
              <span className="max-md:hidden">
                <Icon weight={tab === id ? "fill" : "regular"} />
              </span>
              <span className="min-w-0 truncate md:flex-1 md:text-left">{label}</span>
              {counts[id] > 0 && <span className="text-xs font-normal text-subtle tabular-nums">{compact(counts[id])}</span>}
            </TabsTrigger>
          ))}
        </TabsList>

        <div className="min-h-0 min-w-0 flex-1 overflow-y-auto">
          {d.mcpUrl != null && (
            <TabsContent value="apps">
              <Section title="Aplikasi" line="Hubungkan Claude atau klien MCP lain lewat URL ini">
                <div className="px-5 pb-5">
                  <CopyField id="mcp-url" label="URL MCP" value={d.mcpUrl} copyLabel="Salin URL MCP" done="URL tersalin" />
                </div>
                {d.connections.length === 0 ? (
                  <None icon={<PlugsIcon />}>Belum ada aplikasi terhubung</None>
                ) : (
                  <Rows label="Aplikasi terhubung">
                    {d.connections.map((c) => (
                      <AppRow key={c.id} c={c} labels={labels} tz={tz} now={now} act={act} />
                    ))}
                  </Rows>
                )}
              </Section>
            </TabsContent>
          )}

          {d.keys && (
            <TabsContent value="keys">
              <Section title="API key" line="Untuk skrip dan layanan yang memanggil REST" action={d.keys.length > 0 && <NewKey accounts={accounts} onDone={res.reload} primary />}>
                {d.keys.length === 0 ? (
                  <None icon={<KeyIcon />} action={<NewKey accounts={accounts} onDone={res.reload} primary />}>
                    Belum ada key
                  </None>
                ) : (
                  <Rows label="API key">
                    {d.keys.map((k) => (
                      <KeyRow key={k.id} k={k} labels={labels} tz={tz} now={now} act={act} />
                    ))}
                  </Rows>
                )}
              </Section>
            </TabsContent>
          )}

          {d.servers && (
            <TabsContent value="sources">
              <Section title="MCP" line="Server yang dibaca penasihat balasan" action={d.servers.length > 0 && <NewServer onDone={res.reload} primary />}>
                {d.servers.length === 0 ? (
                  <None icon={<HardDrivesIcon />} action={<NewServer onDone={res.reload} primary />}>
                    {d.advisor?.on ? "Belum ada MCP" : "Penasihat belum aktif di server ini"}
                  </None>
                ) : (
                  <Rows label="MCP">
                    {d.servers.map((s) => (
                      <ServerRow key={s.name} s={s} act={act} />
                    ))}
                  </Rows>
                )}
              </Section>
            </TabsContent>
          )}
        </div>
      </Tabs>
    </>
  );
}
