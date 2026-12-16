import { toast } from "@ui-sdk/react/toast";
import { clsx } from "clsx";
import { useState, type ReactNode } from "react";
import { Button } from "../ui/button.tsx";
import { ENTER, PAIR_ERRORS, PairingCode, PhoneForm, usePair } from "./pair.tsx";

function Card({ children, label }: { children: ReactNode; label: string }) {
  return (
    <section aria-label={label} className={clsx("flex max-w-md flex-col gap-5 rounded-2xl bg-control p-5 card-edge", ENTER)}>
      {children}
    </section>
  );
}

/** Relinking a parked account: ask for the number, show the code the ingest gets, until the phone links. */
export function Relink({ account, onLinked }: { account: string; onLinked: () => void }) {
  const [formOpen, setFormOpen] = useState(false);
  const p = usePair(account, {
    eager: formOpen,
    onLinked: () => {
      toast("Tersambung lagi");
      onLinked();
    },
  });

  async function request(phone: string, newNumber: boolean) {
    const error = await p.request(phone, newNumber);
    if (error === PAIR_ERRORS.not_relinkable) {
      setFormOpen(false);
      toast.error(error);
      await p.reload();
      return null;
    }
    if (!error) setFormOpen(false);
    return error;
  }

  if (!p.data) return null;
  if (p.active && p.pair) {
    const pair = p.pair;
    return (
      <Card label="Tautkan ulang">
        <PairingCode pair={pair} skew={p.skew} onAgain={() => p.again(pair)} onCancel={() => p.cancel(pair)} />
      </Card>
    );
  }
  if (formOpen) {
    return (
      <Card label="Tautkan ulang">
        <PhoneForm previous={p.data.previous} onSubmit={request} onClose={() => setFormOpen(false)} />
      </Card>
    );
  }
  if (!p.data.relinkable) return null;
  return (
    <div>
      <Button variant="primary" onClick={() => setFormOpen(true)}>
        Tautkan ulang
      </Button>
    </div>
  );
}
