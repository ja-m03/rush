import { appendFileSync, cpSync, existsSync, readFileSync, rmSync } from "node:fs";
import { join } from "node:path";
import { candidateCheck, candidatePath, makeCandidate } from "../candidate.mjs";
import { claimsCheck } from "../claims.mjs";
import { followReadme } from "../fresh.mjs";
import { expect, gate, root, secret } from "../lib.mjs";
import { mutate, named } from "../mutate.mjs";
import { rehearse } from "../rehearse.mjs";
import { documentsCheck, tell } from "../release.mjs";
import { sitePage } from "../web.mjs";

const coming = "evidence/gates/p19.json", text = (f) => readFileSync(join(root, f), "utf8");

export default () => gate("P19 release candidate, ready to be shown and not published", join(root, coming), async (step) => {
  await step("documents: every link, every line of code they point to, every quoted number", () => {
    const rules = [documentsCheck(coming), claimsCheck()];
    expect(rules.every((r) => r.ok), `\n${tell(rules)}`);
    return rules.map((r) => r.found);
  });
  await step("the first screen of the README, and nothing in it that is only a promise", () => {
    const readme = text("README.md"), top = readme.split("\n## ")[0], words = readme.split(/\s+/).length, all = ["README.md", "AI_USAGE.md", ...["INCIDENT", "ARCHITECTURE", "CODE_TOUR", "LIMITS", "DEMO", "STUDY", "RELEASE", "EVIDENCE", "USING"].map((n) => `docs/${n}.md`)];
    expect(/^# RUSH\n\nTwo buyers/.test(top) && /\[!\[[^\]]+\]\(docs\/images\/[\w-]+\.png\)\]\(/.test(top) && /25 December 2026/.test(top) && /simulated|programs/.test(top), "name, sentence, linked picture, or a result with its date is missing");
    expect(readme.indexOf("rush.mjs demo") < 2600, "the command for the demo comes too late");
    const promised = all.flatMap((f) => [...text(f).matchAll(/\b(TODO|TBD|FIXME|lorem|coming soon|example\.com|your-(user|org)\w*|FIRSTLOAD\w*|BASE_[A-Z]+)\b/gi)].map((m) => `${f}: ${m[0]}`));
    // The study sheet and the plan may name such words only to warn of them. No document does so far.
    const boast = all.flatMap((f) => [...text(f).matchAll(/production-(scale|ready|grade)|guarantee[sd]?\b|world-class|blazing|bulletproof|100% (safe|secure)/gi)].map((m) => `${f}: ${m[0]}`));
    expect(!promised.length && !boast.length, [...promised, ...boast].join(", "));
    return { words, top: top.split(/\s+/).length };
  });
  await step("each change that the study sheet and the incident report offer does what they say", async () => {
    const names = [...new Set(["STUDY", "INCIDENT", "DEMO"].flatMap((n) => [...text(`docs/${n}.md`).matchAll(/mutate "([^"]+)"/g)].map((m) => m[1])))];
    for (const n of names) expect(named(n).length === 1, `${n} means ${named(n).length} changes`);
    const results = await mutate(names);
    expect(names.length >= 11 && results.length === names.length && results.every((r) => r.caught), JSON.stringify(results, null, 2));
    return results.map((r) => ({ change: r.sabotage, fails: r.failed[0], says: r.reason }));
  });
  await step("60 seconds and five minutes, gone through with the real page and the real command", rehearse);
  await step("the candidate is made, and a changed file in it is noticed", async () => {
    const made = await makeCandidate({ but: ["p19"], coming });
    expect(made.rules.every((r) => r.ok), tell(made.rules));
    const copy = join(root, ".data", "disposable", `candidate-${secret().slice(0, 8)}`);
    try {
      cpSync(made.dir, copy, { recursive: true });
      appendFileSync(join(copy, "source", "README.md"), " ");
      const spoiled = candidateCheck(copy);
      expect(!spoiled.ok && spoiled.problems.length === 1 && /source\/README\.md/.test(spoiled.problems[0]), JSON.stringify(spoiled));
    } finally { rmSync(copy, { recursive: true, force: true, maxRetries: 20, retryDelay: 100 }); }
    return { folder: candidatePath, files: made.files, source: made.source, rules: made.rules.length };
  });
  await step("somebody who has only the candidate: its page alone, then everything by its README", async () => {
    const copy = join(root, ".data", "disposable", `stranger-${secret().slice(0, 8)}`);
    try {
      cpSync(join(root, candidatePath), copy, { recursive: true });
      expect(!existsSync(join(copy, "source", ".data")) && !existsSync(join(copy, "source", ".env.local")), "the candidate has something of this computer in it");
      return { page: await sitePage({ dir: join(copy, "page"), base: "" }), ...(await followReadme({ to: join(copy, "source") })) };
    } finally { rmSync(copy, { recursive: true, force: true, maxRetries: 30, retryDelay: 100 }); }
  });
});
