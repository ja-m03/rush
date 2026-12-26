// Serves a finished site from a folder, on this computer only. There is no API
// behind it, and it needs nothing but Node, so it can travel beside the site:
//   node serve.mjs [folder] [--base /rush] [--port 8099]
import { createReadStream, statSync } from "node:fs";
import { createServer } from "node:http";
import { dirname, extname, join, normalize, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";
import { createGzip } from "node:zlib";

const types = { ".html": "text/html; charset=utf-8", ".js": "text/javascript", ".css": "text/css", ".json": "application/json", ".woff2": "font/woff2", ".woff": "font/woff", ".txt": "text/plain", ".ico": "image/x-icon", ".svg": "image/svg+xml" };

/** base is where the page was built to live, such as "/rush". Everything beside it is not found. */
export function serve(port, { site: folder, base = "" }) {
  const site = resolve(folder);
  statSync(join(site, "index.html"));
  const missing = join(site, "404.html");
  const server = createServer((req, res) => {
    let file = null, moved = null;
    try {
      const { pathname } = new URL(req.url, "http://x");
      if (!`${pathname}/`.startsWith(`${base}/`)) throw new Error("outside");
      const path = normalize(join(site, decodeURIComponent(pathname.slice(base.length))));
      if (path === site || path.startsWith(site + sep)) {
        const inside = statSync(path).isDirectory();
        if (inside && !pathname.endsWith("/")) moved = `${pathname}/${new URL(req.url, "http://x").search}`; // as the usual hosts do
        file = inside ? join(path, "index.html") : path;
      }
      if (file) statSync(file);
    } catch { file = null; }
    if (req.method !== "GET" && req.method !== "HEAD") { res.writeHead(405, { Allow: "GET, HEAD" }).end(); return; }
    if (file && moved) { res.writeHead(301, { Location: moved }).end(); return; }
    const status = file ? 200 : 404; // a host such as GitHub Pages also answers with the site's own page
    if (!file) try { statSync(missing); file = missing; } catch { res.writeHead(404).end("Not found"); return; }
    // Text travels compressed, as every usual host sends it.
    const type = types[extname(file)] ?? "application/octet-stream", small = /text|json|svg/.test(type) && /\bgzip\b/.test(req.headers["accept-encoding"] ?? "");
    res.writeHead(status, { "Content-Type": type, "Cache-Control": "no-cache", Vary: "Accept-Encoding", ...(small ? { "Content-Encoding": "gzip" } : {}) });
    if (req.method === "HEAD") { res.end(); return; }
    if (small) createReadStream(file).pipe(createGzip()).pipe(res); else createReadStream(file).pipe(res);
  });
  return new Promise((ok, fail) => { server.on("error", fail); server.listen(port, "127.0.0.1", () => ok(server)); });
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const args = process.argv.slice(2), here = dirname(fileURLToPath(import.meta.url));
  const value = (name, otherwise) => (args.includes(name) ? args.splice(args.indexOf(name), 2)[1] : otherwise);
  const base = value("--base", "").replace(/\/$/, ""), port = Number(value("--port", 8099)), site = resolve(args[0] ?? join(here, "site"));
  try {
    const server = await serve(port, { site, base });
    console.log(`The recorded page is at http://127.0.0.1:${server.address().port}${base}/ with no service behind it. Ctrl+C stops it.`);
  } catch (error) { console.error(error.code === "EADDRINUSE" ? `Port ${port} is taken. Choose another with --port` : `Cannot serve ${site}: ${error.message}`); process.exitCode = 1; }
}
