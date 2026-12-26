// Two synthetic buyers and a control session, over the public HTTP API only.
import { connect } from "node:net";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { expect, root, sleep } from "./lib.mjs";

export const { drills } = JSON.parse(readFileSync(join(root, "contracts", "drills.json"), "utf8"));

/** A control session, as the page has one. */
export async function controls(origin) {
  const session = await fetch(`${origin}/local/session`, { method: "POST" });
  const cookie = session.headers.get("set-cookie").split(";")[0];
  return async (method, path, body) => {
    const r = await fetch(origin + path, { method, headers: { cookie }, body: body && JSON.stringify(body), signal: AbortSignal.timeout(20_000) });
    return { status: r.status, body: await r.json() };
  };
}

/** Runs one experiment and returns its story and the separate check. stopWhen may end it early. */
export async function drill(origin, name, { say = () => {}, stopWhen } = {}) {
  const ask = await controls(origin);
  let started = await ask("POST", "/local/drills", { name });
  for (let i = 0; i < 5 && started.status === 429; i++) { await sleep(500); started = await ask("POST", "/local/drills", { name }); }
  expect(started.status === 202, `${name}: ${started.status} ${JSON.stringify(started.body)}`);
  let last = started.body.seq, stopped = false;
  for (let i = 0; i < 3000; i++) {
    const { body: s } = await ask("GET", "/local/drills");
    if (s.seq !== last) { last = s.seq; say(s); }
    if (s.state === "failed") throw new Error(`${name}: ${s.message}`);
    if (s.state === "done") return (await ask("GET", `/v1/runs/${s.runId}/report`)).body;
    if (stopWhen?.(s) && !stopped) { stopped = true; expect((await ask("DELETE", "/local/drills")).status === 202, "stop was refused"); }
    await sleep(15);
  }
  throw new Error(`${name} never ended`);
}

/** Runs a scenario of the page. Only the local control session may. */
export async function scenario(origin, name) {
  const session = await fetch(`${origin}/local/session`, { method: "POST" });
  const r = await fetch(`${origin}/local/scenarios`, { method: "POST", headers: { cookie: session.headers.get("set-cookie").split(";")[0] }, body: JSON.stringify({ name }), signal: AbortSignal.timeout(20_000) });
  const body = await r.json();
  expect(r.status === 200, `${name}: ${r.status} ${JSON.stringify(body)}`);
  return body;
}

export async function buyers(origin, preset = "duel") {
  const ask = async (method, path, headers = {}, body) => {
    const r = await fetch(origin + path, { method, headers, body: body && JSON.stringify(body), signal: AbortSignal.timeout(15_000) });
    return { status: r.status, replayed: r.headers.get("idempotent-replayed") === "true", cookie: r.headers.get("set-cookie"), body: await r.json() };
  };
  const cookie = (await ask("POST", "/local/session")).cookie.split(";")[0];
  const { body } = await ask("POST", "/v1/runs", { cookie }, { preset });
  const at = `/v1/runs/${body.runId}`;
  const as = (i, key) => ({ authorization: `Bearer ${body.buyers[i].sessionToken}`, ...(key ? { "idempotency-key": key } : {}) });
  const b = {
    run: body.runId,
    ids: body.buyers.map((x) => x.buyerId),
    hold: (i, key, seatId = "C-07") => ask("POST", `${at}/holds`, as(i, key), { seatId }),
    /** Joins the line of a run that has one, and waits to be let in. */
    async join(i) {
      let t = (await ask("POST", `${at}/admissions`, as(i, `join-${b.ids[i]}`))).body;
      for (let n = 0; n < 200 && t.state === "WAITING"; n++) { await sleep(50); t = (await ask("GET", `${at}/admissions/me`, as(i))).body; }
      expect(["ADMITTED", "OPEN"].includes(t.state), `join: ${JSON.stringify(t)}`);
    },
    cancel: (i, key, hold) => ask("POST", `${at}/holds/${hold}/cancel`, as(i, key)),
    checkout: (i, key, hold) => ask("POST", `${at}/holds/${hold}/checkout`, as(i, key)),
    ask: (path) => ask("GET", `${at}${path}`),
    outcome: async (checkout) => (await ask("GET", `${at}/checkouts/${checkout}`)).body,
    order: (i) => ask("GET", `${at}/orders/mine`, as(i)),
    seat: async () => (await ask("GET", `${at}/seats/C-07`)).body,
    history: async () => (await ask("GET", `${at}/seats/C-07/history`)).body,
    /** Holds the seat and starts payment, or fails. */
    async buy(i, key, seat) {
      const held = await b.hold(i, `${key}-hold`, seat);
      expect(held.status === 201, `${key} hold: ${JSON.stringify(held.body)}`);
      const paying = await b.checkout(i, `${key}-pay`, held.body.holdId);
      expect(paying.status === 202, `${key} checkout: ${JSON.stringify(paying.body)}`);
      return paying.body;
    },
    /** Waits until both the seat and the money are settled. */
    async settled(checkout, seconds = 30) {
      for (let i = 0; i < seconds * 50; i++) {
        const v = await b.outcome(checkout);
        if (v.status !== "pending" && v.settlement !== "open") return v;
        await sleep(20);
      }
      throw new Error(`${checkout} never settled: ${JSON.stringify(await b.outcome(checkout))}`);
    },
    /** Sends a checkout, waits until it is stored, and hangs up without reading the answer. */
    async checkoutUnheard(i, key, hold) {
      const { hostname, port } = new URL(origin);
      const socket = connect(Number(port), hostname);
      socket.on("error", () => {});
      socket.pause();
      const headers = Object.entries({ host: `${hostname}:${port}`, "content-length": 0, ...as(i, key) }).map(([k, v]) => `${k}: ${v}\r\n`).join("");
      socket.write(`POST ${at}/holds/${hold}/checkout HTTP/1.1\r\n${headers}\r\n`);
      for (let n = 0; n < 500 && (await b.seat()).state === "HELD"; n++) await sleep(10);
      socket.destroy();
      expect((await b.seat()).state !== "HELD", "the checkout was never stored");
    },
  };
  return b;
}

/** Ordinary sales, and one payment among them that the provider ignores the first
 *  time. Returns what is known about that one, to compare with what is found. */
export async function lateSale(origin, provider, { sales = 12, late = 7, name = "timeout_first" } = {}) {
  const b = await buyers(origin, "smoke");
  const set = await fetch(`${provider}/test/runs/${b.run}/buyers/${b.ids[late]}/scenario`, { method: "PUT", body: JSON.stringify({ name }) });
  expect(set.ok, `scenario: ${set.status}`);
  const { seats } = (await b.ask("/snapshot")).body, bought = [];
  for (let i = 0; i < sales; i++) {
    const seat = seats[i * 5].seatId;
    await b.join(i);
    bought.push({ seat, buyer: b.ids[i], ...(await b.buy(i, `sale-${String(i).padStart(4, "0")}`, seat)) });
    await sleep(100);
  }
  const it = bought[late];
  return { b, bought, run: b.run, seat: it.seat, buyer: it.buyer, trace: it.requestId, checkout: it.checkoutId, settled: () => Promise.all(bought.map((x) => b.settled(x.checkoutId))) };
}
