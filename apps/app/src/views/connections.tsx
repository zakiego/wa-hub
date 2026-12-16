import { toast } from "@ui-sdk/react/toast";
import { HardDrivesIcon, KeyIcon, PlugsConnectedIcon, PlugsIcon, PlusIcon, WarningCircleIcon } from "@phosphor-icons/react";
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
import { Card, CardAction, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Empty, EmptyContent, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { Field, FieldError, FieldGroup, FieldLabel, FieldLegend, FieldSet } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Item, ItemActions, ItemContent, ItemDescription, ItemGroup, ItemSeparator, ItemTitle } from "@/components/ui/item";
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

const SECTIONS: Array<{ id: SectionId; label: string; Icon: ComponentType<{ weight?: "regular" | "fill" }> }> = [
  { id: "apps", label: "Aplikasi", Icon: PlugsIcon },
  { id: "keys", label: "API key", Icon: KeyIcon },
  { id: "sources", label: "MCP", Icon: HardDrivesIcon },
];

/** One section: a card with its title and action on top, its rows inside. */
function Section({ title, action, children }: { title: string; action?: ReactNode; children: ReactNode }) {
  return (
    <div className="w-full max-w-[760px] px-4 py-6 md:px-8 md:py-7">
      <Card>
        <CardHeader>
          <CardTitle>{title}</CardTitle>
          {action && <CardAction>{action}</CardAction>}
        </CardHeader>
        <CardContent>{children}</CardContent>
      </Card>
    </div>
  );
}

/** The rows of a section, a hairline between two. */
function Rows({ label, children }: { label: string; children: ReactNode[] }) {
  return (
    <ItemGroup aria-label={label} className="gap-0">
      {children.map((row, i) => (
        <div role="listitem" key={i} className="flex flex-col">
          {i > 0 && <ItemSeparator className="my-0" />}
          {row}
        </div>
      ))}
    </ItemGroup>
  );
}

