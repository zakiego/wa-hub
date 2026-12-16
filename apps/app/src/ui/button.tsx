import { Button as Base } from "@ui-sdk/react/button";
import { clsx } from "clsx";
import type { ComponentProps } from "react";

type Variant = "primary" | "secondary" | "ghost" | "danger";
type Size = "sm" | "md";

const VARIANT: Record<Variant, string> = {
  primary: "bg-brand text-on-brand shadow-[inset_0_1px_0_rgb(255_255_255/0.14),0_1px_2px_var(--shade)] hover:bg-brand-hover",
  secondary: "bg-control text-text ring-edge hover:bg-tint",
  ghost: "text-label hover:bg-tint hover:text-text",
  danger: "bg-control text-bad-text ring-edge hover:bg-tint",
};

const SIZE: Record<Size, string> = {
  sm: "h-[26px] gap-1 rounded-full px-2.5 text-xs",
  md: "h-8 gap-1.5 rounded-full px-3.5 text-sm",
};

export const buttonClass = (variant: Variant = "secondary", size: Size = "md", extra?: string) =>
  clsx(
    "inline-flex shrink-0 cursor-default items-center justify-center font-medium whitespace-nowrap select-none outline-none transition-[scale] duration-100 ease-(--ease-out) not-disabled:not-aria-disabled:not-data-pending:active:scale-[0.97] motion-reduce:transition-none",
    "focus-visible:outline-2 focus-visible:outline-brand disabled:opacity-50 aria-disabled:opacity-50 data-pending:opacity-70",
    "[&_svg]:size-4 [&_svg]:shrink-0",
    VARIANT[variant],
    SIZE[size],
    extra,
  );

type Props = ComponentProps<typeof Base> & { variant?: Variant; size?: Size };

export function Button({ variant, size, className, ...rest }: Props) {
  return <Base {...rest} className={buttonClass(variant, size, className as string | undefined)} />;
}

/** A square button with only an icon; the label is required, for screen readers and agents. */
export function IconButton({
  variant = "ghost",
  size = "md",
  className,
  ...rest
}: Props & { "aria-label": string }) {
  return <Base {...rest} className={buttonClass(variant, size, clsx(size === "md" ? "w-8 rounded-lg px-0" : "w-[26px] rounded-md px-0", className as string | undefined))} />;
}
