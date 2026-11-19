import { Dialog, DialogBackdrop, DialogContent, DialogTitle } from "@ui-sdk/react/dialog";
import { Drawer, DrawerBackdrop, DrawerContent, DrawerTitle } from "@ui-sdk/react/drawer";
import { MenuContent, MenuItem, MenuSeparator } from "@ui-sdk/react/menu";
import { Tooltip, TooltipContent, TooltipTrigger } from "@ui-sdk/react/tooltip";
import { clsx } from "clsx";
import type { ComponentProps, ReactElement, ReactNode } from "react";

const SURFACE = "bg-control text-text shadow-[0_0_0_1px_var(--line),var(--shadow-lg)]";

export function MenuPopup({ className, ...rest }: ComponentProps<typeof MenuContent>) {
  return (
    <MenuContent
      sideOffset={8}
      {...rest}
      className={clsx("popup z-50 min-w-44 rounded-lg p-1.5 outline-none", SURFACE, className as string)}
    />
  );
}

export function MenuRow({ className, ...rest }: ComponentProps<typeof MenuItem>) {
  return (
    <MenuItem
      {...rest}
      className={clsx(
        "flex min-h-[33px] cursor-default items-center gap-2 rounded-md px-2 py-1.5 text-sm outline-none select-none",
        "data-highlighted:bg-tint data-disabled:opacity-50 data-destructive:text-bad-text [&_svg]:size-4 [&_svg]:text-subtle",
        className as string,
      )}
    />
  );
}

export const MenuLine = () => <MenuSeparator className="-mx-1.5 my-1 h-px bg-hairline" />;

/** A short hint on hover or focus. 600 ms in, nothing on the way out (TASTE.md). */
export function Tip({
  label,
  children,
  side = "top",
  disabled,
}: {
  label: ReactNode;
  children: ReactElement<Record<string, unknown>>;
  side?: "top" | "bottom" | "left" | "right";
  disabled?: boolean;
}) {
  return (
    <Tooltip delay={600} closeDelay={0} disabled={disabled}>
      <TooltipTrigger render={children} />
      <TooltipContent
        side={side}
        sideOffset={8}
        className={clsx("popup z-50 max-w-72 rounded-md px-2.5 py-1.5 text-sm", SURFACE)}
      >
        {label}
      </TooltipContent>
    </Tooltip>
  );
}

export function Modal({
  open,
  onOpenChange,
  title,
  children,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  children: ReactNode;
}) {
  return (
    <Dialog open={open} onOpenChange={(o) => onOpenChange(o)}>
      <DialogBackdrop className="fixed inset-0 z-40 bg-(--scrim) transition-opacity duration-150 data-starting-style:opacity-0 data-ending-style:opacity-0 motion-reduce:transition-none" />
      <DialogContent
        className={clsx(
          "popup fixed top-16 left-1/2 z-50 flex w-[min(24rem,calc(100vw-2rem))] -translate-x-1/2 flex-col gap-5 rounded-xl p-6 outline-none [--transform-origin:top]",
          SURFACE,
        )}
      >
        <DialogTitle className="text-base font-semibold text-strong [overflow-wrap:anywhere]">{title}</DialogTitle>
        {children}
      </DialogContent>
    </Dialog>
  );
}

/** A panel from the right: the chat's info below 1440px. On a phone it takes the whole screen, like a pushed page. */
export function Panel({
  open,
  onOpenChange,
  title,
  className,
  children,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  className?: string;
  children: ReactNode;
}) {
  return (
    <Drawer open={open} onOpenChange={(o) => onOpenChange(o)} side="right" preventEdgeSwipe>
      <DrawerBackdrop className="fixed inset-0 size-full bg-(--sheet-scrim)" />
      <DrawerContent
        className={clsx(
          "flex h-dvh w-screen flex-col overflow-hidden bg-surface outline-none sm:w-[min(24rem,100vw)] sm:shadow-[0_0_0_1px_var(--line),var(--shadow-lg)]",
          className,
        )}
      >
        <DrawerTitle className="sr-only">{title}</DrawerTitle>
        {children}
      </DrawerContent>
    </Drawer>
  );
}

/** A sheet from the bottom edge, sized to its content and swiped down to close. */
export function Sheet({
  open,
  onOpenChange,
  title,
  children,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  children: ReactNode;
}) {
  return (
    <Drawer open={open} onOpenChange={(o) => onOpenChange(o)} side="bottom">
      <DrawerBackdrop className="fixed inset-0 size-full bg-(--sheet-scrim)" />
      <DrawerContent className="flex max-h-[85dvh] w-screen flex-col overflow-hidden rounded-t-2xl bg-surface pb-[max(0.75rem,env(safe-area-inset-bottom))] outline-none shadow-[0_0_0_1px_var(--line),var(--shadow-lg)] md:mx-auto md:max-w-md">
        <span aria-hidden="true" className="mx-auto mt-2 h-1 w-9 shrink-0 rounded-full bg-fill" />
        <DrawerTitle className="px-5 pt-3 pb-2 text-lg font-[590] text-strong">{title}</DrawerTitle>
        <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">{children}</div>
      </DrawerContent>
    </Drawer>
  );
}
