// RUSH in its containers, under a project name, ports and storage of its own.
// It needs Docker, so it stands beside the numbered gates and not among them.
import { mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { checked } from "../audience.mjs";
import { buyers, controls, drill, drills } from "../client.mjs";
import { Instance, localSecrets } from "../instance.mjs";
import { build, dockerEnv, expect, freePort, gate, get, revision, root, run, sleep } from "../lib.mjs";
import { containers } from "../operations.mjs";
import { askObservers } from "../observe.mjs";
import { query, verified } from "../recovery.mjs";
import { buildWeb, livePage } from "../web.mjs";

const project = "rush-check"; // never the project that holds somebody's data

export default async function containerGate() {
  const [pgPort, apiPort, grafanaPort] = await Promise.all([freePort(), freePort(), freePort()]);
  const stack = new Instance({ name: project, dir: join(root, ".data", "disposable", project), secrets: localSecrets(), pgPort, apiPort });
  const rev = await revision(), grafana = `http://127.0.0.1:${grafanaPort}`;
  const env = { ...dockerEnv, RUSH_REVISION: rev, RUSH_PG_PORT: String(pgPort), RUSH_API_PORT: String(apiPort), RUSH_GRAFANA_PORT: String(grafanaPort) };
  const docker = async (...a) => (await run("docker", a, { env, capture: true })).stdout.trim();
  const compose = (...a) => docker("compose", "-p", project, "--env-file", ".env.local", "--profile", "observe", ...a);
  const name = (service) => `${project}-${service}-1`;
  const until = async (what, ask, seconds = 30) => {
    let last = "";
    for (const end = Date.now() + seconds * 1000; ; await sleep(150)) {
      const got = await Promise.resolve().then(ask).catch((e) => { last = `, last error: ${e.message} ${e.output ?? ""}`; });
      if (got) return got;
      expect(Date.now() < end, `never happened: ${what}${last}`);
    }
  };
  const ready = () => until("a service that answers", async () => (await get(`${stack.origin}/health/ready`)).status === 200);
  const crowd = async (during) => {
    const ask = await controls(stack.origin), started = await ask("POST", "/local/audience", { preset: "smoke" });
    expect(started.status === 202, JSON.stringify(started));
    const { runId } = await until("a run for the crowd", async () => { const { body } = await ask("GET", "/local/audience"); return body.runId && body; });
    const extra = await during?.(runId);
    const over = await until("the end of the crowd", async () => { const { body } = await ask("GET", "/local/audience"); return ["done", "failed"].includes(body.state) && body; }, 120);
    expect(over.state === "done", JSON.stringify(over).slice(0, 600));
    // Twice: by the API's own checker inside the image, and by the program on this computer.
    // Only the crowd's journal knows who never came, so both compare with it.
    const { trace, report: inside } = (await ask("GET", `/v1/runs/${over.runId}/report`)).body, path = join(stack.dir, `journal-${over.runId}.json`);
    mkdirSync(stack.dir, { recursive: true });
    writeFileSync(path, JSON.stringify(trace));
    const { report: outside } = await checked(stack, path);
    expect(outside.verdict === "ONE_WINNER" && inside.verdict === "ONE_WINNER" && inside.distinctRefs === outside.distinctRefs, JSON.stringify([outside, inside].map((r) => r.checks.filter((c) => !c.ok))));
    return { run: over.runId, verdict: outside.verdict, orders: outside.distinctRefs, ...extra };
  };
  try {
    return await gate("RUSH in containers", join(root, "evidence", "gates", "containers.json"), async (step, facts) => {
      facts.docker = await docker("version", "--format", "engine {{.Server.Version}} on {{.Server.Os}}/{{.Server.Arch}}");
      facts.compose = await docker("compose", "version", "--short");
      await step("build the image and start everything on empty storage", async () => {
        await Promise.all([build(), buildWeb(), compose("down", "-v")]);
        await compose("up", "-d", "--build", "--wait");
        await ready();
        const { body } = await get(`${stack.origin}/health/live`);
        const scripts = (html) => [...new Set(html.match(/_next\/static\/[^"\\]+\.js/g))].sort().join();
        const page = await fetch(stack.origin), mine = scripts(readFileSync(join(root, "web", "out", "index.html"), "utf8"));
        expect(page.status === 200 && mine && scripts(await page.text()) === mine, `the page in the image is not the one just built: ${page.status}`);
        expect(body.revision === rev, `the image holds ${body.revision}, this checkout is ${rev}`);
        return { revision: body.revision, running: (await compose("ps", "--format", "{{.Service}}")).split("\n").sort() };
      });
      await step("only three ports are published, all on this computer, and the fault controls are not among them", async () => {
        const published = (await docker("ps", "--filter", `label=com.docker.compose.project=${project}`, "--format", "{{.Names}} {{.Ports}}")).split("\n").filter((l) => /->/.test(l)).map((l) => l.replace(`${project}-`, "").replace("-1 ", " ")).sort();
        expect(published.length === 3 && published.every((l) => (l.match(/\S+->/g) ?? []).every((p) => p.startsWith("127.0.0.1:"))), published.join("; "));
        const mounts = await docker("inspect", ...["api", "worker", "provider"].map(name), "--format", "{{.Config.User}} {{range .Mounts}}{{.Destination}} {{.RW}}{{end}}");
        expect(!/docker\.sock/.test(mounts) && !/true/.test(mounts) && mounts.split("\n").every((l) => l.startsWith("65532")), mounts);
        expect(!containers().dockerSocket, "the Docker socket is mounted");
        return published.map((l) => l.split(" ")[0]);
      });
      await step("five faults from the page, and the sixth says why it cannot run here", async () => {
        const ask = await controls(stack.origin), { missing } = (await ask("GET", "/local/drills")).body, seen = {};
        expect(Object.keys(missing).join() === "worker-restart", JSON.stringify(missing));
        for (const { name: d } of drills.filter((x) => !missing[x.name])) {
          const report = await drill(stack.origin, d);
          expect(report.report.verdict === "ONE_WINNER", `${d}: ${JSON.stringify(report.report)}`);
          seen[d] = report.report.verdict;
        }
        return { ...seen, missing };
      });
      await step("a crowd of 200, checked from outside and from inside the image", () => crowd());
      await step("the worker's container is killed in the middle of a crowd, and the next one finishes what it had begun", async () => {
        const url = stack.toolEnv().RUSH_VERIFY_DATABASE_URL, begun = [];
        const open = (runId, more = "") => query(url, `SELECT string_agg(j.operation_key, ',') FROM jobs j WHERE run_id = '${runId}' AND state = 'OPEN' AND EXISTS (SELECT FROM job_attempts a WHERE a.run_id = j.run_id AND a.operation_key = j.operation_key${more})`);
        let kills = 0;
        const sale = await crowd(async (runId) => {
          // The payment may be over before Docker has passed the signal on, so it can take a few.
          while (!begun.length) {
            expect(kills < 8, "the worker was never killed with a payment in its hands");
            await until("a payment in the worker's hands", () => open(runId, " AND a.lease_expires_at > clock_timestamp()"));
            await docker("kill", "--signal", "KILL", name("worker"));
            kills++;
            const exit = await docker("inspect", name("worker"), "--format", "{{.State.ExitCode}}");
            expect(exit === "137", `the worker left with ${exit}`);
            begun.push(...(await open(runId)).split(",").filter(Boolean));
            await docker("start", name("worker"));
          }
        });
        // Every payment has exactly one final answer, whatever became of it.
        const keys = begun.map((k) => `'${k}'`).join();
        const finished = JSON.parse(await query(url, `SELECT coalesce(json_agg(json_build_object('kind', j.kind, 'state', j.state, 'by', a.source, 'attempts', j.attempts)), '[]') FROM jobs j JOIN payment_answers a USING (run_id, operation_key) WHERE run_id = '${sale.run}' AND operation_key IN (${keys}) AND a.status <> 'pending'`));
        expect(finished.length === begun.length && finished.every((f) => f.state === "DONE"), JSON.stringify([begun, finished]));
        return { ...sale, kills, exitCode: 137, begunByTheKilledWorker: finished };
      });

      const kept = await (async () => { const b = await buyers(stack.origin); const { checkoutId } = await b.buy(0, "kept"); await b.settled(checkoutId); await b.hold(1, "rival-hold"); return { b, order: (await b.order(0)).body }; })();
      const same = async () => { await ready(); const now = (await kept.b.order(0)).body; expect(now.orderId === kept.order.orderId && now.seatId === kept.order.seatId, JSON.stringify([kept.order, now])); };
      await step("the API restarts, and whoever shares its network comes back with it", async () => {
        await compose("restart", "api");
        await same();
        const b = await buyers(stack.origin), { checkoutId } = await b.buy(0, "again");
        expect((await b.settled(checkoutId)).settlement === "captured", "no payment went through after the restart");
      });
      await step("PostgreSQL restarts: the service says so, recovers by itself, and the order is still there", async () => {
        await compose("stop", "postgres");
        const during = await until("a service that is not ready", async () => (await get(`${stack.origin}/health/ready`)).status === 503 && (await get(`${stack.origin}/health/live`)).status);
        await compose("start", "postgres");
        await same();
        return { liveWithoutDatabase: during };
      });
      await step("everything is removed except the storage, started again, and the order is still there", async () => {
        await compose("down");
        await compose("up", "-d", "--wait");
        await same();
        return { order: kept.order.orderId, report: (await verified(stack, kept.b.run)).verdict };
      });
      await step("the real Prometheus reads three programs, and every panel of the real Grafana answers", async () => {
        const seen = { grafana, prometheus: `${grafana}/api/datasources/proxy/uid/rush-prometheus` };
        await until("Grafana", async () => (await get(`${grafana}/api/health`)).status === 200, 60);
        // A rate needs a number from before. Prometheus reads every five seconds, and a small
        // crowd is over in seven: one that starts before the first reading leaves the charts empty.
        await until("a first reading of all three programs", async () => { const t = (await get(`${seen.prometheus}/api/v1/targets`)).body.data?.activeTargets ?? []; return t.length === 3 && t.every((x) => x.health === "up"); });
        const during = crowd();
        let x;
        const a = await until("three programs and numbers", async () => { x = await askObservers(seen); return x.targets.length === 3 && x.targets.every((t) => t.health === "up") && x.panels.filter((p) => p.series).length > 15 && x; }, 60)
          .catch((e) => { throw new Error(`${e.message}. Seen last: ${JSON.stringify([x?.targets, x?.panels.map((p) => `${p.panel} ${p.query}: ${p.error ?? p.series}`)])}`); });
        await during;
        expect(a.panels.every((p) => !p.error) && !a.mayChange && Object.values(a.alerts).every((s) => !s.startsWith("broken")), JSON.stringify([a.panels.filter((p) => p.error), a.alerts]));
        return { targets: a.targets.map((t) => t.program).sort(), queries: a.panels.length, withNumbers: a.panels.filter((p) => p.series).length, alerts: a.alerts };
      });
      await step("both are killed in the middle of a crowd, and it sells on", () => crowd(async () => { await docker("kill", name("prometheus"), name("grafana")); }));
      await step("browser: the page out of the container, live", () => livePage(stack.origin, "crowd.live"));
    });
  } finally {
    await compose("logs", "--no-color").then((t) => writeFileSync(join(root, ".data", "logs", "containers.log"), t)).catch(() => {});
    rmSync(stack.dir, { recursive: true, force: true });
    await compose("down", "-v").catch((e) => console.error(`could not remove the check's containers: ${e.message}`));
  }
}
