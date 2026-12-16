import { toast } from "@ui-sdk/react/toast";
import { clsx } from "clsx";
import { useEffect, useRef, useState } from "react";
import { api, peek, useResource, type ApiError } from "../lib/api.ts";
import { waNumber } from "../lib/format.ts";
import { pairPath } from "../lib/paths.ts";
import { normalizePhone } from "../lib/phone.ts";
import type { PairRequest, PairState } from "../lib/types.ts";
import { Button } from "../ui/button.tsx";
import { CopyButton } from "../ui/copy.tsx";
import { Field, Input } from "../ui/form.tsx";
import { ShimmeringText } from "./ui/shimmering-text.tsx";

export const ACTIVE = new Set(["requested", "taken", "code"]);
const NO_ANSWER_MS = 20_000;

export const PAIR_ERRORS: Record<string, string> = {
  phone: "Tulis nomor seperti 0851-2345-6789",
  number_in_use: "Nomor ini sudah ditambahkan",
  not_relinkable: "Nomor ini belum siap ditautkan",
};

export const ENTER = "transition-[opacity,translate] duration-200 ease-(--ease-out) starting:translate-y-1 starting:opacity-0 motion-reduce:transition-none";

function useTick(on: boolean) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!on) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [on]);
  return now;
}

/**
 * An account's pair request, polled fast while something is happening. `request` returns an error line for the form, or null.
 * `onLinked` runs once when a request this page watched turns into `paired`.
 */
export function usePair(account: string, { eager, onLinked }: { eager: boolean; onLinked: () => void }) {
  const path = pairPath(account);
  const cached = peek<PairState>(path)?.pair?.status;
  const res = useResource<PairState>(path, { poll: eager || (cached && ACTIVE.has(cached)) ? 2_000 : 15_000 });
  const data = res.data;
  const pair = data?.pair ?? null;
  const active = pair != null && ACTIVE.has(pair.status);

  // The server's clock decides when a code runs out, whatever this device's clock says.
  const skew = useRef(0);
  useEffect(() => {
    if (data) skew.current = data.now - Date.now();
  }, [data]);

  const linked = useRef(onLinked);
  linked.current = onLinked;
  const last = useRef<string | null>(null);
  useEffect(() => {
    if (!pair) return;
    const was = last.current;
    last.current = `${pair.id}:${pair.status}`;
    if (pair.status === "paired" && was?.startsWith(`${pair.id}:`) && !was.endsWith(":paired")) linked.current();
  }, [pair]);

  async function request(phone: string, newNumber: boolean): Promise<string | null> {
    try {
      await api(path, { method: "POST", body: JSON.stringify({ phone, newNumber }) });
      await res.reload();
      return null;
    } catch (e) {
      const err = e as ApiError;
      if (err.code && PAIR_ERRORS[err.code]) return PAIR_ERRORS[err.code]!;
      return err.status === 400 || err.status === 409 || err.status === 415 ? "Gagal meminta kode. Coba lagi." : err.message;
    }
  }

  async function again(p: PairRequest) {
    const error = await request(p.phone ?? "", true);
    if (error) toast.error(error);
  }

  async function cancel(p: PairRequest) {
    try {
      await api(`${path}?id=${encodeURIComponent(p.id)}`, { method: "DELETE" });
    } catch (e) {
      toast.error((e as Error).message);
    }
    await res.reload();
  }

  return { data, pair, active, skew: skew.current, request, again, cancel, reload: res.reload };
}

export function PhoneForm({
  previous,
  onSubmit,
  onClose,
  closeLabel = "Batal",
  disabled,
  autoFocus,
}: {
  previous: string | null;
  onSubmit: (phone: string, newNumber: boolean) => Promise<string | null>;
  onClose?: () => void;
  closeLabel?: string;
  /** The socket isn't ready for a code yet: the number can be typed, not sent. */
  disabled?: boolean;
  autoFocus?: boolean;
}) {
  const [value, setValue] = useState(() => waNumber(previous) ?? "");
  const [error, setError] = useState<string | null>(null);
  const sending = useRef(false);
  const input = useRef<HTMLInputElement>(null);
  const phone = normalizePhone(value);
  const differs = phone != null && previous != null && phone !== previous;
  const shown = phone ? waNumber(phone) : null;

  async function submit() {
    if (sending.current || disabled) return;
    if (!phone) {
      setError(PAIR_ERRORS.phone!);
      input.current?.focus();
      return;
    }
    sending.current = true;
    try {
      const err = await onSubmit(phone, differs);
      setError(err);
      if (err) input.current?.focus();
    } finally {
      sending.current = false;
    }
  }

  return (
    <form
      noValidate
      className="flex flex-col gap-5"
      onSubmit={(e) => {
        e.preventDefault();
        void submit();
      }}
    >
      <Field
        label="Nomor WhatsApp"
        error={error}
        description={differs ? <span className="text-warn-text">Beda dengan nomor arsip ini, {waNumber(previous)}</span> : shown && shown !== value.trim() ? shown : null}
      >
        <Input
          ref={input}
          name="phone"
          type="tel"
          inputMode="tel"
          autoComplete="tel"
          enterKeyHint="go"
          autoFocus={autoFocus}
          placeholder="0851-2345-6789"
          value={value}
          onValueChange={(v) => {
            setValue(v);
            setError(null);
          }}
          className="h-10 text-base tabular-nums"
        />
      </Field>
      <div className="flex justify-end gap-2">
        {onClose && (
          <Button type="button" variant="ghost" onClick={onClose}>
            {closeLabel}
          </Button>
        )}
        <Button type="button" variant="primary" onClick={submit} disabled={disabled} pendingAnnouncement="Meminta kode">
          {differs ? "Tautkan nomor baru" : "Minta kode"}
        </Button>
      </div>
    </form>
  );
}

