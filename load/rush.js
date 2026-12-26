// k6 sends one kind of request at a fixed rate, whether or not the service keeps
// up. It answers "how much of this one thing can be served", nothing about buyers
// or sales: whole journeys are the work of `sim`. The two never run together.
//
// Start it with `rush bench`, which prepares the input on a throwaway stack.
// It refuses every address that is not this computer.
import http from "k6/http";
import exec from "k6/execution";
import { SharedArray } from "k6/data";
import { Counter, Trend } from "k6/metrics";

const target = __ENV.TARGET;
if (!/^http:\/\/127\.0\.0\.1:\d{2,5}$/.test(target)) throw new Error("only a service on this computer may be loaded");

const plan = JSON.parse(open(__ENV.PLAN)); // { run, vus, steps: [{ name, profile, rate, seconds, startS, offset }], thresholds, answers }
const buyers = new SharedArray("buyers", () => JSON.parse(open(__ENV.BUYERS))); // [[buyerId, session]]
const seats = new SharedArray("seats", () => JSON.parse(open(__ENV.SEATS)));

// Each answer the service may give is counted by its name. Anything else is
// "unexpected" and never disappears in an average.
const answers = new Counter("answers");
const served = new Trend("served", true);
http.setResponseCallback(http.expectedStatuses(200, 201, 409, 429));

const thresholds = {};
for (const step of plan.steps) {
  // k6 only reports a part of a metric if a threshold names it. These always hold.
  thresholds[`http_req_duration{scenario:${step.name}}`] = ["max>=0"];
  thresholds[`iterations{scenario:${step.name}}`] = ["count>=0"];
  thresholds[`dropped_iterations{scenario:${step.name}}`] = ["count>=0"];
  for (const answer of plan.answers) {
    thresholds[`answers{scenario:${step.name},answer:${answer}}`] = ["count>=0"];
    thresholds[`served{scenario:${step.name},answer:${answer}}`] = ["max>=0"];
  }
}
for (const [metric, rules] of Object.entries(plan.thresholds)) thresholds[metric] = (thresholds[metric] ?? []).concat(rules);

export const options = {
  discardResponseBodies: false, noCookiesReset: true, thresholds, systemTags: ["scenario", "status"],
  summaryTrendStats: ["count", "min", "med", "p(95)", "p(99)", "max"],
  scenarios: Object.fromEntries(plan.steps.map((s) => [s.name, {
    executor: "constant-arrival-rate", exec: "send", rate: s.rate, timeUnit: "1s", duration: `${s.seconds}s`, startTime: `${s.startS}s`,
    preAllocatedVUs: plan.vus, maxVUs: plan.vus, gracefulStop: "5s",
  }])),
};
const steps = Object.fromEntries(plan.steps.map((s) => [s.name, s]));

function note(res, fine) {
  let answer = "unexpected";
  if (res.status === 0) answer = "no_answer";
  else if (res.status === fine) answer = "ok";
  else if (res.status === 409 || res.status === 429) { try { answer = res.json("code"); } catch (_) { /* stays unexpected */ } }
  if (!plan.answers.includes(answer)) answer = "unexpected";
  answers.add(1, { answer });
  served.add(res.timings.duration, { answer });
  return answer;
}

const params = (session, key) => ({ timeout: "10s", headers: Object.assign({ authorization: `Bearer ${session}` }, key ? { "idempotency-key": key, "content-type": "application/json" } : {}) });

export function send() {
  const step = steps[exec.scenario.name], i = step.offset + exec.scenario.iterationInTest;
  const at = `${target}/v1/runs/${plan.run}`, [, session] = buyers[i % buyers.length], seat = seats[i % seats.length];
  switch (step.profile) {
    case "look": return void note(http.get(`${at}/seats/${seat}`, { timeout: "10s" }), 200);
    case "join": return void note(http.post(`${at}/admissions`, null, params(session, `joining:${i}`)), 201);
    case "ask": return void note(http.get(`${at}/admissions/me`, params(session)), 200);
    case "rivals": return void note(http.post(`${at}/holds`, JSON.stringify({ seatId: seats[0] }), params(session, `rivals-:${i}`)), 201);
    case "claim": {
      const held = http.post(`${at}/holds`, JSON.stringify({ seatId: seat }), params(session, `claiming:${i}`));
      if (note(held, 201) !== "ok") return;
      return void note(http.post(`${at}/holds/${held.json("holdId")}/cancel`, null, params(session, `cancelling:${i}`)), 200);
    }
    default: throw new Error(`unknown profile ${step.profile}`);
  }
}

export const handleSummary = (data) => ({ [__ENV.OUT]: JSON.stringify(data) });
