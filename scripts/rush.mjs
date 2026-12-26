#!/usr/bin/env node
// Portable entry point. `make <target>` and `rush <target>` both land here.
import { existsSync, readdirSync, readFileSync, statfsSync, writeFileSync } from "node:fs";
import { isAbsolute, join, relative } from "node:path";
import { Instance, localSecrets } from "./instance.mjs";
import { integration } from "./integration.mjs";
import { mutate } from "./mutate.mjs";
import { replay } from "./replay.mjs";
import { buildWeb, e2e, prepareWeb } from "./web.mjs";
import { recordBaseline, recordProtected } from "./record.mjs";
import { k6Exe } from "./load.mjs";
import { observeHere, startObservers, stopObservers } from "./observe.mjs";
import { bin, build, dockerEnv, gccDir, goEnv, goExe, machine, pgExe, portFree, redisExe, revision, root, sleep, run, windows } from "./lib.mjs";

const [command = "help", ...args] = process.argv.slice(2);
const docker = args.includes("--docker");
const observe = args.includes("--observe");
const compose = async (...a) => run("docker", ["compose", "--env-file", ".env.local", ...a], { env: { ...dockerEnv, RUSH_REVISION: await revision() } });

async function version(cmd, a, env) {
  try { return (await run(cmd, a, { capture: true, env })).stdout.trim().split("\n")[0]; } catch { return null; }
}

/** Containers that run are not yet a service that answers. */
async function answering() {
  const url = `http://127.0.0.1:${process.env.RUSH_API_PORT ?? 8090}/health/ready`;
  for (let i = 0; i < 100; i++, await sleep(200)) if ((await fetch(url).catch(() => null))?.ok) return;
  throw new Error(`the containers run, but ${url} is not ready. Look with: docker compose logs api`);
}