/** The 8 characters, one per tile, as WhatsApp asks for them. */
function CodeTiles({ code, stale }: { code: string | null; stale: boolean }) {
  const chars = (code ?? "").replace(/-/g, "").padEnd(8, " ").slice(0, 8).split("");
  return (
    <div translate="no" aria-hidden="true" className="flex items-center gap-1.5">
      {chars.map((c, i) => (
        <span key={i} className="contents">
          {i === 4 && <span className="w-2 text-center text-subtle">-</span>}
          <span
            className={clsx(
              "flex h-12 w-9 items-center justify-center rounded-xl bg-control font-mono text-2xl font-semibold tabular-nums ring-edge max-[360px]:h-10 max-[360px]:w-7 max-[360px]:text-xl",
              stale ? "text-subtle" : "text-strong",
              code ? ENTER : "skeleton",
            )}
            style={code ? { transitionDelay: `${i * 30}ms` } : undefined}
          >
            {c.trim()}
          </span>
        </span>
      ))}
    </div>
  );
}

export function PairingCode({ pair, skew, onAgain, onCancel }: { pair: PairRequest; skew: number; onAgain: () => Promise<void>; onCancel: () => Promise<void> }) {
  const now = useTick(true) + skew;
  const code = pair.status === "code" ? pair.code : null;
  const ttl = pair.codeExpiresAt && pair.codeAt ? pair.codeExpiresAt - pair.codeAt : 0;
  const left = code && pair.codeExpiresAt ? Math.max(0, Math.ceil(Math.min(ttl, pair.codeExpiresAt - now) / 1000)) : 0;
  const stale = code != null && left === 0;
  const number = waNumber(pair.phone);
  const silent = pair.status === "requested" && now - pair.createdAt > NO_ANSWER_MS;
  const waiting = pair.status === "taken" && pair.detail ? "Meminta kode baru…" : "Meminta kode…";

  return (
    <div className="flex flex-col gap-6">
      <span role="status" className="sr-only">
        {code ? (stale ? "Kode kedaluwarsa, minta kode baru" : `Kode penautan ${code}`) : silent ? "Server belum menjawab" : waiting}
      </span>
      <div className="flex flex-col items-start gap-3">
        <p className="text-sm font-medium text-text">Kode penautan</p>
        <div className="flex flex-wrap items-center gap-3">
          <CodeTiles key={code ?? "none"} code={code} stale={stale} />
          {code && <CopyButton text={code.replace(/-/g, "")} label="Salin kode" done="Kode tersalin" showLabel="Salin" />}
        </div>
        <p className={clsx("text-[13px] tabular-nums", stale || silent ? "text-warn-text" : "text-subtle")}>
          {code ? (
            stale ? (
              "Kode kedaluwarsa"
            ) : (
              `Berlaku ${Math.floor(left / 60)}:${String(left % 60).padStart(2, "0")}`
            )
          ) : silent ? (
            "Server belum menjawab. Coba lagi sebentar"
          ) : (
            <ShimmeringText text={waiting} duration={1.6} />
          )}
        </p>
        {code && !stale && ttl > 0 && (
          <div aria-hidden="true" className="h-1 w-full max-w-80 overflow-hidden rounded-full bg-recessed">
            <div className="h-full origin-left rounded-full bg-strong transition-[scale] duration-1000 ease-linear motion-reduce:transition-none" style={{ scale: `${(left * 1000) / ttl} 1` }} />
          </div>
        )}
      </div>

      <ol className="flex flex-col gap-2.5 text-sm text-label">
        {[
          <>Buka WhatsApp di HP {number && <span className="whitespace-nowrap text-text tabular-nums">{number}</span>}</>,
          <>
            <span className="text-text">Perangkat tertaut</span>, lalu <span className="text-text">Tautkan perangkat</span>
          </>,
          <>
            <span className="text-text">Tautkan dengan nomor telepon</span>, lalu ketik kodenya
          </>,
        ].map((step, i) => (
          <li key={i} className="flex items-start gap-3">
            <span aria-hidden="true" className="mt-px flex size-5 shrink-0 items-center justify-center rounded-full bg-recessed text-2xs font-semibold text-label tabular-nums">
              {i + 1}
            </span>
            <span className="min-w-0">{step}</span>
          </li>
        ))}
      </ol>

      <div className="flex flex-wrap justify-end gap-2">
        <Button variant="ghost" onClick={onCancel}>
          Batal
        </Button>
        {stale && (
          <Button variant="primary" onClick={onAgain} disabled={!pair.phone}>
            Minta kode baru
          </Button>
        )}
      </div>
    </div>
  );
}
