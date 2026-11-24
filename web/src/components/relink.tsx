import { CircleNotchIcon } from "@phosphor-icons/react";
import { toast } from "@ui-sdk/react/toast";
import { clsx } from "clsx";
import { useEffect, useRef, useState, type ReactNode } from "react";
import { api, peek, useResource, type ApiError } from "../lib/api.ts";
import { waNumber } from "../lib/format.ts";
import { pairPath } from "../lib/paths.ts";
import { normalizePhone } from "../lib/phone.ts";
import type { PairRequest, PairState } from "../lib/types.ts";
import { Button } from "../ui/button.tsx";
import { CopyButton } from "../ui/copy.tsx";
import { Field, Input } from "../ui/form.tsx";

const ACTIVE = new Set(["requested", "taken", "code"]);
const NO_ANSWER_MS = 20_000;

const ERRORS: Record<string, string> = {
  phone: "Nomor tidak valid",
  number_in_use: "Nomor ini dipakai akun lain",
  not_relinkable: "Akun ini tidak sedang menunggu ditautkan",
};

const ENTER = "transition-[opacity,translate] duration-200 ease-(--ease-out) starting:translate-y-1 starting:opacity-0 motion-reduce:transition-none";

function Card({ children, label }: { children: ReactNode; label: string }) {
  return (
    <section aria-label={label} className={clsx("flex max-w-md flex-col gap-5 rounded-xl bg-control p-5 ring-edge", ENTER)}>
      {children}
    </section>
  );
}

function useTick(on: boolean) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!on) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [on]);
  return now;
}

