import { Field as BaseField, FieldDescription, FieldError, FieldLabel } from "@ui-sdk/react/field";
import { Input as BaseInput } from "@ui-sdk/react/input";
import { Textarea as BaseTextarea } from "@ui-sdk/react/textarea";
import { clsx } from "clsx";
import type { ComponentProps, ReactNode } from "react";

const CONTROL =
  "w-full rounded-xl bg-control px-3 text-sm text-text placeholder:text-placeholder ring-edge outline-none transition-shadow duration-150 focus-visible:shadow-[0_0_0_1px_var(--subtle),0_0_0_4px_var(--tint)] focus-visible:outline-none data-invalid:shadow-[0_0_0_1.5px_var(--bad)] max-md:text-base motion-reduce:transition-none";

export function Field({
  label,
  hideLabel,
  description,
  error,
  className,
  children,
  ...rest
}: Omit<ComponentProps<typeof BaseField>, "children"> & { label: string; hideLabel?: boolean; description?: ReactNode; error?: string | null; children: ReactNode }) {
  return (
    <BaseField {...rest} invalid={error ? true : undefined} className={clsx("flex flex-col gap-2", className as string)}>
      <FieldLabel className={hideLabel ? "sr-only" : "text-sm font-medium text-text"}>{label}</FieldLabel>
      {children}
      {description && <FieldDescription className="text-[13px] text-label">{description}</FieldDescription>}
      {error && <FieldError match className="text-sm text-bad-text">{error}</FieldError>}
    </BaseField>
  );
}

export function Input({ className, ...rest }: ComponentProps<typeof BaseInput>) {
  return <BaseInput {...rest} className={clsx(CONTROL, "h-9", className as string)} />;
}

export function Textarea({ className, ...rest }: ComponentProps<typeof BaseTextarea>) {
  return <BaseTextarea {...rest} className={clsx(CONTROL, "min-h-20 resize-y py-2 leading-normal", className as string)} />;
}
