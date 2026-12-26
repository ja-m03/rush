// One isolated RUSH stack: a PostgreSQL cluster, its credentials, the API, the
// payment worker and the synthetic payment provider.
import { spawn } from "node:child_process";
import { existsSync, mkdirSync, openSync, readFileSync, rmSync, unlinkSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { bin, freePort, get, pgExe, redis, redisExe, root, run, secret, sleep } from "./lib.mjs";

const secretKeys = ["RUSH_ADMIN_PASSWORD", "RUSH_OWNER_PASSWORD", "RUSH_APP_PASSWORD", "RUSH_VERIFY_PASSWORD",
  "RUSH_PROVIDER_PASSWORD", "RUSH_BASELINE_PASSWORD", "RUSH_CALLBACK_SECRET", "RUSH_REDIS_PASSWORD", "RUSH_HARNESS_SECRET"];

/** Every program that keeps running. The harness may end a worker, for one experiment on the page. */
export const programs = ["provider", "worker", "harness", "api"];

/** Credentials are generated once per checkout and never leave the ignored file. */
export function localSecrets() {
  const file = join(root, ".env.local");
  const values = {};
  if (existsSync(file))
    for (const line of readFileSync(file, "utf8").split(/\r?\n/)) {
      const m = /^([A-Z_]+)=(.*)$/.exec(line);
      if (m) values[m[1]] = m[2];
    }
  const missing = secretKeys.filter((k) => !values[k]);
  for (const k of missing) values[k] = secret();
  if (missing.length)
    writeFileSync(file, "# Generated for this checkout. Local synthetic credentials, never commit.\n" +
      secretKeys.map((k) => `${k}=${values[k]}\n`).join(""), { mode: 0o600 });
  return values;
}

export class Instance {
  constructor({ name, dir, pgPort, apiPort, providerPort, workerPort, sparePort, harnessPort, redisPort, cache = false, secrets, maxConnections = 100, workerSettings = {}, postgresSettings = {}, binaries = {} }) {
    Object.assign(this, { name, dir, pgPort, apiPort, providerPort, workerPort, sparePort, harnessPort, redisPort, cache, secrets, maxConnections, workerSettings, postgresSettings, binaries });
    this.data = join(dir, "pgdata");
    this.logs = join(dir, "logs");
    this.origin = `http://127.0.0.1:${apiPort}`;
    this.providerOrigin = `http://127.0.0.1:${providerPort}`;
    this.workerOrigin = `http://127.0.0.1:${workerPort}`;
    this.harnessOrigin = `http://127.0.0.1:${harnessPort}`;
  }

  static dev() {
    return new Instance({
      name: "dev", dir: join(root, ".data", "dev"), secrets: localSecrets(),
      pgPort: Number(process.env.RUSH_PG_PORT ?? 55432), apiPort: Number(process.env.RUSH_API_PORT ?? 8090),
      providerPort: Number(process.env.RUSH_PROVIDER_PORT ?? 8092), workerPort: Number(process.env.RUSH_WORKER_PORT ?? 8094), harnessPort: Number(process.env.RUSH_HARNESS_PORT ?? 8096),
      redisPort: Number(process.env.RUSH_REDIS_PORT ?? 56379), cache: Boolean(redisExe),
    });
  }

  static test() {
    return new Instance({
      name: "test", dir: join(root, ".data", "test"), secrets: localSecrets(), pgPort: 55433, apiPort: 8091, providerPort: 8093, workerPort: 8095, harnessPort: 8097, redisPort: 56380, cache: Boolean(redisExe),
      maxConnections: 300, // test packages run side by side, each with its own pools
    });
  }

  /** Without a cache unless asked: everything must work without Redis. `binaries`
   *  names another build of a program, for comparing two versions. */
  static async disposable(label, workerSettings, { cache = false, postgresSettings, binaries } = {}) {
    const name = `${label}-${secret().slice(0, 8)}`;
    return new Instance({
      name, dir: join(root, ".data", "disposable", name), pgPort: await freePort(), apiPort: await freePort(), providerPort: await freePort(), workerPort: await freePort(), sparePort: await freePort(), harnessPort: await freePort(), redisPort: await freePort(), cache, workerSettings, postgresSettings, binaries,
      secrets: Object.fromEntries(secretKeys.map((k) => [k, secret()])),
    });
  }

  get disposable() { return this.dir.startsWith(join(root, ".data", "disposable")); }

  url(user, key, database) {
    return `postgres://${user}:${this.secrets[key]}@127.0.0.1:${this.pgPort}/${database}?sslmode=disable`;
  }

  get redisUrl() { return `redis://:${this.secrets.RUSH_REDIS_PASSWORD}@127.0.0.1:${this.redisPort}/0`; }

  /** Privileged settings, for provisioning, tests and the separate experiment. */
  toolEnv() {
    return {
      ...this.secrets,
      RUSH_ADMIN_DATABASE_URL: this.url("postgres", "RUSH_ADMIN_PASSWORD", "postgres"),
      RUSH_OWNER_DATABASE_URL: this.url("rush_owner", "RUSH_OWNER_PASSWORD", "rush"),
      RUSH_VERIFY_DATABASE_URL: this.url("rush_verify", "RUSH_VERIFY_PASSWORD", "rush"),
      RUSH_PROVIDER_OWNER_DATABASE_URL: this.url("rush_owner", "RUSH_OWNER_PASSWORD", "rush_provider"),
      RUSH_PROVIDER_VERIFY_DATABASE_URL: this.url("rush_verify", "RUSH_VERIFY_PASSWORD", "rush_provider"),
      RUSH_BASELINE_DATABASE_URL: this.url("rush_baseline", "RUSH_BASELINE_PASSWORD", "rush_baseline"),
      RUSH_BASELINE_VERIFY_DATABASE_URL: this.url("rush_verify", "RUSH_VERIFY_PASSWORD", "rush_baseline"),
    };
  }

  /** All the API gets: its own role, and the read-only verifier for both sides of a payment. */
  apiEnv() {
    return {
      RUSH_DATABASE_URL: this.url("rush_app", "RUSH_APP_PASSWORD", "rush"),
      RUSH_VERIFY_DATABASE_URL: this.url("rush_verify", "RUSH_VERIFY_PASSWORD", "rush"),
      RUSH_PROVIDER_VERIFY_DATABASE_URL: this.url("rush_verify", "RUSH_VERIFY_PASSWORD", "rush_provider"),
      RUSH_API_ADDR: `127.0.0.1:${this.apiPort}`,
      RUSH_PAYMENT_CONTROL_URL: this.providerOrigin, // only the local crowd and experiments use it
      RUSH_HARNESS_URL: this.harnessOrigin,
      RUSH_HARNESS_SECRET: this.secrets.RUSH_HARNESS_SECRET,
      RUSH_WEB_DIR: join(root, "web", "out"),
      ...(this.cache ? { RUSH_REDIS_URL: this.redisUrl } : {}),
    };
  }

  /** The worker books as the API does, and reaches the provider only over HTTP. */
  workerEnv() {
    return {
      RUSH_DATABASE_URL: this.url("rush_app", "RUSH_APP_PASSWORD", "rush"),
      RUSH_WORKER_ADDR: `127.0.0.1:${this.workerPort}`,
      RUSH_PROVIDER_URL: this.providerOrigin,
      RUSH_CALLBACK_SECRET: this.secrets.RUSH_CALLBACK_SECRET,
      ...this.workerSettings,
    };
  }

  /** The harness passes on what its worker needs and uses only the secret itself. */
  harnessEnv() {
    const { RUSH_DATABASE_URL, RUSH_PROVIDER_URL, RUSH_CALLBACK_SECRET } = this.workerEnv();
    return { RUSH_DATABASE_URL, RUSH_PROVIDER_URL, RUSH_CALLBACK_SECRET, RUSH_HARNESS_ADDR: `127.0.0.1:${this.harnessPort}`, RUSH_HARNESS_SECRET: this.secrets.RUSH_HARNESS_SECRET };
  }

  /** The provider gets its own database, an address to report to, and nothing else about bookings. */
  providerEnv() {
    return {
      RUSH_PROVIDER_DATABASE_URL: this.url("rush_provider", "RUSH_PROVIDER_PASSWORD", "rush_provider"),
      RUSH_PROVIDER_ADDR: `127.0.0.1:${this.providerPort}`,
      RUSH_CALLBACK_URL: `${this.workerOrigin}/payments/callbacks`,
      RUSH_CALLBACK_SECRET: this.secrets.RUSH_CALLBACK_SECRET,
    };
  }

  /** Every program that keeps running, and how to reach it. */
  service(program) {
    const [origin, port, env] = {
      api: () => [this.origin, this.apiPort, this.apiEnv()],
      worker: () => [this.workerOrigin, this.workerPort, this.workerEnv()],
      // A second worker beside the first. Only disposable stacks have one.
      spare: () => [`http://127.0.0.1:${this.sparePort}`, this.sparePort, { ...this.workerEnv(), RUSH_WORKER_ADDR: `127.0.0.1:${this.sparePort}` }],
      harness: () => [this.harnessOrigin, this.harnessPort, this.harnessEnv()],
      provider: () => [this.providerOrigin, this.providerPort, this.providerEnv()],
    }[program]();
    return { origin, port, env, pidFile: join(this.dir, `${program}.pid`), stopFile: join(this.dir, `${program}.stop`), log: join(this.logs, `${program}.log`) };
  }

  async postgresRunning() {
    if (!existsSync(join(this.data, "PG_VERSION"))) return false;
    return (await run(pgExe("pg_ctl"), ["status", "-D", this.data], { capture: true, allow: [0, 3, 4] })).code === 0;
  }

  async initPostgres() {
    if (existsSync(join(this.data, "PG_VERSION"))) return "existing cluster kept";
    mkdirSync(this.logs, { recursive: true });
    const pwfile = join(this.dir, "initdb.pw");
    writeFileSync(pwfile, this.secrets.RUSH_ADMIN_PASSWORD, { mode: 0o600 });
    try {
      await run(pgExe("initdb"), ["-D", this.data, "-U", "postgres", "-A", "scram-sha-256", `--pwfile=${pwfile}`,
        "-E", "UTF8", "--locale=C"], { capture: true });
    } finally { unlinkSync(pwfile); }
    return "new cluster";
  }

  /** Durability settings stay at PostgreSQL defaults: fsync and synchronous_commit on. */
  async startPostgres() {
    await this.initPostgres();
    if (await this.postgresRunning()) return "already running";
    // Every test has a database of its own, thousands of files in all. By default
    // 1 GB of changes makes PostgreSQL sync them all, in the middle of the tests,
    // and everything else waits for the disk. Commits are still synced one by one.
    const calm = this.name === "test" ? " -c max_wal_size=3GB -c wal_recycle=off -c checkpoint_timeout=1h" : "";
    // Only for looking inside during a measurement, such as counting each statement's time.
    const extra = Object.entries(this.postgresSettings).map(([k, v]) => ` -c ${k}=${v}`).join("");
    const child = spawn(pgExe("pg_ctl"), ["start", "-w", "-t", "40", "-D", this.data, "-l", join(this.logs, "postgres.log"),
      "-o", `-p ${this.pgPort} -c listen_addresses=127.0.0.1 -c max_connections=${this.maxConnections}${calm}${extra}`], { stdio: "ignore", windowsHide: true });
    const code = await new Promise((ok, fail) => { child.on("exit", ok); child.on("error", fail); });
    if (code !== 0) throw new Error(`PostgreSQL did not start, see ${join(this.logs, "postgres.log")}`);
    return "started";
  }

  /** "immediate" skips the shutdown checkpoint, so the next start is a crash recovery. */
  async stopPostgres(mode = "fast") {
    if (mode !== "fast" && !this.disposable) throw new Error("only a disposable database may be crashed");
    if (!(await this.postgresRunning())) return "not running";
    if (this.name === "test") await this.sweep();
    await run(pgExe("pg_ctl"), ["stop", "-w", "-m", mode, "-D", this.data], { capture: true });
    return "stopped, data kept";
  }

  /** Drops the databases tests left behind. They are named t_ and 16 characters,
   *  and nothing in them is worth waiting for the disk, so syncing pauses. */
  async sweep() {
    const psql = async (...statements) => (await run(pgExe("psql"), ["-XAtq", "-v", "ON_ERROR_STOP=1", ...statements.flatMap((s) => ["-c", s]),
      this.toolEnv().RUSH_ADMIN_DATABASE_URL], { capture: true })).stdout.trim();
    const left = (await psql("SELECT datname FROM pg_database WHERE datname ~ '^t_[a-z0-9]{16}$'")).split(/\r?\n/).filter(Boolean);
    if (!left.length) return 0;
    await psql("ALTER SYSTEM SET fsync = off", "SELECT pg_reload_conf()");
    const each = left.values(); // eight at a time share the checkpoints they wait for
    try { await Promise.all(Array.from({ length: 8 }, async () => { for (const name of each) await psql(`DROP DATABASE "${name}" WITH (FORCE)`); })); }
    finally { await psql("ALTER SYSTEM RESET fsync", "SELECT pg_reload_conf()"); }
    return left.length;
  }

  async migrate() {
    const { stdout } = await run(bin("migrate"), [], { env: this.toolEnv(), capture: true });
    return JSON.parse(stdout);
  }

  /** The password tells our Redis from anybody else's. */
  async cacheRunning() { return /\+PONG/.test((await redis(this.redisPort, this.secrets.RUSH_REDIS_PASSWORD, "PING")) ?? ""); }

  /** Redis keeps nothing on disk. Whatever it knows is copied from PostgreSQL. */
  async startCache() {
    if (!this.cache) return "not used";
    if (await this.cacheRunning()) return "already running";
    if (!redisExe) throw new Error("Redis is not here, run: rush bootstrap");
    mkdirSync(this.logs, { recursive: true });
    const log = openSync(join(this.logs, "redis.log"), "a");
    const child = spawn(redisExe, ["-"], { cwd: this.dir, detached: true, windowsHide: true, stdio: ["pipe", log, log] });
    child.stdin.end(`port ${this.redisPort}\nbind 127.0.0.1\nprotected-mode yes\nrequirepass ${this.secrets.RUSH_REDIS_PASSWORD}\nsave ""\nappendonly no\nmaxmemory 64mb\nmaxmemory-policy noeviction\n`);
    child.unref();
    for (let i = 0; i < 100; i++) {
      if (child.exitCode !== null) throw new Error(`Redis exited with ${child.exitCode}, see ${join(this.logs, "redis.log")}`);
      if (await this.cacheRunning()) { this.cachePid = child.pid; return "started"; }
      await sleep(50);
    }
    throw new Error(`Redis did not start, see ${join(this.logs, "redis.log")}`);
  }

  async stopCache() {
    if (!this.redisPort || !(await this.cacheRunning())) return "not running";
    await redis(this.redisPort, this.secrets.RUSH_REDIS_PASSWORD, "SHUTDOWN NOSAVE");
    for (let i = 0; i < 100 && (await this.cacheRunning()); i++) await sleep(50);
    if (await this.cacheRunning()) throw new Error("Redis did not stop");
    return "stopped, nothing kept";
  }

  /** Kills the Redis this process started, with everything in it. */
  async crashCache() {
    if (!this.disposable || !this.cachePid) throw new Error("only the Redis of a disposable instance may be killed");
    process.kill(this.cachePid, "SIGKILL");
    for (let i = 0; i < 100 && (await this.cacheRunning()); i++) await sleep(20);
    if (await this.cacheRunning()) throw new Error("Redis survived");
    this.cachePid = null;
  }

  async live(program) {
    try {
      const { status, body } = await get(`${this.service(program).origin}/health/live`, { timeout: 800 });
      return status === 200 ? body : null;
    } catch { return null; }
  }

  async start(program, { waitReady = true, binary = this.binaries[program] ?? (program === "spare" ? "worker" : program), env = {} } = {}) {
    if (binary === "worker-crashtest" && !this.disposable) throw new Error("only a disposable instance may run the crash test worker");
    const s = this.service(program);
    const live = await this.live(program);
    if (live && live.instance !== this.name) throw new Error(`port ${s.port} is used by RUSH instance ${live.instance}`);
    if (live) await this.stop(program); // always run the binary that was just built
    rmSync(s.stopFile, { force: true });
    mkdirSync(this.logs, { recursive: true });
    const log = openSync(s.log, "a");
    const child = spawn(bin(binary), [], {
      cwd: root, detached: true, windowsHide: true, stdio: ["ignore", log, log],
      env: { ...process.env, ...s.env, ...env, RUSH_INSTANCE: this.name, RUSH_STOP_FILE: s.stopFile },
    });
    child.unref();
    writeFileSync(s.pidFile, String(child.pid));
    for (let i = 0; i < 100; i++) {
      if (child.exitCode !== null) throw new Error(`${program} exited with ${child.exitCode}, see ${s.log}`);
      if (await this.live(program)) {
        if (!waitReady) return "live";
        const { status } = await get(`${s.origin}/health/ready`);
        if (status === 200) return "ready";
      }
      await sleep(80);
    }
    throw new Error(`${program} did not become ready, see ${s.log}`);
  }

  async stop(program) {
    const s = this.service(program);
    if (!existsSync(s.pidFile)) return "not running";
    const pid = Number(readFileSync(s.pidFile, "utf8"));
    const live = await this.live(program);
    if (live?.instance === this.name) {
      writeFileSync(s.stopFile, "");
      for (let i = 0; i < 120 && (await this.live(program)); i++) await sleep(100);
      if (await this.live(program)) throw new Error(`${program} process ${pid} did not drain`);
    }
    rmSync(s.pidFile, { force: true });
    return live ? "drained and stopped" : "was not running";
  }

  /** Checks the target now and returns the kill, so it can land mid-request. */
  async prepareCrash(program) {
    if (!this.disposable) throw new Error("only a disposable instance may be crashed");
    const s = this.service(program);
    const pid = Number(readFileSync(s.pidFile, "utf8"));
    if ((await this.live(program))?.instance !== this.name) throw new Error(`${program} is not running`);
    return async () => {
      process.kill(pid, "SIGKILL");
      for (let i = 0; i < 100 && (await this.live(program)); i++) await sleep(50);
      if (await this.live(program)) throw new Error(`${program} process ${pid} survived`);
      rmSync(s.pidFile, { force: true });
      return pid;
    };
  }

  apiLive() { return this.live("api"); }
  startApi(options) { return this.start("api", options); }
  stopApi() { return this.stop("api"); }

  /** Everything a sale needs. They do not wait for each other, so they start side by side. */
  async startAll() { return Object.fromEntries(await Promise.all([["redis", this.startCache()], ...programs.map((p) => [p, this.start(p)])].map(async ([p, state]) => [p, await state]))); }
  async stopAll() { return Object.fromEntries(await Promise.all([...programs.map((p) => [p, this.stop(p)]), ["redis", this.stopCache()]].map(async ([p, state]) => [p, await state]))); }

  async destroy() {
    if (!this.disposable) throw new Error("refusing to delete a non-disposable instance");
    await Promise.all([...programs, "spare"].map((p) => this.stop(p).catch(async () => (await this.prepareCrash(p))()))); // one that hangs is killed
    await Promise.all([this.stopPostgres(), this.stopCache()]);
    for (let i = 0; ; i++) {
      try { rmSync(this.dir, { recursive: true, force: true }); return "disposable storage removed"; }
      catch (error) { if (i > 20) throw error; await sleep(150); } // Windows releases file handles late
    }
  }
}
