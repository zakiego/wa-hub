// ShimmeringText from the ElevenLabs UI registry (ui.elevenlabs.io), adapted: this app's color tokens,
// `cn` from the cn package, and plain text when the user asks for reduced motion.
import { motion, useInView, useReducedMotion, type UseInViewOptions } from "motion/react";
import { cn } from "cn";
import { useMemo, useRef, type CSSProperties } from "react";

type ShimmeringTextProps = {
  /** Text to display with the shimmer */
  text: string;
  /** One sweep, in seconds */
  duration?: number;
  delay?: number;
  repeat?: boolean;
  /** Pause between sweeps, in seconds */
  repeatDelay?: number;
  className?: string;
  /** Start when the text scrolls into view */
  startOnView?: boolean;
  once?: boolean;
  inViewMargin?: UseInViewOptions["margin"];
  /** Shimmer width, per character */
  spread?: number;
};

export function ShimmeringText({
  text,
  duration = 2,
  delay = 0,
  repeat = true,
  repeatDelay = 0.5,
  className,
  startOnView = true,
  once = false,
  inViewMargin,
  spread = 2,
}: ShimmeringTextProps) {
  const ref = useRef<HTMLSpanElement>(null);
  const inView = useInView(ref, { once, margin: inViewMargin });
  const reduce = useReducedMotion();
  const width = useMemo(() => text.length * spread, [text, spread]);

  if (reduce) return <span className={cn("text-subtle", className)}>{text}</span>;

  return (
    <motion.span
      ref={ref}
      data-slot="shimmering-text"
      className={cn(
        "relative inline-block bg-[length:250%_100%,auto] bg-clip-text text-transparent",
        "[--base-color:var(--subtle)] [--shimmer-color:var(--strong)]",
        "[background-repeat:no-repeat,padding-box]",
        "[--shimmer-bg:linear-gradient(90deg,transparent_calc(50%-var(--spread)),var(--shimmer-color),transparent_calc(50%+var(--spread)))]",
        className,
      )}
      style={
        {
          "--spread": `${width}px`,
          backgroundImage: "var(--shimmer-bg), linear-gradient(var(--base-color), var(--base-color))",
        } as CSSProperties
      }
      initial={{ backgroundPosition: "100% center", opacity: 0 }}
      animate={!startOnView || inView ? { backgroundPosition: "0% center", opacity: 1 } : {}}
      transition={{
        backgroundPosition: { repeat: repeat ? Infinity : 0, duration, delay, repeatDelay, ease: "linear" },
        opacity: { duration: 0.3, delay },
      }}
    >
      {text}
    </motion.span>
  );
}
