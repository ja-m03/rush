# 19. A page anybody may host, and a guard before it

**Status:** accepted, P18. Nothing has been published.

**Question.** What can be given to everybody, and what makes sure that it is only that?

**Decision.**

- **Only the recorded page is for the public.** No API, no database, no control of any kind. `rush site` puts it into `dist`, together with a small server that needs nothing but Node.
- **It is built for a path.** GitHub Pages keeps a project at `/name/`, so the page has to know the name when it is built. `--base /rush` is the usual value.
- **A guard reads the finished files, not the source.** [release.mjs](../../scripts/release.mjs) knows what belongs to the page and refuses everything else: evidence that was not measured, was changed or belongs to other source, a missing file, a link beside the path, an address on this computer, a password, a session, a line of a log, the name of a folder. It compares with the real secrets of this checkout and never prints them.
- **What a guard cannot read, a browser tries.** `fetch("/v1/runs")` looks like any other program. So the packed page is opened and used, and every request beside the path or to the service is an error.
- **The guard is tested by spoiling the page.** Each way has to be refused by the rule that is there for it.
- **The workflow is the local command.** `rush ci <part>` is all that GitHub runs. Whoever wants to know what a green check means can run the same thing. The one difference: on GitHub a test that ran out of time gets a second chance, with a warning.
- **Two workflows.** `check` may only read, and keeps the page for 14 days for a review. `publish` never starts by itself. It needs a setting, a variable and the typed name of the repository, all from the owner. Only its last job may write, and only to Pages.
- **Actions are pinned by revision**, not by a name somebody can move, and only GitHub's own are used. Each `action.yml` was read at that revision.
- **Database tests run on Windows there.** That is where they were developed, with pinned tools and checksums. The page is built on Linux.
- **The source is named by its content.** In a git checkout it used to be named by the commit. A recording stored beside its source would then never have fitted it, because it becomes part of the commit. Reports now tell the commit separately.

**Cost.** The database job fetches about 500 MB when its cache is empty. Private repositories pay for minutes beyond a free allowance, and Windows counts double there. Heavy measurements are not part of any workflow, and none starts by the clock.

**Tried on GitHub** on 26 December 2026. The Linux job passed at once. The one with the database failed several times, and what it found is in the [journal](../ENGINEERING_JOURNAL.md#a-slower-computer). Publishing has never been tried.

**Reconsider when** the page needs a second address or grows beyond a few megabytes.
