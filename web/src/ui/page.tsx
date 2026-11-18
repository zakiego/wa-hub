import { ListIcon } from "@phosphor-icons/react";
import { clsx } from "clsx";
import { createContext, useContext, type ReactNode } from "react";
import { IconButton } from "./button.tsx";

export const ShellContext = createContext<{ openMenu: () => void; openPalette: () => void }>({
  openMenu: () => {},
  openPalette: () => {},
});

export function PageHeader({ title, icon, children, className }: { title: ReactNode; icon?: ReactNode; children?: ReactNode; className?: string }) {
  const { openMenu } = useContext(ShellContext);
  return (
    <header className={clsx("flex h-[52px] shrink-0 items-center gap-2 border-b border-hairline px-2 pt-[env(safe-area-inset-top)] md:px-4", className)}>
      <IconButton aria-label="Buka menu" className="lg:hidden" onClick={openMenu}>
        <ListIcon />
      </IconButton>
      {icon && <span className="text-subtle max-lg:hidden [&_svg]:size-4">{icon}</span>}
      <h1 className="min-w-0 truncate text-[13px] font-[590] text-strong">{title}</h1>
      {children && <div className="ml-auto flex min-w-0 items-center gap-1.5">{children}</div>}
    </header>
  );
}

export function Kbd({ children }: { children: ReactNode }) {
  return (
    <kbd className="inline-flex h-[18px] min-w-[18px] items-center justify-center rounded-[4px] px-1 font-sans text-[11px] font-medium text-subtle shadow-[0_0_0_1px_var(--line)]">
      {children}
    </kbd>
  );
}
