import { useCallback, useEffect, useState } from "react";

/** How fast steps follow each other, compared with the usual pace. */
export const PACES = [0.5, 1, 2] as const;

/** Plays numbered steps one after the other. Step 0 is the start. */
export function usePlayer(total: number, stepMs = 850) {
  const [at, setAt] = useState(0);
  const [until, setUntil] = useState(0); // 0 is not playing
  const [pace, setPace] = useState(1);
  const applied = Math.min(at, total), end = Math.min(until, total);
  useEffect(() => {
    if (!until || !total) return;
    if (applied >= end) { setUntil(0); return; }
    const timer = setTimeout(() => setAt(applied + 1), (applied === 0 ? 250 : stepMs) / pace);
    return () => clearTimeout(timer);
  }, [until, end, applied, total, stepMs, pace]);
  const play = useCallback((from = 0, to = Infinity) => {
    // With reduced motion, go straight to the outcome. Stepping still works.
    const instant = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    setAt(instant ? to : from);
    setUntil(instant ? 0 : to);
  }, []);
  const seek = useCallback((to: number) => { setUntil(0); setAt(Math.max(0, to)); }, []);
  return { applied, playing: until > 0, play, seek, pause: () => setUntil(0), pace, setPace };
}
