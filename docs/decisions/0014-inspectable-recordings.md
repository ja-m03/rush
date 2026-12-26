# 14. A recording proves itself, and a link leads to a moment

**Status:** accepted, P13.

**Question.** The published page has no services. How can a visitor trust what it plays, look at any moment of it, and send that moment to somebody else?

**Decision.**

- **One program writes recordings, and it checks its own work.** [cmd/export](../../cmd/export/main.go) reads a finished run from the databases and writes a folder: an index, the account of the run, the report of the separate check, and for a crowd the seats. It then reads that folder again as if it had come from somebody else. Only if nothing is wrong does the folder get its name. It never replaces another recording unless told to.
- **It refuses rather than explains.** A run with held seats, with another verdict than expected, or with an account that belongs to another run is not exported. A failing run is only exported if failure was asked for by name, so the flawed race can be shown as what it is.
- **The index says where everything comes from:** run, source, input with its digest, verdict, time of the check, and the size and sha256 of every file.
- **The ending comes from the database.** The digest of the final seats is computed from the seat table. The changes have to rebuild exactly that, and so does the page, which uses the same reducer as for live events.
- **Changes are stored in parts of 500**, each with the full picture of the seats before its first change. Jumping to a moment needs one part, not everything before it. The checker rebuilds every one of these pictures from the first change and compares.
- **Digests catch accidents, meaning catches the rest.** Somebody can change a file and its digest. Then the files still have to agree: the same order number in the account, in the seat's history and in the changes, versions without a gap, and an ending that fits. Every mention of an order number, in any file, has to lead to a receipt. The test does both, with the old digests and with new ones.
- **The page checks what it loads.** The digest of each index is built into the page, the index has the digests of its files. If one does not match, the page says "Incomplete evidence" and shows no verdict.
- **The address is the state.** `run`, `step` or `ms`, `seat` and `tour` are the only words it knows. The page writes them while somebody looks around, and a reload shows the same picture. What makes no sense is left out and named in general words. The page never repeats text from an address.
- **The tour has four stops and no script of its own.** Every stop is one of the recordings, and every number in its text is read from that recording. It never starts by itself. If the largest recording is missing, the last stop shows the largest one there is.

**Why not a video, or the log of all requests?** A video cannot be checked, and nobody can click on a seat in it. The requests say what was asked, not what happened.

**Costs.** Every recording is a little larger because of the pictures of the seats at the start of each part. The page has to know its recordings when it is built. After a change to the Go source, all of them are made again, because a recording names the source it was made with.

**Limits.**

- The digests are no signature. Somebody who changes every file consistently and builds the page again has made another valid recording. They protect against accidents and careless edits, not against a determined author. Whoever wants certainty can send the same crowd again with the command on the page.
- Browsers offer digests only on `https` and on this computer. Elsewhere the page compares sizes and content, and says that digests were not compared.
- The race and the drills are short and stored whole. Only crowds have parts.

**Reconsider when** recordings are made by others than the owner of the page. Then they need a signature.