const commands = {
  async doctor() {
    const [go, pg, gcc, dockerVersion] = await Promise.all([
      version(goExe, ["version"]), version(pgExe("postgres"), ["--version"]),
      version(join(gccDir, "gcc"), ["--version"]).then((v) => v ?? version("gcc", ["--version"])),
      version("docker", ["compose", "version"], dockerEnv),
    ]);
    const dev = Instance.dev();
    // Ask who is there before probing: the probe briefly listens on the port itself.
    const [pgUp, live] = await Promise.all([dev.postgresRunning().catch(() => false), dev.apiLive()]);
    const [paying, working, ending] = await Promise.all(["provider", "worker", "harness"].map((p) => dev.live(p)));
    const [pgFree, apiFree, providerFree, workerFree, harnessFree] = await Promise.all([dev.pgPort, dev.apiPort, dev.providerPort, dev.workerPort, dev.harnessPort].map(portFree));
    const disk = statfsSync(root);
    const freeGiB = (disk.bavail * disk.bsize) / 2 ** 30;
    const m = machine();
    const native = go && pg;
    const rows = [
      [Number(process.versions.node.split(".")[0]) >= 22, "Node", `${process.version}, needs 22 or newer`],
      [!!native || !!dockerVersion, "Runtime", native ? "native Go and PostgreSQL" : dockerVersion ? "Docker Compose only" : "none, run: node scripts/bootstrap.mjs"],
      [go ? true : null, "Go", go ?? "not found"],
      [pg ? true : null, "PostgreSQL", pg ?? "not found"],
      [gcc ? true : null, "GCC", gcc ?? "not found, race detector unavailable"],
      [dockerVersion ? true : null, "Docker", dockerVersion ?? "not found, optional"],
      [pgFree || pgUp, `Port ${dev.pgPort}`, pgUp ? "used by this project's PostgreSQL" : pgFree ? "free" : "taken by another program, set RUSH_PG_PORT"],
      [apiFree || live?.instance === "dev", `Port ${dev.apiPort}`, live ? `used by RUSH instance ${live.instance}` : apiFree ? "free" : "taken by another program, set RUSH_API_PORT"],
      [providerFree || paying?.instance === "dev", `Port ${dev.providerPort}`, paying ? `used by RUSH provider ${paying.instance}` : providerFree ? "free" : "taken by another program, set RUSH_PROVIDER_PORT"],
      [workerFree || working?.instance === "dev", `Port ${dev.workerPort}`, working ? `used by RUSH worker ${working.instance}` : workerFree ? "free" : "taken by another program, set RUSH_WORKER_PORT"],
      [harnessFree || ending?.instance === "dev", `Port ${dev.harnessPort}`, ending ? `used by RUSH harness ${ending.instance}` : harnessFree ? "free" : "taken by another program, set RUSH_HARNESS_PORT"],
      [redisExe ? true : null, "Redis", redisExe ? (await dev.cacheRunning()) ? "here and running, optional" : "here, optional" : "not found, optional. Positions in the line then come from PostgreSQL"],
      [observeHere() ? true : null, "Dashboards", observeHere() ? "Prometheus and Grafana are here, optional" : "Prometheus and Grafana not found, optional"],
      [k6Exe ? true : null, "k6", k6Exe ? "here, optional" : "not found, optional. Only rush bench needs it"],
      [freeGiB > 5, "Disk", `${freeGiB.toFixed(1)} GiB free, needs about 3`],
      [m.memoryGiB >= 4, "Machine", `${m.logicalCpus} logical CPUs, ${m.memoryGiB} GiB memory`],
    ];
    for (const [ok, name, detail] of rows) console.log(`${ok === null ? "note" : ok ? "ok  " : "FAIL"}  ${name.padEnd(12)} ${detail}`);
    return rows.every(([ok]) => ok !== false);
  },

  bootstrap: () => import("./bootstrap.mjs"),

  async up() {
    if (observe && !docker && !observeHere()) throw new Error("Prometheus and Grafana are not here. Fetch them (600 MB) with: rush bootstrap --observe, or use --docker. The page has its own view of the service at #watch.");
    let grafana = `http://127.0.0.1:${process.env.RUSH_GRAFANA_PORT ?? 3000}`;
    if (docker) {
      localSecrets();
      if (!existsSync(join(root, "web", "out", "index.html"))) await buildWeb(); // it goes into the image
      await compose(...(observe ? ["--profile", "observe"] : []), "up", "-d", "--build", "--wait");
      await answering();
    } else {
      const dev = Instance.dev();
      const [rev, pg] = await Promise.all([build(), dev.startPostgres()]);
      console.log(`built ${rev}\npostgres ${pg}`);
      const { applied } = await dev.migrate();
      console.log(`migrations applied: ${applied.length ? applied.join(", ") : "none pending"}`);
      for (const [program, state] of Object.entries(await dev.startAll())) console.log(`${program} ${state}`);
      if (observe) ({ grafana } = await startObservers(dev));
    }
    console.log(`\nRUSH is running at http://127.0.0.1:${process.env.RUSH_API_PORT ?? 8090}${observe ? `\nDashboards at ${grafana}` : ""}\nStop it with: rush down${docker ? " --docker" : ""}`);
  },

  /** The page needs its own packages once. Later builds work offline. */
  web: () => buildWeb(),

  /** Everything a visitor needs: page, database, service and the separate experiment. */
  async demo() {
    await Promise.all([buildWeb(), docker ? null : Instance.dev().startPostgres()]);
    await commands.up();
    if (!docker) await run(bin("baseline"), ["setup"], { env: Instance.dev().toolEnv() });
  },

  async replay() {
    const value = (name, otherwise) => (args.includes(name) ? args[args.indexOf(name) + 1] : otherwise), port = Number(value("--port", 8099));
    if (!existsSync(join(root, "web", "out", "index.html"))) await buildWeb();
    await replay(port);
    console.log(`Recorded replay at http://127.0.0.1:${port}, no service or database behind it. Ctrl+C stops it.`);
    await new Promise(() => {});
  },

  /** The recorded page for somebody else to host. It lands in dist, and nothing is sent anywhere. */
  async site() {
    const { basePath, packSite } = await import("./site.mjs"), { tell } = await import("./release.mjs");
    const base = basePath(args.includes("--base") ? args[args.indexOf("--base") + 1] : undefined), { rules } = await packSite({ base });
    console.log(`${tell(rules)}\n\ndist/site is the page, built to live below ${base || "/"}. Look at it: node dist/serve.mjs${base ? ` --base ${base}` : ""}`);
    return rules.every((r) => r.ok);
  },

  /** What is in dist, the documents, the workflows and the reports. Everything that has to be true before anybody publishes. */
  async "release-check"() {
    const { claimsCheck } = await import("./claims.mjs"), { candidateCheck, candidateDir } = await import("./candidate.mjs");
    const { documentsCheck, gatesCheck, releaseCheck, tell, workflowsCheck } = await import("./release.mjs"), { basePath, dist } = await import("./site.mjs");
    if (!existsSync(join(dist, "site", "index.html"))) throw new Error("there is no finished page yet. Make it with: rush site");
    await build();
    const rules = [...(await releaseCheck(join(dist, "site"), { base: basePath(args.includes("--base") ? args[args.indexOf("--base") + 1] : undefined) })), documentsCheck(), claimsCheck(), workflowsCheck(), await gatesCheck(), ...(existsSync(join(candidateDir, "SHA256SUMS")) ? [candidateCheck()] : [])];
    console.log(tell(rules));
    return rules.every((r) => r.ok);
  },

  /** One folder with the source, the finished page and a digest of every file. It stays on this computer. */
  async candidate() {
    const { candidatePath, makeCandidate } = await import("./candidate.mjs"), { tell } = await import("./release.mjs");
    const { files, rules } = await makeCandidate();
    console.log(`${tell(rules)}\n\n${candidatePath} has ${files} files. START.txt in it says how to begin. Nothing was published.`);
    return rules.every((r) => r.ok);
  },

  /** The two moving pictures of the README, filmed from the real page. */
  async film() {
    const { film } = await import("./film.mjs");
    for (const f of await film(args.length ? args : undefined)) console.log(`docs/images/film-${f.name}.png  ${f.size}, ${f.seconds} s, ${f.kB} kB`);
  },

  /** Every fault of the plan, or the ones named. */
  faults: () => { if (!args.length) args.push("all"); return commands.scenario(); },

  /** The parts of the workflow on GitHub, one by one or all of them. */
  ci: async () => (await import("./ci.mjs")).ci(args),

  /** Drives a real browser through the live page, then the static replay with the API stopped. */
  e2e: async () => void (await e2e()),

  async down() {
    if (docker) return void (await compose("--profile", "observe", "down")); // named volume is kept
    const dev = Instance.dev();
    for (const [program, state] of Object.entries(await stopObservers(dev))) if (state !== "not running") console.log(`${program} ${state}`);
    for (const [program, state] of Object.entries(await dev.stopAll())) console.log(`${program} ${state}`);
    console.log(`postgres ${await dev.stopPostgres()}`);
  },

  /** Only the provider, for trying its API by hand. */
  async provider() {
    const dev = Instance.dev();
    await Promise.all([build(), dev.startPostgres()]);
    await dev.migrate();
    console.log(`payment provider ${await dev.start("provider")} at ${dev.providerOrigin}\nStop it with: rush down`);
  },

  smoke: async () => (await import("./gates/p00.mjs")).default(),

  async gate() {
    if (!/^(p(0[0-9]|1[0-9])|containers)$/.test(args[0] ?? "")) throw new Error("name a phase, for example: rush gate p01");
    return (await import(`./gates/${args[0]}.mjs`)).default();
  },

  async test() {
    await prepareWeb(); // a fresh checkout has no packages yet
    await run(goExe, ["vet", "./..."], { env: goEnv() });
    await run(goExe, ["test", "-short", "./..."], { env: goEnv() });
    await run(process.execPath, [join(root, "web", "node_modules", "vitest", "vitest.mjs"), "run"], { cwd: join(root, "web") });
  },

  /** Runs both strategies and fails unless they differ in the expected way. */
  async duel() {
    const dev = Instance.dev();
    await Promise.all([build(), dev.startPostgres()]);
    await dev.migrate();
    await run(bin("baseline"), ["setup"], { env: dev.toolEnv() });
    await dev.startAll();
    const dir = join(dev.dir, "duel");
    const unsafe = await recordBaseline(dev, join(dir, "baseline"));
    const safe = await recordProtected(dev, join(dir, "protected"));
    for (const arm of ["baseline", "protected"]) console.log(readFileSync(join(dir, arm, "explanation.txt"), "utf8"));
    console.log(`Without protection: ${unsafe.orders.length} orders for one seat. The seat count said: ${unsafe.seatCountAlone}.`);
    console.log(`With protection:    ${safe.orders.length} order for one seat, paid ${safe.captures === 1 ? "once" : `${safe.captures} times`}. The other buyer was told it is taken.`);
  },

  /** Opens the doors of a small sale to more people than there are seats. */
  async line() {
    const dev = Instance.dev();
    await Promise.all([build(), dev.startPostgres()]);
    await dev.migrate();
    await dev.startAll();
    const { recordRoom } = await import("./record.mjs");
    const { line } = await recordRoom(dev, join(dev.dir, "line"));
    console.log(`${readFileSync(join(dev.dir, "line", "explanation.txt"), "utf8")}\nChecked separately: ${line}`);
  },

  /** A crowd with mixed behavior, checked buyer by buyer. smoke, soak, show or release. */
  async audience() {
    const { audience, explainChecks } = await import("./audience.mjs");
    const value = (name) => (args.includes(name) ? [name.slice(1), args[args.indexOf(name) + 1]] : []);
    const flags = [...value("--rounds"), ...value("--budget")];
    const preset = args.find((a) => !a.startsWith("--") && !flags.includes(a)) ?? "smoke";
    if (!["smoke", "soak", "show", "release"].includes(preset)) throw new Error("name a crowd: smoke, soak, show or release");
    const dev = Instance.dev();
    await Promise.all([build(), dev.startPostgres()]);
    await dev.migrate();
    await dev.startAll();
    console.log(`Sending ${preset}. Ctrl+C ends it.`);
    const { dir, text, runs } = await audience(dev, preset, { heavy: args.includes("--heavy"), flags });
    console.log(`\n${text}`);
    for (const { journal, report } of runs) console.log(`${journal.runId}, checked separately: ${explainChecks(report)}`);
    console.log(`Every buyer is in ${dir}`);
    return runs.every((r) => r.verified === 0);
  },

  /** Measures on throwaway stacks. `make bench PROFILE=release SEED=42 CONFIRM_HEAVY=1` lands here too. */
  async bench() {
    const { bench, brief, plans, published, scratch, where } = await import("./bench.mjs"), given = (name) => args.find((a) => a.startsWith(`${name}=`))?.slice(name.length + 1);
    const at = args.indexOf("--repeat"), name = given("PROFILE") ?? args.find((a, i) => !/^--|=/.test(a) && (at < 0 || i !== at + 1)) ?? "smoke";
    if (name === "report") {
      const r = (await import("./benchreport.mjs")).report({ check: args.includes("--check") });
      console.log(`docs/BENCHMARKS.md. Attempted: ${r.tried?.requested.buyers ?? "nothing"} buyers. Verified clean: ${r.clean?.requested.buyers ?? "nothing"}.`);
      for (const p of r.judged) console.log(`${p.right ? "right" : "WRONG"}  ${p.text}: measured ${(100 * (p.change - 1)).toFixed(0)}%`);
      return true;
    }
    if ((given("SEED") ?? "42") !== "42") throw new Error("the crowds are frozen files made with seed 42, so that runs can be compared. Another seed would be other people");
    const heavy = args.includes("--heavy") || given("CONFIRM_HEAVY") === "1", into = plans[name]?.heavy ? published : scratch;
    if (plans[name]) console.log(`${name}: ${plans[name].about}. Ctrl+C ends it.`);
    const runs = await bench(name, { heavy, into, repeat: at < 0 ? 3 : Number(args[at + 1]), say: (r) => console.log(`${brief(r)}\n        ${where(r, into)}`) });
    if (into === published) console.log("Now: rush bench report");
    return runs.every((r) => !r.failed && (r.clean || r.scenario.kind === "endpoint" && !r.parts)); // an endpoint may meet its limit, that is the question
  },

  /** One experiment from the page, told in the terminal. */
  async drill() {
    const { drill, drills } = await import("./client.mjs");
    const { explainDrill } = await import("./record.mjs");
    const names = drills.map((d) => d.name);
    if (!names.includes(args[0])) throw new Error(`name an experiment: ${names.join(", ")}`);
    const dev = Instance.dev();
    if (!(await dev.live("api"))) throw new Error("RUSH is not running, start it with: rush up");
    const { trace, report } = await drill(dev.origin, args[0], { say: (s) => s.doing && console.log(`  ${s.doing}`) });
    console.log(`\n${explainDrill(trace)}\nChecked separately: ${report.verdict}. Run ${trace.runId}`);
    return trace.promises.every((p) => p.ok) && report.verdict === "ONE_WINNER";
  },

  /** One fault from the matrix, or all of them, on throwaway storage. */
  async scenario() {
    const { matrix, matrixDir, play, scenarios } = await import("./scenarios.mjs");
    if (args.includes("--list")) return void Object.entries(scenarios).forEach(([id, s]) => console.log(`${id}  ${s.name}\n     ${s.trigger}. ${s.pass}.`));
    const ids = args.filter((a) => !a.startsWith("--")).map((a) => a.toUpperCase());
    if (!ids.length) throw new Error("name a scenario, for example: rush scenario F10. `rush scenario all` runs every one, --list names them");
    const every = ids[0] === "ALL", dir = every ? matrixDir : join(root, ".data", "scenarios"); // the evidence is only replaced as a whole
    const results = await play(every ? Object.keys(scenarios) : ids, { dir });
    for (const r of results) {
      console.log(`${r.passed ? "pass" : "FAIL"}  ${r.id}  ${r.name}\n      ${r.passed ? r.passCondition : r.problems.join("\n      ")}`);
      if (!every) console.log(`      ${relative(root, join(dir, `${r.id}.json`))}`);
    }
    if (every) writeFileSync(join(dir, "matrix.json"), JSON.stringify(matrix(results), null, 1) + "\n");
    return results.every((r) => r.passed);
  },

  async verify() {
    const dev = Instance.dev(), deep = args.find((a) => ["every", "keep", "complete"].includes(a));
    if (deep) {
      const rest = args.filter((a) => a !== deep).map((a) => a.replace("RUN=", "")), crowds = join(dev.dir, "audience");
      if (deep === "every" && existsSync(crowds)) rest.unshift("-journals", crowds);
      process.exitCode = (await run(bin("verify"), [deep, ...rest], { env: dev.toolEnv(), allow: [0, 1, 2] })).code;
      return;
    }
    const id = args.find((a) => /^(RUN=)?run_[a-z0-9]{16}$/.test(a))?.replace("RUN=", "");
    if (!id) throw new Error("name a run, for example: rush verify run_abc...");
    const { code } = await run(bin("verify"), [args.includes("stream") ? "stream" : "run", id], { env: Instance.dev().toolEnv(), allow: [0, 1, 2] });
    process.exitCode = code;
  },

  /** Writes a finished run as files that need no service, or checks such files. */
  async export() {
    if (args[0] === "check") {
      await build();
      const dirs = args.slice(1).map((d) => (isAbsolute(d) ? d : join(root, d)));
      if (!dirs.length) throw new Error("name a recording, for example: rush export check evidence/recordings/audience-smoke");
      process.exitCode = (await run(bin("export"), ["check", ...dirs], { allow: [0, 2] })).code;
      return;
    }
    const id = args.find((a) => /^(RUN=)?run_[a-z0-9]{16}$/.test(a))?.replace("RUN=", "");
    if (!id) throw new Error("name a run, for example: rush export run_abc...");
    const dev = Instance.dev(), dir = join(dev.dir, "exports", id);
    await Promise.all([build(), dev.startPostgres()]);
    // The buyers of a crowd sent from the terminal left their account in a file.
    const kept = join(dev.dir, "audience"), journals = existsSync(kept) ? readdirSync(kept, { recursive: true }).filter((f) => /journal(-\d+)?\.json$/.test(f)).map((f) => join(kept, f)) : [];
    const journal = journals.find((f) => JSON.parse(readFileSync(f, "utf8")).runId === id);
    const expected = args.includes("--expect") ? args[args.indexOf("--expect") + 1] : "ONE_WINNER";
    const { code } = await run(bin("export"), ["run", id, "-out", dir, "-expect", expected, ...(journal ? ["-journal", journal] : [])], { env: dev.toolEnv(), allow: [0, 2] });
    if (code === 0) console.log(`\nThe recording is in ${dir}\nCheck it without a database: rush export check ${relative(root, dir)}`);
    process.exitCode = code;
  },

  /** Gives payments that ran out of attempts a new budget. Their keys stay the same. */
  async reconcile() {
    const id = args.find((a) => /^run_[a-z0-9]{16}$/.test(a));
    if (!id) throw new Error("name a run, for example: rush reconcile run_abc...");
    await run(bin("worker"), ["-reconcile", id], { env: Instance.dev().workerEnv() });
  },

  /** Kills a real worker on a throwaway stack and shows how the sale was finished. */
  async recover() {
    const { buildCrashWorker } = await import("./lib.mjs");
    const { explain, killAt, recording, shortSettings, startFor } = await import("./recovery.mjs");
    const stack = await Instance.disposable("recover", shortSettings);
    try {
      await Promise.all([build().then(buildCrashWorker), stack.initPostgres()]);
      await startFor(stack, { callbacks: false });
      const found = await killAt(stack, "answered");
      console.log(`\n${explain(recording({ answered: found }, {}).cases[0])}`);
      console.log("\nThe lease is 3 seconds here to save waiting. Normally it is 15.");
    } finally { await stack.destroy(); }
  },

  async corrupt() {
    const { corrupt } = await import("./corrupt.mjs");
    const { control, results } = await corrupt();
    console.log(`undamaged: ${control.length} checks, all clean`);
    for (const r of results) console.log(`${r.noticed ? "noticed" : "MISSED "}  ${r.category.padEnd(18)} ${r.damage}\n         exit ${r.exitCode}, ${r.reason}`);
    return results.every((r) => r.noticed);
  },

  integration: () => integration({ race: !args.includes("--no-race"), verbose: args.includes("-v") }),

  async mutate() {
    const results = await mutate(args[0]); // a phase such as p07, or everything
    for (const r of results) console.log(`${r.caught ? "caught" : "MISSED"}  ${String(r.seconds).padStart(5)} s  ${r.sabotage}\n        ${r.reason}`);
    return results.every((r) => r.caught);
  },

  help() {
    console.log(`rush <command>\n
  bootstrap        fetch the pinned portable toolchain into .tools (Windows x64), Redis included
                   with --observe also Prometheus and Grafana, another 600 MB
                   with --bench also k6, for rush bench
  doctor           check tools, ports, disk and project state
  demo [--docker]  build the page, start everything and print the address
  replay           serve only the recorded page, with no service behind it. --port N, 8099 unless said
  site             pack that page into dist for another host, below --base /rush unless said, and check it
  release-check    check dist, documents, workflows and gate reports. Refuses anything invented, missing or private
  film             film the page while it plays its recordings, for the README
  candidate        put source, page and digests into one folder. Nothing is published
  ci [part]        what the workflow runs: go, web, database, smoke, site, evidence
  up [--docker]    build, start PostgreSQL and Redis if it is there, migrate, then start API, worker, provider and harness
                   with --observe also Prometheus and Grafana, which nothing else needs
  provider         start the synthetic payment provider on its own
  down [--docker]  stop this stack and keep its data
  smoke            run the foundation gate on a disposable stack
  e2e              drive a real browser through the live and recorded pages
  gate <phase>     run one phase gate and record it, for example: gate p01
  gate containers  run the whole stack in Docker, end parts of it, and check every sale
  duel             race both strategies and assert the difference
  line             send a dozen people through the waiting room and draw what happened
  audience [crowd] send smoke (200 buyers), soak (add --rounds 20 --budget 5m), show or release (both need --heavy)
  bench [what]     measure on throwaway stacks: smoke, or with --heavy endpoints, ladder, compare or release (10,000 buyers).
                   --repeat N, 3 unless said. bench report writes docs/BENCHMARKS.md from all kept runs
  drill <name>     rivals, double-click, late-approval, lost-reply, worker-restart or spectator, on the running stack
  verify <run>     read-only check of one protected run and its payments
  verify <run> stream   compare what spectators were shown with what was booked
  verify complete <run>   all eight invariants, replayed change by change. -before FILE compares with an earlier state
  verify keep <run>       print what a run has now, for -before
  verify every [N]        the newest N runs, each on its own, with whatever is not clean by name
  faults           all 24 of the faults below. The same as scenario all
  scenario <F01..F24>     cause one fault on throwaway storage and check it. all runs every one, --list names them
  corrupt          damage a copy of real evidence in every way that matters, and require the checkers to notice
  export <run>     write a finished run as a recording, or refuse it. A stopped crowd needs --expect INCOMPLETE
  export check <folder>   check a recording without any database
  reconcile <run>  try this run's unresolved payments again
  recover          kill a real payment worker on a throwaway stack and watch the sale recover
  mutate [words]   break the code on purpose and require the tests to notice. All of it, a phase, or what has these words in its name
  integration      Go tests against real PostgreSQL, with the race detector
  test             fast checks that need no services`);
  },
};

if (!Object.hasOwn(commands, command)) {
  console.error(`unknown command: ${command}`);
  commands.help();
  process.exit(2);
}
try {
  const ok = await commands[command]();
  if (ok === false) process.exitCode = 1;
} catch (error) {
  console.error(`${command} failed: ${error.message}`);
  if (error.output) console.error(error.output);
  process.exitCode = 1;
}
