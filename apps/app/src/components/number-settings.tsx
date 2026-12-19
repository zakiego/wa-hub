import { toast } from "@ui-sdk/react/toast";
import { cn } from "cn";
import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { Alert } from "@/components/ui/alert";
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Field, FieldGroup, FieldLabel, FieldLegend, FieldSet } from "@/components/ui/field";
import { Select, SelectContent, SelectGroup, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { api, revalidate, type ApiError } from "../lib/api.ts";
import type { Account, AccountPolicy, AccountSettings, MediaKind } from "../lib/types.ts";
import { Button } from "../ui/button.tsx";
import { Field as LabeledField, Input } from "../ui/form.tsx";

type Option = { value: string; label: string };

const ZONES: Option[] = [
  { value: "Asia/Jakarta", label: "WIB" },
  { value: "Asia/Makassar", label: "WITA" },
  { value: "Asia/Jayapura", label: "WIT" },
];
const MEDIA: Option[] = [
  { value: "all", label: "Langsung" },
  { value: "on-demand", label: "Saat dibuka" },
  { value: "none", label: "Tidak" },
];
const KINDS: Array<{ value: MediaKind; label: string }> = [
  { value: "image", label: "Gambar" },
  { value: "video", label: "Video" },
  { value: "audio", label: "Audio" },
  { value: "document", label: "Dokumen" },
  { value: "sticker", label: "Stiker" },
];
const OFF = "off";
const TRANSCRIPTION: Option[] = [
  { value: OFF, label: "Mati" },
  { value: "id", label: "Indonesia" },
  { value: "en", label: "Inggris" },
];
const hours = (max: number): Option[] => Array.from({ length: max + 1 }, (_, h) => ({ value: String(h), label: `${String(h).padStart(2, "0")}.00` }));
const HOURS_24 = hours(24);
const HOURS_23 = hours(23);

const ERRORS: Record<string, string> = {
  invalid_label: "Tulis nama dalam satu baris, maksimal 64 huruf",
  invalid_policy: "Pengaturan ini belum bisa disimpan",
  not_found: "Nomor ini sudah dihapus",
  not_configured: "Server ini belum bisa mengubah nomor",
};

/** The options, plus the current value when it isn't one of them (a zone or language set before this page). */
function withCurrent(options: Option[], current: string) {
  return options.some((o) => o.value === current) ? options : [...options, { value: current, label: current }];
}

function Pick({
  id,
  label,
  value,
  options,
  onChange,
  className = "w-36",
}: {
  id?: string;
  label?: string;
  value: string;
  options: Option[];
  onChange: (v: string) => void;
  className?: string;
}) {
  return (
    <Select items={options} value={value} onValueChange={(v) => v != null && onChange(String(v))}>
      <SelectTrigger id={id} aria-label={label} className={className}>
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        <SelectGroup>
          {options.map((o) => (
            <SelectItem key={o.value} value={o.value}>
              {o.label}
            </SelectItem>
          ))}
        </SelectGroup>
      </SelectContent>
    </Select>
  );
}

/** One setting: its name on the left, its one control on the right. A long name wraps; the control never moves under it. */
function Row({ label, children }: { label: string; children: (id: string) => ReactNode }) {
  const id = useId();
  return (
    <Field orientation="horizontal" className="min-h-12 gap-3 px-3 py-2 sm:px-4">
      <FieldLabel htmlFor={id} className="min-w-0 flex-1 font-normal">
        {label}
      </FieldLabel>
      <div className="flex shrink-0 items-center gap-1">{children(id)}</div>
    </Field>
  );
}

/** Two whole hours, from and until, in one row. */
function HoursRow({ label, from, until, options, onChange }: { label: string; from: number; until: number; options: Option[]; onChange: (from: number, until: number) => void }) {
  return (
    <Row label={label}>
      {(id) => (
        <>
          <Pick id={id} label={`${label}, mulai`} value={String(from)} options={options} onChange={(v) => onChange(Number(v), until)} className="w-[76px]" />
          <span aria-hidden="true" className="text-subtle">
            –
          </span>
          <Pick label={`${label}, selesai`} value={String(until)} options={options} onChange={(v) => onChange(from, Number(v))} className="w-[76px]" />
        </>
      )}
    </Row>
  );
}

function Group({ title, children }: { title: string; children: ReactNode }) {
  return (
    <FieldSet className="gap-0">
      <FieldLegend variant="label" className="mb-2 px-1 text-xs font-medium text-subtle">
        {title}
      </FieldLegend>
      <div className="flex flex-col divide-y divide-hairline overflow-hidden rounded-xl bg-control card-edge">{children}</div>
    </FieldSet>
  );
}

/** Scrolls the settings between a fixed title and a fixed footer. The dialog's padding is 16px on a phone, 24px above. */
const BODY = "-mx-4 flex min-h-0 flex-1 flex-col overflow-y-auto overscroll-contain px-4 pt-1 pb-6 sm:-mx-6 sm:px-6";
const FOOTER = "max-sm:-mx-4 max-sm:-mb-4 max-sm:px-4";

function SettingsForm({ settings, onDone, onDirty }: { settings: AccountSettings; onDone: () => void; onDirty: (dirty: boolean) => void }) {
  const [label, setLabel] = useState(settings.label);
  const [p, setP] = useState<AccountPolicy>(settings.policy);
  const [nameError, setNameError] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(false);
  const busy = useRef(false);
  const input = useRef<HTMLInputElement>(null);
  const set = (patch: Partial<AccountPolicy>) => {
    setP((x) => ({ ...x, ...patch }));
    setError(null);
    onDirty(true);
  };
  const skip = p.skip ?? [];

  async function save() {
    if (busy.current) return;
    const name = label.trim();
    if (!name) {
      setNameError("Tulis nama untuk nomor ini");
      input.current?.focus();
      return;
    }
    busy.current = true;
    setPending(true);
    setError(null);
    try {
      await api(`/accounts/${encodeURIComponent(settings.id)}/settings`, {
        method: "PATCH",
        body: JSON.stringify({ label: name, policy: { ...p, skip, send: p.send ?? false } }),
      });
      await revalidate("/accounts", { fresh: true });
      toast(`${name} disimpan`);
      onDirty(false);
      onDone();
    } catch (e) {
      const err = e as ApiError;
      if (err.code === "invalid_label") {
        setNameError(ERRORS.invalid_label!);
        input.current?.focus();
      } else {
        setError((err.code && ERRORS[err.code]) || err.message);
      }
    } finally {
      busy.current = false;
      setPending(false);
    }
  }

  return (
    <form
      noValidate
      className="flex min-h-0 flex-1 flex-col"
      onSubmit={(e) => {
        e.preventDefault();
        void save();
      }}
    >
      <FieldGroup className={cn(BODY, "w-auto gap-6")}>
        <LabeledField label="Nama" error={nameError}>
          <Input
            ref={input}
            name="label"
            autoComplete="off"
            maxLength={64}
            value={label}
            onValueChange={(v) => {
              setLabel(v);
              setNameError(null);
              onDirty(true);
            }}
            className="h-10"
          />
        </LabeledField>

        <Group title="Pesan">
          <Row label="Balas dari dashboard">{(id) => <Switch id={id} checked={p.send ?? false} onCheckedChange={(send) => set({ send })} />}</Row>
          <Row label="Simpan chat grup">{(id) => <Switch id={id} checked={p.groups} onCheckedChange={(groups) => set({ groups })} />}</Row>
          <Row label="Transkrip suara">
            {(id) => (
              <Pick
                id={id}
                value={p.transcription ?? OFF}
                options={withCurrent(TRANSCRIPTION, p.transcription ?? OFF)}
                onChange={(v) => set({ transcription: v === OFF ? null : v })}
              />
            )}
          </Row>
        </Group>

        <Group title="Media">
          <Row label="Unduh">{(id) => <Pick id={id} value={p.media} options={MEDIA} onChange={(v) => set({ media: v as AccountPolicy["media"] })} />}</Row>
          {p.media !== "none" && (
            <Row label="Kecuali">
              {(id) => (
                <Select multiple items={KINDS} value={skip} onValueChange={(v) => set({ skip: (v ?? []) as MediaKind[] })}>
                  <SelectTrigger id={id} className="w-36">
                    <SelectValue>
                      {(s: { labels: string[] }) => (s.labels.length === 0 ? "Tidak ada" : s.labels.length > 1 ? `${s.labels.length} jenis` : s.labels[0])}
                    </SelectValue>
                  </SelectTrigger>
                  <SelectContent>
                    <SelectGroup>
                      {KINDS.map((k) => (
                        <SelectItem key={k.value} value={k.value}>
                          {k.label}
                        </SelectItem>
                      ))}
                    </SelectGroup>
                  </SelectContent>
                </Select>
              )}
            </Row>
          )}
        </Group>

        <Group title="Waktu">
          <Row label="Zona waktu">{(id) => <Pick id={id} value={p.timezone} options={withCurrent(ZONES, p.timezone)} onChange={(timezone) => set({ timezone })} />}</Row>
          <HoursRow label="Jam kerja" from={p.businessHours.open} until={p.businessHours.close} options={HOURS_24} onChange={(open, close) => set({ businessHours: { open, close } })} />
          <HoursRow label="Jam tenang" from={p.quietHours.from} until={p.quietHours.until} options={HOURS_23} onChange={(from, until) => set({ quietHours: { from, until } })} />
        </Group>
      </FieldGroup>

      {/* Outside the scroll, so a failed save shows next to the button that caused it. */}
      {error && (
        <Alert variant="destructive" className="mb-4">
          {error}
        </Alert>
      )}
      <DialogFooter className={cn(FOOTER, "flex-row justify-end gap-2")}>
        <Button type="button" variant="ghost" onClick={onDone} disabled={pending}>
          Batal
        </Button>
        <Button type="button" variant="primary" onClick={save} pendingAnnouncement="Menyimpan">
          Simpan
        </Button>
      </DialogFooter>
    </form>
  );
}

/** Rows shaped like the form, so it doesn't jump when the settings arrive. */
function SettingsSkeleton() {
  return (
    <div aria-busy="true" aria-label="Memuat" className="flex flex-col gap-6 pb-6">
      <Skeleton className="h-10 w-full rounded-xl" />
      {[3, 2, 3].map((n, i) => (
        <div key={i} className="flex flex-col gap-2">
          <Skeleton className="h-3 w-14" />
          <Skeleton className="w-full rounded-xl" style={{ height: n * 48 }} />
        </div>
      ))}
    </div>
  );
}

/** A number's name and policy: what it downloads, its hours, whether it replies. */
export function NumberSettingsDialog({ account, onOpenChange }: { account: Account | null; onOpenChange: (o: boolean) => void }) {
  const [settings, setSettings] = useState<AccountSettings | null>(null);
  const [failed, setFailed] = useState(false);
  const [reload, setReload] = useState(0);
  const [confirm, setConfirm] = useState(false);
  const dirty = useRef(false);
  const id = account?.id;

  // Load when a number opens. Closing keeps what is shown, so the exit animation doesn't flash the skeleton.
  useEffect(() => {
    if (!id) return;
    setSettings(null);
    setFailed(false);
    dirty.current = false;
    let live = true;
    api<{ account: AccountSettings }>(`/accounts/${encodeURIComponent(id)}/settings`).then(
      (r) => live && setSettings(r.account),
      () => live && setFailed(true),
    );
    return () => {
      live = false;
    };
  }, [id, reload]);

  const close = (o: boolean) => {
    if (o) return onOpenChange(true);
    if (dirty.current) return setConfirm(true);
    onOpenChange(false);
  };

  return (
    <>
      <Dialog open={account != null} onOpenChange={close}>
        <DialogContent className="top-[6dvh] z-50 flex max-h-[88dvh] translate-y-0 flex-col max-sm:max-w-[calc(100%-1rem)] max-sm:p-4 sm:max-w-md">
          <DialogHeader>
            <DialogTitle className="text-lg font-semibold text-strong">Atur nomor</DialogTitle>
          </DialogHeader>
          {failed ? (
            <>
              <Alert variant="destructive" className="mb-4">
                Pengaturan gagal dimuat
              </Alert>
              <DialogFooter className={cn(FOOTER, "flex-row justify-end gap-2")}>
                <Button type="button" variant="ghost" onClick={() => onOpenChange(false)}>
                  Tutup
                </Button>
                <Button type="button" variant="primary" onClick={() => setReload((n) => n + 1)}>
                  Coba lagi
                </Button>
              </DialogFooter>
            </>
          ) : settings ? (
            <SettingsForm
              key={settings.id}
              settings={settings}
              onDirty={(d) => {
                dirty.current = d;
              }}
              onDone={() => close(false)}
            />
          ) : (
            <SettingsSkeleton />
          )}
        </DialogContent>
      </Dialog>
      <AlertDialog open={confirm} onOpenChange={setConfirm}>
        <AlertDialogContent size="sm">
          <AlertDialogHeader>
            <AlertDialogTitle>Buang perubahan?</AlertDialogTitle>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Lanjut atur</AlertDialogCancel>
            <AlertDialogCancel
              variant="destructive"
              onClick={() => {
                dirty.current = false;
                onOpenChange(false);
              }}
            >
              Buang
            </AlertDialogCancel>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  );
}