function None({ icon, children, action }: { icon: ReactNode; children: ReactNode; action?: ReactNode }) {
  return (
    <Empty className="py-10">
      <EmptyHeader>
        <EmptyMedia variant="icon">{icon}</EmptyMedia>
        <EmptyTitle className="text-sm font-normal text-muted-foreground">{children}</EmptyTitle>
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
function Confirm({ triggerLabel, trigger, title, body, action, onConfirm }: { triggerLabel: string; trigger: string; title: string; body: string; action: string; onConfirm: () => void }) {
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
function GuardedToggle({ label, name, on, title, body, agent, onChange }: { label: string; name: string; on: boolean; title: string; body: string; agent: string; onChange: (next: boolean) => void }) {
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

const accountsLine = (ids: string[], labels: Map<string, string>) => (ids.includes("*") ? "Semua akun" : ids.map((id) => labels.get(id) ?? id).join(", "));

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
    <Item size="sm" className="px-0">
      <ItemContent className="min-w-[min(100%,13rem)]">
        <ItemTitle className="line-clamp-2 block [overflow-wrap:anywhere]">
          {c.client} <span className="text-xs font-normal text-muted-foreground">{c.host}</span>
        </ItemTitle>
        <ItemDescription className="text-xs tabular-nums [overflow-wrap:anywhere]">
          {accountsLine(c.accounts, labels)} <span className="whitespace-nowrap">· {used}</span>
        </ItemDescription>
      </ItemContent>
      <ItemActions className="ml-auto flex-wrap justify-end gap-4">
        <SendToggle name={c.client} on={c.scopes.includes("send")} path={path} act={act} />
        <Confirm
          trigger="Cabut"
          triggerLabel={`Cabut ${c.client}`}
          title={`Cabut akses ${c.client}?`}
          body="Aplikasi ini harus dihubungkan ulang."
          action="Cabut"
          onConfirm={() => void act(() => api(path, { method: "DELETE" }), `Akses ${c.client} dicabut`)}
        />
      </ItemActions>
    </Item>
  );
}

function KeyRow({ k, labels, tz, now, act }: { k: ApiKey; labels: Map<string, string>; tz: string; now: number; act: Act }) {
  const used = k.lastUsedAt ? `dipakai ${stamp(k.lastUsedAt, now, tz)}` : "belum dipakai";
  const path = `/keys/${encodeURIComponent(k.id)}`;
  return (
    <Item size="sm" className="px-0">
      <ItemContent className="min-w-[min(100%,13rem)]">
        <ItemTitle className="line-clamp-2 block [overflow-wrap:anywhere]">{k.name}</ItemTitle>
        <ItemDescription className="text-xs tabular-nums [overflow-wrap:anywhere]">
          {accountsLine(k.accounts, labels)} <span className="whitespace-nowrap">· {used}</span>
        </ItemDescription>
      </ItemContent>
      <ItemActions className="ml-auto flex-wrap justify-end gap-4">
        <SendToggle name={k.name} on={k.scopes.includes("send")} path={path} act={act} />
        <Confirm
          trigger="Cabut"
          triggerLabel={`Cabut ${k.name}`}
          title={`Cabut key ${k.name}?`}
          body="Key ini langsung berhenti berfungsi."
          action="Cabut"
          onConfirm={() => void act(() => api(path, { method: "DELETE" }), `Key ${k.name} dicabut`)}
        />
      </ItemActions>
    </Item>
  );
}

function ServerRow({ s, act }: { s: McpServer; act: Act }) {
  const path = `/servers/${encodeURIComponent(s.name)}`;
  const patch = (body: Partial<Pick<McpServer, "enabled" | "allowWrite">>) => void act(() => api(path, { method: "PATCH", body: JSON.stringify(body) }));
  return (
    <Item size="sm" className="px-0">
      <ItemContent className="min-w-[min(100%,13rem)]">
        <ItemTitle className="block truncate">{s.name}</ItemTitle>
        <ItemDescription translate="no" className="truncate font-mono text-xs">
          {s.url}
        </ItemDescription>
      </ItemContent>
      <ItemActions className="ml-auto flex-wrap justify-end gap-4">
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
      </ItemActions>
    </Item>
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
      const out = await post<{ token: string }>("/keys", { name: name.trim(), accounts: picked, send });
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
                <DialogDescription className="flex items-center gap-1.5 text-warn-text">
                  <WarningCircleIcon aria-hidden="true" />
                  Tidak bisa dilihat lagi setelah ditutup
                </DialogDescription>
              </DialogHeader>
              <div className="flex items-center gap-2 rounded-lg bg-muted py-2 pr-1.5 pl-3">
                <code translate="no" className="min-w-0 flex-1 font-mono text-xs break-all select-all">
                  {token}
                </code>
                <CopyButton text={token} label="Salin key" done="Key tersalin" />
              </div>
              <DialogFooter>
                <Button onClick={() => close(false)}>Selesai</Button>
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
                  <Input id="key-name" value={name} onChange={(e) => setName(e.target.value)} maxLength={60} placeholder="palui" autoComplete="off" required aria-invalid={error ? true : undefined} />
                  {error && <FieldError>{error}</FieldError>}
                </Field>
                <FieldSet>
                  <FieldLegend variant="label">Akun</FieldLegend>
                  {accounts.map((a) => (
                    <Field key={a.id} orientation="horizontal">
                      <Checkbox id={`key-acc-${a.id}`} checked={picked.includes(a.id)} onCheckedChange={(c) => setPicked((p) => (c === true ? [...p, a.id] : p.filter((x) => x !== a.id)))} />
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
      const out = await post<{ tools?: number; readOnly?: number; error?: string }>("/servers", { name: name.trim().toLowerCase(), url: url.trim(), auth: auth.trim() });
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
                <Input id="src-name" value={name} onChange={(e) => setName(e.target.value)} maxLength={31} pattern="[a-zA-Z0-9][a-zA-Z0-9-]*" placeholder="mcp-hub" autoComplete="off" autoCapitalize="none" required aria-invalid={error ? true : undefined} />
                {error && <FieldError>{error}</FieldError>}
              </Field>
              <Field>
                <FieldLabel htmlFor="src-url">URL MCP</FieldLabel>
                <Input id="src-url" value={url} onChange={(e) => setUrl(e.target.value)} type="url" inputMode="url" placeholder="https://mcp-hub.zakiego.com/mcp" autoComplete="off" required />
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
          <Empty>
            <EmptyHeader>
              <EmptyMedia variant="icon">
                <WarningCircleIcon />
              </EmptyMedia>
              <EmptyTitle className="text-sm font-normal">{res.error.status === 503 ? "Koneksi belum diaktifkan di server ini" : res.error.message}</EmptyTitle>
            </EmptyHeader>
            <EmptyContent>
              <Button variant="outline" onClick={() => res.reload()}>
                Coba lagi
              </Button>
            </EmptyContent>
          </Empty>
        ) : (
          <div aria-busy="true" aria-label="Memuat koneksi" className="flex min-h-0 flex-1 max-md:flex-col">
            <div className="flex shrink-0 gap-3 p-3 md:w-[220px] md:flex-col md:border-r md:border-hairline">
              {[0, 1, 2].map((i) => (
                <Skeleton key={i} className="h-4 w-28" />
              ))}
            </div>
            <div className="flex w-full max-w-[760px] flex-col gap-4 px-4 py-7 md:px-8">
              <Skeleton className="h-36 w-full rounded-xl" />
            </div>
          </div>
        )}
      </>
    );
  }

  const counts: Record<SectionId, number> = { apps: d.connections.length, keys: d.keys?.length ?? 0, sources: d.servers?.length ?? 0 };
  const shown = SECTIONS.filter((x) => (x.id === "apps" ? d.mcpUrl != null : x.id === "keys" ? d.keys != null : d.servers != null));
  const asked = params.get("tab");
  const tab = shown.find((x) => x.id === asked)?.id ?? shown[0]?.id ?? "apps";

  return (
    <>
      <PageHeader title="Koneksi" icon={<PlugsConnectedIcon />} />
      <Tabs
        value={tab}
        onValueChange={(v) => v && navigate(href(account.id, "connections", { tab: v === shown[0]?.id ? null : (v as string) }), { replace: true })}
        orientation="vertical"
        className="min-h-0 flex-1 gap-0 max-md:flex-col"
      >
        <TabsList
          variant="line"
          aria-label="Bagian koneksi"
          className="shrink-0 items-stretch gap-1 max-md:w-full max-md:flex-row max-md:justify-start max-md:gap-5 max-md:overflow-x-auto max-md:border-b max-md:border-hairline max-md:px-4 md:w-[220px] md:border-r md:border-hairline md:p-3"
        >
          {shown.map(({ id, label, Icon }) => (
            <TabsTrigger
              key={id}
              value={id}
              className="justify-start gap-2.5 max-md:h-11 max-md:w-auto! max-md:flex-none max-md:rounded-none max-md:after:hidden! max-md:data-[selected]:shadow-[inset_0_-2px_0_var(--strong)]! md:min-h-9 md:rounded-lg! md:px-2.5! md:text-label! md:after:hidden! md:hover:bg-tint! md:hover:text-text! md:data-[selected]:bg-recessed! md:data-[selected]:text-strong!"
            >
              <span className="max-md:hidden">
                <Icon weight={tab === id ? "fill" : "regular"} />
              </span>
              <span className="min-w-0 flex-1 truncate text-left">{label}</span>
              {counts[id] > 0 && <span className="text-xs font-normal text-muted-foreground tabular-nums">{compact(counts[id])}</span>}
            </TabsTrigger>
          ))}
        </TabsList>

        <div className="min-h-0 min-w-0 flex-1 overflow-y-auto">
          {d.mcpUrl != null && (
            <TabsContent value="apps">
              <Section title="Aplikasi">
                <Item variant="muted" size="sm" className="mb-2">
                  <ItemContent>
                    <ItemTitle className="text-xs font-normal text-muted-foreground">URL MCP</ItemTitle>
                  </ItemContent>
                  <ItemActions className="min-w-0">
                    <code translate="no" className="truncate font-mono text-xs">
                      {d.mcpUrl}
                    </code>
                    <CopyButton text={d.mcpUrl} label="Salin URL MCP" done="URL tersalin" />
                  </ItemActions>
                </Item>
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
              <Section title="API key" action={d.keys.length > 0 && <NewKey accounts={accounts} onDone={res.reload} />}>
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
              <Section title="MCP" action={d.servers.length > 0 && <NewServer onDone={res.reload} />}>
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