/** Relinking a parked account: ask for the number, show the code the ingest gets, until the phone links. */
export function Relink({ account, onLinked }: { account: string; onLinked: () => void }) {
  const path = pairPath(account);
  const [formOpen, setFormOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  // Fast while something is happening, slow while it only waits for a click.
  const cached = peek<PairState>(path)?.pair?.status;
  const res = useResource<PairState>(path, { poll: formOpen || (cached && ACTIVE.has(cached)) ? 2_000 : 15_000 });
  const data = res.data;
  const pair = data?.pair ?? null;
  const active = pair != null && ACTIVE.has(pair.status);

  // The server's clock decides when a code runs out, whatever this device's clock says.
  const skew = useRef(0);
  useEffect(() => {
    if (data) skew.current = data.now - Date.now();
  }, [data]);

  const last = useRef<string | null>(null);
  useEffect(() => {
    if (!pair) return;
    const was = last.current;
    last.current = `${pair.id}:${pair.status}`;
    if (pair.status === "paired" && was?.startsWith(`${pair.id}:`) && !was.endsWith(":paired")) {
      toast("Tersambung lagi");
      onLinked();
    }
  }, [pair, onLinked]);

  async function request(phone: string, newNumber: boolean): Promise<string | null> {
    setBusy(true);
    try {
      await api(path, { method: "POST", body: JSON.stringify({ phone, newNumber }) });
      setFormOpen(false);
      await res.reload();
      return null;
    } catch (e) {
      const err = e as ApiError;
      return (err.code && ERRORS[err.code]) || err.message;
    } finally {
      setBusy(false);
    }
  }

  async function cancel(p: PairRequest) {
    setBusy(true);
    try {
      await api(`${path}?id=${encodeURIComponent(p.id)}`, { method: "DELETE" });
    } catch (e) {
      toast.error((e as Error).message);
    } finally {
      setBusy(false);
      await res.reload();
    }
  }

  if (!data) return null;
  if (active) {
    return (
      <Card label="Tautkan ulang">
        <Pairing pair={pair} skew={skew.current} busy={busy} onAgain={() => void request(pair.phone ?? "", true)} onCancel={() => void cancel(pair)} />
      </Card>
    );
  }
  if (formOpen) {
    return (
      <Card label="Tautkan ulang">
        <PhoneForm previous={data.previous} busy={busy} onSubmit={request} onClose={() => setFormOpen(false)} />
      </Card>
    );
  }
  if (!data.relinkable) return null;
  return (
    <div>
      <Button variant="primary" onClick={() => setFormOpen(true)}>
        Tautkan ulang
      </Button>
    </div>
  );
}

function PhoneForm({
  previous,
  busy,
  onSubmit,
  onClose,
}: {
  previous: string | null;
  busy: boolean;
  onSubmit: (phone: string, newNumber: boolean) => Promise<string | null>;
  onClose: () => void;
}) {
  const [value, setValue] = useState(() => waNumber(previous) ?? "");
  const [error, setError] = useState<string | null>(null);
  const phone = normalizePhone(value);
  const differs = phone != null && previous != null && phone !== previous;
  const shown = phone ? waNumber(phone) : null;

  return (
    <form
      noValidate
      className="flex flex-col gap-5"
      onSubmit={async (e) => {
        e.preventDefault();
        if (!phone) return setError(ERRORS.phone!);
        setError(await onSubmit(phone, differs));
      }}
    >
      <Field
        label="Nomor WhatsApp"
        error={error}
        description={differs ? <span className="text-warn-text">Beda dengan nomor arsip ini, {waNumber(previous)}</span> : shown && shown !== value.trim() ? shown : null}
      >
        <Input
          name="phone"
          type="tel"
          inputMode="tel"
          autoComplete="tel"
          autoFocus
          placeholder="0851-2345-6789"
          value={value}
          onValueChange={(v) => {
            setValue(v);
            setError(null);
          }}
          className="tabular-nums"
        />
      </Field>
      <div className="flex justify-end gap-2">
        <Button type="button" variant="ghost" onClick={onClose}>
          Batal
        </Button>
        <Button type="submit" variant="primary" disabled={busy}>
          {differs ? "Tautkan nomor baru" : "Minta kode"}
        </Button>
      </div>
    </form>
  );
}

function Pairing({ pair, skew, busy, onAgain, onCancel }: { pair: PairRequest; skew: number; busy: boolean; onAgain: () => void; onCancel: () => void }) {
  const now = useTick(true) + skew;
  const code = pair.status === "code" ? pair.code : null;
  const left = code && pair.codeExpiresAt ? Math.max(0, Math.ceil((pair.codeExpiresAt - now) / 1000)) : 0;
  const number = waNumber(pair.phone);

  return (
    <>
      {code ? (
        <div className={clsx("flex flex-col gap-1", ENTER)} key={code}>
          <p className="text-[13px] text-label">Kode penautan</p>
          <div className="flex items-center gap-2">
            <output translate="no" aria-live="polite" className="font-mono text-[28px] leading-9 font-[590] tracking-[0.08em] text-strong tabular-nums">
              {code}
            </output>
            <CopyButton text={code.replace(/-/g, "")} label="Salin kode" done="Kode tersalin" size="md" />
          </div>
          <p className={clsx("text-[13px] tabular-nums", left > 0 ? "text-subtle" : "text-warn-text")}>
            {left > 0 ? `Berlaku ${Math.floor(left / 60)}:${String(left % 60).padStart(2, "0")}` : "Mungkin sudah kedaluwarsa"}
          </p>
        </div>
      ) : (
        <div className="flex flex-col gap-1">
          <p role="status" className="flex items-center gap-2 text-sm text-text">
            <CircleNotchIcon aria-hidden="true" className="size-4 shrink-0 animate-spin text-subtle motion-reduce:animate-none" />
            {pair.status === "taken" && pair.detail ? "Kode lama tidak dipakai, meminta kode baru" : "Meminta kode"}
          </p>
          {pair.status === "requested" && now - pair.createdAt > NO_ANSWER_MS && <p className="text-[13px] text-warn-text">Ingest belum menjawab. Cek container-nya.</p>}
        </div>
      )}

      <ol className="flex list-decimal flex-col gap-1.5 pl-5 text-sm text-label marker:text-subtle">
        <li>
          Buka WhatsApp di HP {number && <span className="whitespace-nowrap text-text tabular-nums">{number}</span>}
        </li>
        <li>
          <span className="text-text">Perangkat tertaut</span>, lalu <span className="text-text">Tautkan perangkat</span>
        </li>
        <li>
          <span className="text-text">Tautkan dengan nomor telepon</span>, lalu ketik kodenya
        </li>
      </ol>

      <div className="flex flex-wrap justify-end gap-2">
        <Button variant="ghost" onClick={onCancel} disabled={busy}>
          Batalkan
        </Button>
        {code && (
          <Button onClick={onAgain} disabled={busy || !pair.phone}>
            Minta kode baru
          </Button>
        )}
      </div>
    </>
  );
}
