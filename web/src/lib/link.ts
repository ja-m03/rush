// A WebSocket that comes back by itself. It knows nothing about seats.
export type LinkState = "connecting" | "live" | "lost";
export interface Io {
  open(path: string): Pick<WebSocket, "close" | "onopen" | "onmessage" | "onclose">;
  wait(ms: number, then: () => void): () => void; // returns how to call it off
  random(): number;
}
export const browser: Io = {
  open: (path) => new WebSocket(new URL(path, location.href.replace(/^http/, "ws"))),
  wait: (ms, then) => { const t = setTimeout(then, ms); return () => clearTimeout(t); },
  random: Math.random,
};

/** The service says something at least every two seconds. */
export const SILENCE_MS = 5000;
export const backoff = (failures: number, random: number) => Math.min(5000, 250 * 2 ** Math.min(failures, 10)) * (0.5 + random / 2);

export interface Following {
  /** Runs before every attempt, for example to read a snapshot. May fail. */
  prepare?: () => Promise<void>;
  path: () => string;
  /** Returns false to throw the connection away and start again. */
  receive: (message: unknown) => boolean;
  state: (s: LinkState) => void;
}

/** Follows an address until the returned function is called. */
export function follow(f: Following, io: Io = browser): () => void {
  let over = false, failures = 0, drop = () => {}, cancel = () => {};
  const attempt = async () => {
    try { await f.prepare?.(); } catch { if (!over) again(); return; }
    if (over) return;
    const socket = io.open(f.path());
    let ended = false, listen = () => {};
    const end = () => {
      if (ended) return;
      ended = true; listen(); drop = () => {};
      socket.onmessage = socket.onclose = socket.onopen = null;
      socket.close();
      if (!over) again();
    };
    const hear = () => { listen(); listen = io.wait(SILENCE_MS, end); }; // also gives up on connecting
    drop = end;
    hear();
    socket.onclose = end;
    socket.onmessage = ({ data }) => {
      hear();
      let ok = false;
      try { ok = f.receive(JSON.parse(String(data))); } catch { /* damaged, start again */ }
      if (!ok) return end();
      failures = 0;
      f.state("live");
    };
  };
  const again = () => { f.state("lost"); cancel = io.wait(backoff(failures++, io.random()), attempt); };
  f.state("connecting");
  void attempt();
  return () => { over = true; cancel(); drop(); };
}
