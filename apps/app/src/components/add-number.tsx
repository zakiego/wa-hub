import { ArrowSquareOutIcon, CheckIcon } from "@phosphor-icons/react";
import { toast } from "@ui-sdk/react/toast";
import { clsx } from "clsx";
import { useEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Switch } from "@/components/ui/switch";
import { api, revalidate, type ApiError } from "../lib/api.ts";
import { href, linkClick, navigate } from "../lib/router.ts";
import type { Account } from "../lib/types.ts";
import { Button } from "../ui/button.tsx";
import { Field, Input } from "../ui/form.tsx";
import { ENTER, PairingCode, PhoneForm, usePair } from "./pair.tsx";
import { ShimmeringText } from "./ui/shimmering-text.tsx";

const DOCS = "https://wa-hub.zakiego.com/docs/self-hosting";
/** How long the new number's socket may take to start before the page says the server isn't ready. */
const SLOW_START_MS = 30_000;

const ADD_ERRORS: Record<string, string> = {
  invalid_label: "Tulis nama dalam satu baris, maksimal 64 huruf",
  id_taken: "Nama ini sudah dipakai nomor lain",
  not_configured: "Server ini belum bisa menambah nomor",
};

export type Step = "name" | "link" | "done";
const STEPS: Array<{ id: Step; label: string }> = [
  { id: "name", label: "Nama" },
  { id: "link", label: "Tautkan" },
  { id: "done", label: "Selesai" },
];

function Stepper({ step }: { step: Step }) {
  const at = STEPS.findIndex((s) => s.id === step);
  return (
    <ol aria-label="Langkah" className="flex items-center gap-2">
      {STEPS.map((s, i) => (
        <li key={s.id} aria-current={i === at ? "step" : undefined} className="flex items-center gap-2">
          {i > 0 && <span aria-hidden="true" className={clsx("h-px w-5 transition-colors duration-200", i <= at ? "bg-strong" : "bg-line")} />}
          <span
            aria-hidden="true"
            className={clsx(
              "flex size-5 items-center justify-center rounded-full text-2xs font-semibold tabular-nums transition-colors duration-200",
              i <= at ? "bg-strong text-canvas" : "bg-recessed text-subtle",
            )}
          >
            {i < at ? <CheckIcon weight="bold" className="size-3" /> : i + 1}
          </span>
          <span className={clsx("text-xs font-medium", i === at ? "text-strong" : "text-subtle", i !== at && "max-sm:sr-only")}>
            {s.label}
            {i < at && <span className="sr-only">, selesai</span>}
          </span>
        </li>
      ))}
    </ol>
  );
}

function SettingRow({ label, checked, onChange }: { label: string; checked: boolean; onChange: (v: boolean) => void }) {
  return (
    <label className="flex h-11 cursor-default items-center justify-between gap-4 rounded-xl px-3 hover:bg-tint">
      <span className="min-w-0 text-sm font-medium text-text">{label}</span>
      <Switch checked={checked} onCheckedChange={(c) => onChange(c)} aria-label={label} />
    </label>
  );
}

