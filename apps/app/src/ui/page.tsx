import { Button as BaseButton } from "@ui-sdk/react/button";
import { clsx } from "clsx";
import { createContext, useContext, type ReactNode } from "react";
import type { Account } from "../lib/types.ts";

export const ShellContext = createContext<{ openMenu: () => void; openPalette: () => void; addNumber: (start?: Account) => void; account: string }>({
  openMenu: () => {},
  openPalette: () => {},
  addNumber: () => {},
  account: "",
});

/** The account's first letter on a dark square: the account's mark in the sidebar, the switcher and the sheet. */
export function Monogram({ label, size = 20 }: { label: string; size?: 20 | 24 | 28 | 32 | 40 }) {
  return (
    <span
      aria-hidden="true"
      className="flex shrink-0 items-center justify-center bg-strong font-semibold text-canvas"
      style={{ width: size, height: size, borderRadius: size >= 32 ? 10 : size >= 24 ? 7 : 5, fontSize: size >= 40 ? 16 : size >= 24 ? 12 : 11 }}
    >
      {label.slice(0, 1).toUpperCase()}
    </span>
  );
}

/**
 * The bar on top of a page. Below lg the sidebar is gone, so the account's mark sits on the left and opens the account sheet;
 * the pages themselves live in the bottom bar.
 */
export function PageHeader({ title, icon, children, className }: { title: ReactNode; icon?: ReactNode; children?: ReactNode; className?: string }) {
  const { openMenu, account } = useContext(ShellContext);
  return (
    <header className={clsx("box-content flex h-[52px] shrink-0 items-center gap-2 border-b border-hairline pt-[env(safe-area-inset-top)] pr-2 pl-3 md:pr-3 md:pl-4", className)}>
      {account && (
        <BaseButton
          aria-label="Ganti nomor"
          onClick={openMenu}
          className="-ml-1 flex size-9 shrink-0 cursor-default items-center justify-center rounded-lg outline-none active:bg-tint focus-visible:outline-2 focus-visible:outline-brand lg:hidden"
        >
          <Monogram label={account} size={24} />
        </BaseButton>
      )}
      {icon && <span className="text-subtle max-lg:hidden [&_svg]:size-4">{icon}</span>}
      <h1 className="min-w-0 truncate text-xl leading-6 font-[590] text-strong md:text-sm md:leading-5">{title}</h1>
      {children && <div className="ml-auto flex min-w-0 items-center gap-1">{children}</div>}
    </header>
  );
}

/** Every page's content column: one width and one position, so the first card never jumps between pages. */
export const PAGE_BODY = "mx-auto flex w-full max-w-[1100px] flex-col gap-5 px-4 py-6 md:px-8 md:py-8";

export function Kbd({ children }: { children: ReactNode }) {
  return (
    <kbd className="inline-flex h-[18px] min-w-[18px] items-center justify-center rounded-[4px] px-1 font-sans text-2xs font-medium text-subtle shadow-[0_0_0_1px_var(--line)]">
      {children}
    </kbd>
  );
}
