import { CheckIcon, CopyIcon } from "@phosphor-icons/react";
import { toast } from "@ui-sdk/react/toast";
import { clsx } from "clsx";
import { useEffect, useState } from "react";
import { Button, IconButton } from "./button.tsx";

const HIDDEN = "opacity-0 motion-safe:scale-[0.8] motion-safe:blur-[2px]";

/** Copies text; the icon turns into a check for 1.5 s and a screen reader hears `done`. With `showLabel` it's a secondary button with that text. */
export function CopyButton({ text, label, done, showLabel, className }: { text: string; label: string; done: string; showLabel?: string; className?: string }) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const t = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(t);
  }, [copied]);
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setCopied(true);
    } catch {
      toast.error("Tidak bisa menyalin");
    }
  }
  const icon = (
    <span className="relative size-4 [&>svg]:absolute [&>svg]:inset-0 [&>svg]:transition-[opacity,scale,filter] [&>svg]:duration-150 [&>svg]:ease-(--ease-out)">
      <CopyIcon aria-hidden="true" className={clsx(copied && HIDDEN)} />
      <CheckIcon aria-hidden="true" className={clsx("text-ok", !copied && HIDDEN)} />
    </span>
  );
  return (
    <>
      {showLabel ? (
        <Button aria-label={label} className={className} onClick={copy}>
          {icon}
          {showLabel}
        </Button>
      ) : (
        <IconButton size="sm" aria-label={label} className={clsx("text-subtle", className)} onClick={copy}>
          {icon}
        </IconButton>
      )}
      <span role="status" className="sr-only">
        {copied ? done : ""}
      </span>
    </>
  );
}