function NameStep({ onCreated, onCancel, onBusy }: { onCreated: (a: Account) => void; onCancel?: () => void; onBusy: (busy: boolean) => void }) {
  const [pending, setPending] = useState(false);
  const [label, setLabel] = useState("");
  const [send, setSend] = useState(true);
  const [advisor, setAdvisor] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const busy = useRef(false);
  const input = useRef<HTMLInputElement>(null);

  async function submit() {
    if (busy.current) return;
    const name = label.trim();
    if (!name) {
      setError("Tulis nama untuk nomor ini");
      input.current?.focus();
      return;
    }
    busy.current = true;
    setPending(true);
    onBusy(true);
    try {
      const res = await api<{ account?: Account } & Partial<Account>>("/accounts", { method: "POST", body: JSON.stringify({ label: name, policy: { send, advisor } }) });
      const account = (res.account ?? res) as Account;
      await revalidate("/accounts", { fresh: true });
      onCreated(account);
    } catch (e) {
      const err = e as ApiError;
      setError((err.code && ADD_ERRORS[err.code]) || err.message);
      input.current?.focus();
    } finally {
      busy.current = false;
      setPending(false);
      onBusy(false);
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
      <Field label="Nama" error={error}>
        <Input
          ref={input}
          name="label"
          autoComplete="off"
          enterKeyHint="next"
          autoFocus
          maxLength={64}
          placeholder="Toko, Pribadi, CS"
          value={label}
          onValueChange={(v) => {
            setLabel(v);
            setError(null);
          }}
          className="h-10 text-base"
        />
      </Field>
      <div className="-mx-3 flex flex-col">
        <SettingRow label="Balas dari dashboard" checked={send} onChange={setSend} />
        <SettingRow label="Saran balasan AI" checked={advisor} onChange={setAdvisor} />
      </div>
      <div className="flex justify-end gap-2">
        {onCancel && (
          <Button type="button" variant="ghost" onClick={onCancel} disabled={pending}>
            Batal
          </Button>
        )}
        <Button type="button" variant="primary" onClick={submit} pendingAnnouncement="Membuat nomor">
          Lanjut
        </Button>
      </div>
    </form>
  );
}

function Note({ tone, children }: { tone: "quiet" | "warn"; children: ReactNode }) {
  return (
    <p role="status" className={clsx("flex flex-wrap items-center gap-x-2 gap-y-1 rounded-xl px-3 py-2.5 text-[13px]", tone === "warn" ? "bg-warn-tint text-warn-text" : "bg-tint")}>
      {children}
    </p>
  );
}

function LinkStep({ account, onLinked, onLater, onLeave }: { account: Account; onLinked: () => void; onLater: () => void; onLeave: () => void }) {
  const [slow, setSlow] = useState(false);
  const p = usePair(account.id, { eager: true, onLinked });
  const waiting = p.data != null && !p.data.relinkable && !p.active;

  // The clock starts each time the socket stops being ready, so a short gap after a cancel doesn't read as a stuck server.
  useEffect(() => {
    setSlow(false);
    if (!waiting) return;
    const t = setTimeout(() => setSlow(true), SLOW_START_MS);
    return () => clearTimeout(t);
  }, [waiting]);

  if (!p.data) return <div aria-busy="true" className="skeleton h-24 w-full rounded-xl" />;
  if (p.active && p.pair) {
    const pair = p.pair;
    return <PairingCode pair={pair} skew={p.skew} onAgain={() => p.again(pair)} onCancel={() => p.cancel(pair)} />;
  }
  const ready = p.data.relinkable;
  // A parked socket that still can't take a code stopped for a reason a code won't fix (replaced, restricted): Status says which.
  const stuck = !ready && p.data.socket === "parked";
  return (
    <div className="flex flex-col gap-4">
      {stuck ? (
        <Note tone="warn">
          Nomor ini belum bisa ditautkan
          <a
            href={href(account.id, "status")}
            onClick={(e) => {
              if (!(e.metaKey || e.ctrlKey || e.shiftKey || e.altKey)) onLeave();
              linkClick(e);
            }}
            className="font-medium underline underline-offset-2"
          >
            Lihat status
          </a>
        </Note>
      ) : (
        !ready &&
        (slow ? (
          <Note tone="warn">
            Server belum siap menautkan nomor ini
            <a href={DOCS} target="_blank" rel="noreferrer" className="inline-flex items-center gap-1 font-medium underline underline-offset-2">
              Panduan
              <ArrowSquareOutIcon aria-hidden="true" className="size-3.5" />
            </a>
          </Note>
        ) : (
          <Note tone="quiet">
            <ShimmeringText text="Menyiapkan koneksi…" duration={1.6} />
          </Note>
        ))
      )}
      <PhoneForm previous={p.data.previous} onSubmit={p.request} onClose={onLater} closeLabel="Nanti saja" disabled={!ready} autoFocus />
    </div>
  );
}

const TITLES: Record<Step, (a: Account | null) => string> = {
  name: () => "Tambah nomor",
  link: () => "Tautkan WhatsApp",
  done: (a) => `${a?.label ?? "Nomor"} tersambung`,
};

export type FlowState = { account: Account | null; step: Step; busy: boolean };

/** Adding a number, start to finish: name it, link the phone with a code, open its inbox. `start` resumes at the link step. */
export function AddNumberFlow({
  start,
  onClose,
  onState,
  cancellable = true,
  header,
}: {
  start?: Account;
  onClose?: () => void;
  /** Where the flow is, so the dialog around it can refuse to close mid-request and say where a half-added number went. */
  onState?: (s: FlowState) => void;
  /** The first number has nothing to go back to, so its first step has no Batal. */
  cancellable?: boolean;
  header?: (h: { title: string; stepper: ReactNode; titleRef: RefObject<HTMLHeadingElement | null> }) => ReactNode;
}) {
  const [account, setAccount] = useState<Account | null>(start ?? null);
  const [step, setStep] = useState<Step>(start ? "link" : "name");
  const [busy, setBusy] = useState(false);
  const titleRef = useRef<HTMLHeadingElement | null>(null);
  const shown = useRef(step);

  useEffect(() => onState?.({ account, step, busy }), [account, step, busy, onState]);

  // Each step replaces the one before, so the new title takes focus and a screen reader hears where it is.
  useEffect(() => {
    if (shown.current === step) return;
    shown.current = step;
    if (step !== "done") titleRef.current?.focus();
  }, [step]);

  const open = () => {
    if (!account) return;
    onClose?.();
    navigate(href(account.id));
  };

  return (
    <div className="flex flex-col gap-6">
      {header?.({ title: TITLES[step](account), stepper: <Stepper step={step} />, titleRef })}
      <div key={step} className={ENTER}>
        {step === "name" && (
          <NameStep
            onCancel={cancellable ? onClose : undefined}
            onBusy={setBusy}
            onCreated={(a) => {
              setAccount(a);
              setStep("link");
            }}
          />
        )}
        {step === "link" && account && (
          <LinkStep
            account={account}
            onLinked={() => {
              void revalidate("/accounts", { fresh: true });
              setStep("done");
            }}
            onLater={() => {
              toast(`${account.label} ditambahkan`);
              onClose?.();
              navigate(href(account.id, "numbers"));
            }}
            onLeave={() => onClose?.()}
          />
        )}
        {step === "done" && account && (
          <div className={clsx("flex flex-col items-center gap-5 py-2", ENTER)}>
            <span className="flex size-12 items-center justify-center rounded-full bg-ok-tint text-ok-text">
              <CheckIcon weight="bold" className="size-6" />
            </span>
            <Button variant="primary" onClick={open} autoFocus>
              Buka inbox
            </Button>
          </div>
        )}
      </div>
    </div>
  );
}

export function AddNumberDialog({ open, onOpenChange, start }: { open: boolean; onOpenChange: (o: boolean) => void; start?: Account }) {
  const state = useRef<FlowState>({ account: start ?? null, step: start ? "link" : "name", busy: false });
  const close = (o: boolean) => {
    if (o) return onOpenChange(true);
    const s = state.current;
    // A number being created can't be abandoned halfway; one made but not linked yet is waiting on the Nomor page.
    if (s.busy) return;
    if (s.account && s.step === "link" && !start) toast(`${s.account.label} ditambahkan, tautkan dari Nomor`);
    onOpenChange(false);
  };
  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="top-[12vh] z-50 translate-y-0 sm:max-w-md">
        {open && (
          <AddNumberFlow
            key={start?.id ?? "new"}
            start={start}
            onClose={() => onOpenChange(false)}
            onState={(s) => {
              state.current = s;
            }}
            header={({ title, stepper, titleRef }) => (
              <DialogHeader className="gap-4">
                {stepper}
                <DialogTitle ref={titleRef} tabIndex={-1} className="text-lg font-semibold text-strong outline-none">
                  {title}
                </DialogTitle>
              </DialogHeader>
            )}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}
