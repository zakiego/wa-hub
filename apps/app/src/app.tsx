import { CloudSlashIcon, WarningCircleIcon } from "@phosphor-icons/react";
import { lazy, Suspense, useEffect, useState } from "react";
import { useResource } from "./lib/api.ts";
import { loadConnections, loadInbox, loadNumbers, loadStats, loadStatus, warm, warmCode } from "./lib/paths.ts";
import { href, navigate, parseRoute, useLocation } from "./lib/router.ts";
import type { AccountList } from "./lib/types.ts";
import { Shell } from "./shell.tsx";
import { Button } from "./ui/button.tsx";
import { Empty, PageBoundary, Skeleton } from "./ui/misc.tsx";

const InboxView = lazy(() => loadInbox().then((m) => ({ default: m.InboxView })));
const StatsView = lazy(() => loadStats().then((m) => ({ default: m.StatsView })));
const StatusView = lazy(() => loadStatus().then((m) => ({ default: m.StatusView })));
const ConnectionsView = lazy(() => loadConnections().then((m) => ({ default: m.ConnectionsView })));
const NumbersView = lazy(() => loadNumbers().then((m) => ({ default: m.NumbersView })));
const Welcome = lazy(() => import("./views/welcome.tsx").then((m) => ({ default: m.Welcome })));

// The first page's code loads alongside the accounts request, not after it.
if (typeof location !== "undefined") {
  const first = parseRoute(location.pathname);
  if (first.view === "inbox" || first.view === "home") warmCode("inbox");
  if (first.view === "inbox" && first.chatId != null) warmCode("chat");
  if (first.view === "stats" || first.view === "status" || first.view === "connections" || first.view === "numbers") warmCode(first.view);
}

export function App() {
  const { route, params } = useLocation();
  const accounts = useResource<AccountList>("/accounts", { poll: 60_000 });
  const list = accounts.data?.accounts ?? [];
  const current = route.view === "home" ? null : list.find((a) => a.id === route.account);
  // The first number is added on the welcome screen, which stays up until its flow is closed, even once the list has the new number.
  const [onboarding, setOnboarding] = useState(false);
  const welcome = accounts.data != null && (list.length === 0 || onboarding);

  useEffect(() => {
    if (route.view === "home" && list[0] && !welcome) navigate(href(list[0].id), { replace: true });
  }, [route.view, list, welcome]);

  // Once the first page is up, warm the others so switching never waits.
  const currentId = current?.id;
  useEffect(() => {
    if (!currentId) return;
    const t = window.setTimeout(() => (["inbox", "stats", "status"] as const).forEach((v) => warm(currentId, v)), 600);
    return () => window.clearTimeout(t);
  }, [currentId]);

  if (!accounts.data) {
    if (accounts.error) {
      return (
        <Empty icon={<CloudSlashIcon />} action={<Button onClick={() => accounts.reload()}>Coba lagi</Button>}>
          {accounts.error.message}
        </Empty>
      );
    }
    return (
      <div aria-busy="true" className="flex h-dvh bg-canvas">
        <div className="hidden w-[248px] flex-col gap-4 px-4 py-4 lg:flex">
          <Skeleton className="h-4 w-28" />
          <Skeleton className="w-36" />
          <Skeleton className="w-24" />
        </div>
        <div className="flex-1 lg:py-2 lg:pr-2">
          <div className="h-full bg-surface lg:rounded-2xl lg:shadow-[0_0_0_1px_var(--line)]" />
        </div>
      </div>
    );
  }
  if (welcome) {
    return (
      <Suspense>
        <Welcome onStart={() => setOnboarding(true)} onDone={() => setOnboarding(false)} />
      </Suspense>
    );
  }
  if (!current) {
    if (route.view === "home") return null;
    return (
      <Empty icon={<WarningCircleIcon />} action={<Button onClick={() => navigate(href(list[0]!.id))}>Ke {list[0]!.label}</Button>}>
        Nomor “{route.account}” tidak ada
      </Empty>
    );
  }

  const refreshCounts = () => void accounts.reload();
  return (
    <Shell accounts={list} current={current} route={route}>
      <PageBoundary key={route.view}>
        <Suspense>
          {route.view === "inbox" && <InboxView key={current.id} account={current} chatId={route.chatId} params={params} onChanged={refreshCounts} />}
          {route.view === "stats" && <StatsView key={current.id} account={current} params={params} />}
          {route.view === "status" && <StatusView key={current.id} account={current} />}
          {route.view === "connections" && <ConnectionsView key={current.id} account={current} params={params} />}
          {route.view === "numbers" && <NumbersView account={current} />}
        </Suspense>
      </PageBoundary>
    </Shell>
  );
}
