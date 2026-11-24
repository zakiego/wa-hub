import { readDevData, setDevData, type DevData } from "../lib/api.ts";

const STATES: Array<{ id: DevData; label: string }> = [
  { id: "demo", label: "Demo data" },
  { id: "worst", label: "Worst case" },
  { id: "empty", label: "Empty" },
  { id: "parked", label: "Parked" },
];

/** break-ui's switch. Dev builds only; chrome, not part of the design. */
export function DevDataToggle() {
  const current = readDevData();
  return (
    <div
      data-agent-hidden
      style={{ position: "fixed", bottom: "calc(84px + env(safe-area-inset-bottom))", opacity: 0.85, left: "50%", transform: "translateX(-50%)", zIndex: 100, display: "flex", gap: 2, padding: 2, borderRadius: 8, background: "#e5e5e5", font: "12px system-ui", boxShadow: "0 1px 3px #0003" }}
    >
      {STATES.map((s) => (
        <button
          key={s.id}
          type="button"
          onClick={() => setDevData(s.id)}
          style={{ border: 0, borderRadius: 6, padding: "4px 10px", background: s.id === current ? "#fff" : "transparent", color: "#171717", cursor: "default" }}
        >
          {s.label}
        </button>
      ))}
    </div>
  );
}
