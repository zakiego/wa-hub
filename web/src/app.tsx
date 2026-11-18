import { CloudSlashIcon, WarningCircleIcon } from "@phosphor-icons/react";
import { useEffect } from "react";
import { useResource } from "./lib/api.ts";
import { href, navigate, useLocation } from "./lib/router.ts";
import type { AccountList } from "./lib/types.ts";
import { Shell } from "./shell.tsx";
import { Button } from "./ui/button.tsx";
import { Empty, Skeleton } from "./ui/misc.tsx";
import { InboxView } from "./views/inbox.tsx";
import { StatsView } from "./views/stats.tsx";
import { StatusView } from "./views/status.tsx";

export function App() {
  const { route, params } = useLocation();
  const accounts = useResource<AccountList>("/accounts", { poll: 60_000 });
  const list = accounts.data?.accounts ?? [];
  const current = route.view === "home" ? null : list.find((a) => a.id === route.account);

  useEffect(() => {
    if (route.view === "home" && list[0]) navigate(href(list[0].id), { replace: true });
  }, [route.view, list]);

  if (!accounts.data) {
    if (accounts.error) {
      return (
        <Empty icon={<CloudSlashIcon />} action={<Button onClick={() => accounts.reload()}>Coba lagi</Button>}>
          {accounts.error.message}
        </Empty>
      );
    }
    return (
      <div aria-busy="true" className="flex h-dvh">
        <div className="hidden w-60 flex-col gap-4 border-r border-line p-4 lg:flex">
          <Skeleton className="h-6 w-32" />
          <Skeleton className="w-40" />
          <Skeleton className="w-28" />
        </div>
      </div>
    );
  }
  if (list.length === 0) return <Empty icon={<WarningCircleIcon />}>Belum ada akun</Empty>;
  if (!current) {
    if (route.view === "home") return null;
    return (
      <Empty icon={<WarningCircleIcon />} action={<Button onClick={() => navigate(href(list[0]!.id))}>Ke {list[0]!.label}</Button>}>
        Akun “{route.account}” tidak ada
      </Empty>
    );
  }

  const refreshCounts = () => void accounts.reload();
  return (
    <Shell accounts={list} current={current} route={route} hideTopBar={route.view === "inbox" && route.chatId != null}>
      {route.view === "inbox" && <InboxView key={current.id} account={current} chatId={route.chatId} params={params} onChanged={refreshCounts} />}
      {route.view === "stats" && <StatsView key={current.id} account={current} params={params} />}
      {route.view === "status" && <StatusView key={current.id} account={current} />}
    </Shell>
  );
}
