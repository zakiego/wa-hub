import { createAgent, registerTools } from "@ui-sdk/react/agent";
import { lazy, StrictMode, Suspense } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./app.tsx";
import "./styles.css";

// A browser agent (WebMCP) can read and drive the dashboard; marked steps ask first.
const agent = createAgent({ allow: (step) => (step.confirm ? window.confirm(step.confirm) : true) });
registerTools(agent, { allow: () => true });

const DevDataToggle = import.meta.env.DEV ? lazy(() => import("./dev/toggle.tsx").then((m) => ({ default: m.DevDataToggle }))) : null;

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
    {DevDataToggle && (
      <Suspense>
        <DevDataToggle />
      </Suspense>
    )}
  </StrictMode>,
);
