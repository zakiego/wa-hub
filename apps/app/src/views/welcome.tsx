import { useEffect } from "react";
import { AddNumberFlow } from "../components/add-number.tsx";

/** wa-hub's mark: a hub with three spokes, each ending in a number it holds. */
function Mark() {
  return (
    <svg aria-hidden="true" viewBox="0 0 32 32" className="size-10 text-strong">
      <rect width="32" height="32" rx="9" fill="currentColor" />
      <g stroke="var(--canvas)" strokeWidth="2" strokeLinecap="round">
        <path d="M16 16 9.5 10M16 16l6.5-6M16 16v7.5" />
      </g>
      <g fill="var(--canvas)">
        <circle cx="16" cy="16" r="3.2" />
        <circle cx="9" cy="9.5" r="2" />
        <circle cx="23" cy="9.5" r="2" />
        <circle cx="16" cy="24" r="2" />
      </g>
    </svg>
  );
}

/** A fresh wa-hub with no number yet: one screen that adds and links the first one. */
export function Welcome({ onStart, onDone }: { onStart: () => void; onDone: () => void }) {
  // eslint-disable-next-line react-hooks/exhaustive-deps -- once, on mount: the screen stays up until its flow closes
  useEffect(() => onStart(), []);
  return (
    <main className="flex min-h-dvh flex-col items-center bg-canvas px-4 pt-12 pb-12 md:pt-[14vh]">
      <div className="flex w-full max-w-md flex-col gap-8">
        <div className="flex flex-col items-center gap-4 text-center">
          <Mark />
          <h1 className="text-2xl font-semibold text-strong">Tambah nomor pertama</h1>
        </div>
        <section aria-label="Tambah nomor" className="rounded-2xl bg-control p-6 card-edge">
          <AddNumberFlow
            cancellable={false}
            onClose={onDone}
            header={({ title, stepper, titleRef }) => (
              <div className="flex flex-col gap-4">
                {stepper}
                {title !== "Tambah nomor" && (
                  <h2 ref={titleRef} tabIndex={-1} className="text-lg font-semibold text-strong outline-none">
                    {title}
                  </h2>
                )}
              </div>
            )}
          />
        </section>
      </div>
    </main>
  );
}
