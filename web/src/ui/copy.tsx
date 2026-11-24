import { CheckIcon, CopyIcon } from "@phosphor-icons/react";
import { toast } from "@ui-sdk/react/toast";
import { clsx } from "clsx";
import { useEffect, useState } from "react";
import { IconButton } from "./button.tsx";

const HIDDEN = "opacity-0 motion-safe:scale-[0.8] motion-safe:blur-[2px]";

/** Copies text; the icon turns into a check for 1.5 s and a screen reader hears `done`. */
export function CopyButton({ text, label, done, size = "sm", className }: { text: string; label: string; done: string; size?: "sm" | "md"; className?: string }) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const t = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(t);
  }, [copied]);
  return (
    <>
      <IconButton
        size={size}
        aria-label={label}
        className={clsx("text-subtle", className)}
        onClick={async () => {
          try {
            await navigator.clipboard.writeText(text);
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
        {copied ? done : ""}
      </span>
    </>
  );
}
