import { createAgent, registerTools } from "@ui-sdk/react/agent";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./app.tsx";
import "./styles.css";

// A browser agent (WebMCP) can read and drive the dashboard; marked steps ask first.
const agent = createAgent({ allow: (step) => (step.confirm ? window.confirm(step.confirm) : true) });
registerTools(agent, { allow: () => true });

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
