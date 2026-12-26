import { PACES } from "@/lib/player";

const icons = {
  reset: "M5 4v12M16 4L8 10l8 6z", back: "M13 4l-7 6 7 6", play: "M6 3.5v13l11-6.5z",
  pause: "M6 4h3v12H6zM12 4h3v12h-3z", forward: "M7 4l7 6-7 6", end: "M4 4l8 6-8 6zM15 4v12",
};

export function Tool({ icon, label, onClick, disabled }: { icon: keyof typeof icons; label: string; onClick: () => void; disabled: boolean }) {
  return (
    <button type="button" className="tool" aria-label={label} title={label} onClick={onClick} disabled={disabled}>
      <svg viewBox="0 0 20 20" aria-hidden="true" className={icon === "back" || icon === "forward" ? "line" : undefined}><path d={icons[icon]} /></svg>
    </button>
  );
}

const paceNames = { 0.5: "Half as fast", 1: "Usual speed", 2: "Twice as fast" } as const;

/** Moves through recorded steps. Without any, everything is switched off. */
export function Transport({ name = "Playback", total, applied, playing, clock, said, note, pace, onPace, onSeek, onPlay, onPause }: {
  name?: string; total: number; applied: number; playing: boolean; clock: string;
  said: string; // the step in words, for whoever cannot see it
  note: string; pace: number; onPace: (pace: number) => void;
  onSeek: (applied: number) => void; onPlay: () => void; onPause: () => void;
}) {
  const none = total === 0;
  return (
    <section className="transport" aria-label={name}>
      <div className="tools">
        <Tool icon="reset" label="Back to start" onClick={() => onSeek(0)} disabled={none || applied === 0} />
        <Tool icon="back" label="Previous step" onClick={() => onSeek(applied - 1)} disabled={none || applied === 0} />
        <Tool icon={playing ? "pause" : "play"} label={playing ? "Pause" : "Play"} onClick={playing ? onPause : onPlay} disabled={none} />
        <Tool icon="forward" label="Next step" onClick={() => onSeek(applied + 1)} disabled={none || applied === total} />
        <Tool icon="end" label="Skip to outcome" onClick={() => onSeek(total)} disabled={none || applied === total} />
        <label className="pace"><span className="sr">Playback speed</span><select value={pace} onChange={(e) => onPace(Number(e.target.value))}>{PACES.map((p) => <option key={p} value={p}>{paceNames[p]}</option>)}</select></label>
      </div>
      <div className="scrub">
        <input type="range" min={0} max={total || 1} step={1} value={applied} disabled={none} aria-label="Step"
          aria-valuetext={none ? "Nothing recorded yet" : `Step ${applied} of ${total}. ${said}`}
          style={{ "--done": `${total ? (applied / total) * 100 : 0}%` } as React.CSSProperties}
          onChange={(e) => onSeek(Number(e.target.value))} />
      </div>
      <p className="clock"><b>{clock}</b><span>{none ? "Nothing recorded yet" : note}</span></p>
    </section>
  );
}
