import { readDevData, setDevData, type DevData } from "../lib/api.ts";

const STATES: Array<{ id: DevData; label: string }> = [
  { id: "demo", label: "Demo" },
  { id: "worst", label: "Worst" },
  { id: "empty", label: "Empty" },
  { id: "parked", label: "Parked" },
  { id: "fresh", label: "Fresh" },
];

/** break-ui's switch. Dev builds only; chrome, not part of the design. Inline styles read the app's tokens, so it follows dark mode. */
export function DevDataToggle() {
  const current = readDevData();
  return (
    <div
      data-agent-hidden
      role="group"
      aria-label="Dev data"
      style={{
        position: "fixed",
        bottom: "calc(84px + env(safe-area-inset-bottom))",
        left: "50%",
        transform: "translateX(-50%)",
        zIndex: 100,
        display: "flex",
        gap: 2,
        padding: 3,
        maxWidth: "calc(100vw - 32px)",
        overflowX: "auto",
        borderRadius: 999,
        background: "var(--tint)",
        boxShadow: "0 0 0 1px var(--line), var(--shadow-lg)",
        font: "500 11px/1 var(--font-sans)",
        letterSpacing: 0,
        opacity: 0.92,
      }}
    >
      {STATES.map((s) => {
        const on = s.id === current;
        return (
          <button
            key={s.id}
            type="button"
            aria-pressed={on}
            onClick={() => setDevData(s.id)}
            style={{
              flex: "none",
              border: 0,
              borderRadius: 999,
              padding: "6px 10px",
              background: on ? "var(--base)" : "transparent",
              boxShadow: on ? "0 0 0 1px var(--line), var(--shadow-xs)" : "none",
              color: on ? "var(--strong)" : "var(--subtle)",
              font: "inherit",
              cursor: "default",
              whiteSpace: "nowrap",
            }}
          >
            {s.label}
          </button>
        );
      })}
    </div>
  );
}
