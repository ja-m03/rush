"use client";
import { useEffect, useRef, useState } from "react";

// In the order of the page.
const sections = [["break", "Break it"], ["line", "The line"], ["crowd", "The crowd"], ["crash", "When it crashes"], ["watch", "Watch it run"], ["how", "How it works"], ["run", "Run it yourself"]] as const;

/** The name, where the picture comes from, and the way to each section. On a narrow screen
 *  the sections are behind a button. They push the page down and cover nothing. */
export function Masthead({ mode, live }: { mode: string; live: boolean }) {
  const [open, setOpen] = useState(false), button = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (!open) return;
    const close = (e: KeyboardEvent) => { if (e.key === "Escape") { setOpen(false); button.current?.focus(); } };
    addEventListener("keydown", close);
    return () => removeEventListener("keydown", close);
  }, [open]);
  return (
    <header className="masthead">
      <a className="skip" href="#content">Skip to the content</a>
      <h1>RUSH</h1>
      <p className={`mode ${live ? "is-live" : ""}`}>{mode}</p>
      <nav aria-label="Page">
        <button ref={button} type="button" className="quiet" aria-expanded={open} aria-controls="sections" onClick={() => setOpen(!open)}>Sections</button>
        <ul id="sections" className={open ? "is-open" : ""}>{sections.map(([id, name]) => <li key={id}><a href={`#${id}`} onClick={() => setOpen(false)}>{name}</a></li>)}</ul>
      </nav>
    </header>
  );
}
