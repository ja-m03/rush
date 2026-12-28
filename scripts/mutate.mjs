// Breaks the claim path on purpose, one way at a time, in a temporary copy.
// A test suite that stays green against broken code is not evidence.
import { cpSync, existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { Instance } from "./instance.mjs";
import { goEnv, goExe, root, run } from "./lib.mjs";

const commands = "internal/booking/commands.go";
const provider = "internal/provider/provider.go";
const checkout = "internal/booking/checkout.go";
const jobs = "internal/booking/jobs.go";
const line = "internal/admission/admission.go", dispatch = "internal/admission/dispatch.go", copy = "internal/admission/line.go";
const stream = (file) => `internal/events/${file}.go`;
const audience = (file) => `internal/audience/${file}.go`, crowdCheck = "internal/verify/audience.go", complete = "internal/verify/complete.go";
const recorded = (file) => `internal/recording/${file}.go`;
const mutations = [
  { phase: "p02", name: "one database connection for everybody", file: "internal/httpapi/claims_test.go",
    from: "poolSize, app)", to: "1, app)", test: "TestRivalsQueueInsideTheDatabase" },
  { phase: "p02", name: "a global mutex around the claim", file: commands,
    from: "\treturn s.command(ctx, a, \"hold\"", to: "\tmutant.Lock()\n\tdefer mutant.Unlock()\n\treturn s.command(ctx, a, \"hold\"",
    also: ["// Every path takes its locks", "var mutant sync.Mutex\n\n// Every path takes its locks"],
    imports: ["\t\"fmt\"\n\t\"time\"", "\t\"fmt\"\n\t\"sync\"\n\t\"time\""], test: "TestRivalsQueueInsideTheDatabase" },
  { phase: "p02", name: "no lock on the seat row", file: commands,
    from: "ORDER BY seat_id FOR UPDATE`", to: "ORDER BY seat_id`", test: "TestF02OneWinnerPerRace|TestRivalsQueueInsideTheDatabase" },
  { phase: "p02", name: "stored answers are ignored", file: commands,
    from: "if err != nil || replayed {", to: "if err != nil || (replayed && false) {", test: "TestF04IdenticalCommandsShareOneAnswer" },
  { phase: "p04", name: "expiry judged by when the transaction began", file: commands,
    from: "`SELECT clock_timestamp()`", to: "`SELECT now()`", test: "TestF07BlockedRequestsJudgeTheDeadlineWhenTheyGetTheRow" },
  { phase: "p04", name: "a hold still counts at its exact deadline", file: commands, package: "./internal/booking",
    from: "return !now.Before(deadline)", to: "return now.After(deadline)", test: "TestDeadlineIsExactOnEveryPath" },
  { phase: "p04", name: "the sweeper trusts its earlier look", file: commands,
    from: "if overdue(decided, deadline) {", to: "if commandID == \"\" || overdue(decided, deadline) {", test: "TestF08SweepersAndNewBuyerRaceForAnExpiredHold" },
  { phase: "p04", name: "anybody may cancel a hold", file: commands,
    from: "if owner != a.BuyerID {", to: "if owner == \"\" {", test: "TestOnlyTheOwnerCancels" },
  { phase: "p04", name: "two seats locked in the order asked for", file: commands,
    from: "ORDER BY seat_id FOR UPDATE`", to: "ORDER BY seat_id <> ($2::text[])[1] FOR UPDATE`", test: "TestSwappingExpiredSeatsDoesNotDeadlock" },
  { phase: "p04", name: "an overdue hold elsewhere still blocks its buyer", file: commands,
    from: "wanted = append(wanted, other)", to: "_ = other", test: "TestSwappingExpiredSeatsDoesNotDeadlock" },
  { phase: "p05", name: "copies of an operation do not take turns", file: provider, package: "./internal/provider",
    from: "if err := lock(ctx, tx, \"operation\", runID, key); err != nil {", to: "if err := error(nil); err != nil {", test: "TestDuplicatesShareOneEffect" },
  { phase: "p05", name: "captures and voids do not take turns", file: provider, package: "./internal/provider",
    from: "if err := lock(ctx, tx, \"authorization\", runID, req.AuthorizationID); err != nil {", to: "if err := error(nil); err != nil {", test: "TestCaptureAndVoidExcludeEachOther" },
  { phase: "p05", name: "a changed request may reuse a key", file: provider, package: "./internal/provider",
    from: "if known && stored != print {", to: "if known && stored == \"\" {", test: "TestKeyBelongsToOneRequest" },
  { phase: "p05", name: "no reply is taken for a decline", file: "internal/payment/payment.go", package: "./internal/payment",
    from: "return unclear(\"no reply: %v\", err)", to: "return Result{RunID: runID, OperationKey: key, Kind: kind, Status: Declined}, nil", test: "TestUnclearAnswersAreUnknownNotDeclined" },
  { phase: "p05", name: "a pending answer gives itself away", file: provider, package: "./internal/provider",
    from: "if !ready {", to: "if !ready && r.Status == \"\" {", test: "TestLateAnswerGoesFromPendingToFinalOnce" },
  { phase: "p05", name: "a lost reply loses the effect too", file: provider, package: "./internal/provider",
    from: "if out.handling, err = attempt(ctx, tx, runID, key, req.Kind, scenario); err != nil || out.handling == dropped || out.handling == noService {",
    to: "if out.handling, err = attempt(ctx, tx, runID, key, req.Kind, scenario); err != nil || out.handling != answered {", test: "TestLostReplyIsResolvedByLookup" },
  { phase: "p06", name: "a late approval takes the seat anyway", file: checkout,
    from: "stillOurs := seat.holdID == reservationID && seat.state == paymentPending", to: "stillOurs := seat.holdID != \"\" || reservationID == \"\"", test: "TestF10LateApprovalAtEveryStageOfTheNextSale" },
  { phase: "p06", name: "copies of a callback do not take turns", file: checkout,
    from: "FOR UPDATE OF j`", to: "`", test: "TestF11RepeatedAndOutOfOrderCallbacks" },
  { phase: "p06", name: "anybody may report a payment", file: "internal/payment/callback.go",
    from: "!hmac.Equal([]byte(Sign(secret, body)), []byte(signature))", to: "signature == \"\"", test: "TestF11RepeatedAndOutOfOrderCallbacks" },
  { phase: "p06", name: "a worker that lost its lease is still believed", file: checkout,
    from: "if token != 0 && token != lease {", to: "if token != 0 && lease == 0 {", test: "TestJobLeases" },
  { phase: "p06", name: "two workers may take the same job", file: "internal/booking/jobs.go",
    from: "LIMIT $2 FOR UPDATE SKIP LOCKED)", to: "LIMIT $2)", test: "TestJobLeases" },
  { phase: "p06", name: "every retry gets a new payment key", file: "internal/worker/worker.go",
    from: "w.Provider.Send(ctx, j.RunID, j.OperationKey, j.Request())", to: "w.Provider.Send(ctx, j.RunID, fmt.Sprint(j.OperationKey, j.Attempt), j.Request())",
    imports: ["\t\"errors\"\n", "\t\"errors\"\n\t\"fmt\"\n"], test: "TestProviderFaultsEndInOneCapture" },
  { phase: "p06", name: "the sale forgets to collect the money", file: checkout,
    from: "return enqueue(ctx, tx, r.RunID, checkoutID, payment.Capture, r.AuthorizationID, at)", to: "return nil", test: "TestF06LostReplyLeadsToTheSameOrder" },
  { phase: "p06", name: "the hold's deadline still ends a started payment", file: commands, package: "./internal/booking",
    from: "SELECT buyer_id, state, coalesce(payment_deadline, expires_at) FROM", to: "SELECT buyer_id, state, expires_at FROM", test: "TestPaymentDeadlineIsExactOnEveryPath" },
  { phase: "p06", name: "the verifier overlooks an unpaid order", file: "internal/verify/payments.go",
    from: "if s.Orders > 0 && c.Captures != 1 {", to: "if s.Orders > 0 && c.Captures > 1 {", test: "TestVerifierNoticesDamagedSalesAndPayments" },
  { phase: "p07", name: "a dead worker keeps its jobs forever", file: jobs,
    from: "(lease_expires_at IS NULL OR lease_expires_at <= coalesce($5::timestamptz, clock_timestamp()))", to: "lease_expires_at IS NULL", test: "TestAbandonedAttemptsAreFinishedByTheNextWorker" },
  { phase: "p07", name: "an old worker can hand back a job it lost", file: jobs,
    from: "AND lease_token = $3 AND state", to: "AND $3::bigint = $3 AND state", test: "TestF23ReturningWorkerChangesNothing" },
  { phase: "p07", name: "running out of tries counts as done", file: jobs,
    from: 'state = "EXHAUSTED"', to: 'state = "DONE"', also: ["CASE $4 WHEN 'EXHAUSTED'", "CASE $4 WHEN 'DONE'"], test: "TestF24OutageLeavesAnUnresolvedCaptureUntilReconciled" },
  { phase: "p07", name: "nobody notices a worker that died on its last try", file: jobs,
    from: "attempts >= attempts_allowed AND", to: "attempts > attempts_allowed AND", test: "TestDyingOnTheLastTryIsNoticed" },
  { phase: "p07", name: "reconciling gives no new tries", file: jobs,
    from: "attempts_allowed = attempts + 12", to: "attempts_allowed = attempts", test: "TestF24OutageLeavesAnUnresolvedCaptureUntilReconciled" },
  { phase: "p07", name: "attempts are not written down", file: jobs,
    from: "FROM taken)", to: "FROM taken WHERE false)", test: "TestF23ReturningWorkerChangesNothing" },
  { phase: "p07", name: "the verifier accepts a replaced worker's answer", file: "internal/verify/recovery.go",
    from: "missing == 0 && replaced == 0", to: "missing == 0", test: "TestVerifierNoticesDamagedSalesAndPayments" },
  { phase: "p08", name: "the newest ticket is called first", file: dispatch,
    from: "state = 'WAITING'\n\t\t\tORDER BY ticket LIMIT", to: "state = 'WAITING'\n\t\t\tORDER BY ticket DESC LIMIT", test: "TestLineIsServedInTicketOrder" },
  { phase: "p08", name: "a busy person in front is skipped", file: dispatch,
    from: "interval '1 second')))\n\t\t\tFOR UPDATE`", to: "interval '1 second')))\n\t\t\tFOR UPDATE SKIP LOCKED`", test: "TestLineIsServedInTicketOrder|TestDispatcherRestart" },
  { phase: "p08", name: "nobody looks how many were called this second", file: dispatch,
    from: "AND issued_at > clock_timestamp() - interval '1 second'", to: "AND issued_at > 'infinity'", test: "TestAdmissionRateIsBounded" },
  { phase: "p08", name: "a grant never runs out", file: dispatch,
    from: " OR $2 OR g.expires_at <= clock_timestamp())", to: " OR $2)", test: "TestGrantEndsOnTimeAndTakesNothingAway" },
  { phase: "p08", name: "the grant is only looked at before the wait for the seat", file: commands,
    from: "case !pass.Good(decided):", to: "case !pass.Good(decided) && pass.State == \"\":", test: "TestGrantEndsOnTimeAndTakesNothingAway" },
  { phase: "p08", name: "going straight for a seat works", file: commands,
    from: "if pass.State != admission.Admitted && pass.Needed {", to: "if pass.State == \"\" && pass.Needed {", also: ["case !pass.Good(decided):", "case false:"], test: "TestNobodyClaimsBeforeTheirTurn" },
  { phase: "p08", name: "asking again gives a second place", file: line,
    from: "(e.join_key = $3 OR e.state IN ('WAITING', 'ADMITTED'))", to: "e.join_key = $3", test: "TestJoiningTwiceKeepsThePlace" },
  { phase: "p08", name: "a full line is reported as sold out", file: line,
    from: "case full: // most of an overload ends here, without waiting for the line\n\t\t\treturn ErrFull", to: "case full:\n\t\t\treturn ErrSoldOut", test: "TestF18FullLineRefusesTheRest" },
  { phase: "p08", name: "everybody may wait at the door", file: "internal/httpapi/admission.go",
    from: "make(chan struct{}, waiting), make", to: "make(chan struct{}, 100*waiting), make", test: "TestF18StuckLineDoesNotStopTheSale" },
  { phase: "p08", name: "joining and buying share all connections", file: "internal/httpapi/admission.go",
    from: "intakeWorking = 4 ", to: "intakeWorking = 16 ", test: "TestF18StuckLineDoesNotStopTheSale" },
  { phase: "p08", name: "the copy forgets who has left", file: copy,
    from: "else redis.call('ZREM', KEYS[1], ARGV[i]) end", to: "end", test: "TestF15PositionsSurviveLosingTheCache" },
  { phase: "p08", name: "all services share one copy", file: copy,
    from: '"rush:" + instance + ":line:"', to: '"rush:" + instance[:4] + ":line:"', test: "TestF19CachesOfDifferentInstancesStayApart|TestF15PositionsSurviveLosingTheCache" },
  { phase: "p08", name: "the verifier overlooks somebody who was passed over", file: "internal/verify/queue.go",
    from: "misnumbered+jumped+crowded", to: "misnumbered+crowded", test: "TestVerifierNoticesDamagedLines" },
  { phase: "p09", name: "another algorithm behind the same generator name", file: audience("generate"), package: "./internal/audience",
    from: "*d += 0x9e3779b97f4a7c15", to: "*d += 0x9e3779b97f4a7c17", test: "TestSameInputsSameBytes|TestDiceAreTheKnownGenerator" },
  { phase: "p09", name: "the generator may connect to any computer", file: "internal/local/local.go", package: "./internal/audience",
    from: "err != nil || ip == nil || !ip.IsLoopback() {", to: "err != nil || ip == nil || ip.IsMulticast() {", test: "TestGeneratorCannotLeaveThisMachine" },
  { phase: "p09", name: "the generator uses the proxy of the environment", file: "internal/local/local.go", package: "./internal/audience",
    from: "Transport: &http.Transport{", to: "Transport: &http.Transport{Proxy: http.ProxyFromEnvironment,", test: "TestGeneratorCannotLeaveThisMachine" },
  { phase: "p09", name: "a large crowd needs no explicit yes", file: audience("preflight"), package: "./internal/audience",
    from: "buyers >= HeavyFrom && !heavy", to: "buyers > 10*HeavyFrom && !heavy", test: "TestPreflightRefusesSurprises" },
  { phase: "p09", name: "dropped buyers are not mentioned", file: audience("run"), package: "./internal/audience",
    from: "\t\t\tt.Dropped++\n", to: "", test: "TestTotalsCoverEverybody" },
  { phase: "p09", name: "the kill switch only stops people who are pausing", file: audience("run"),
    from: "\t\tcase <-r.halt:\n\t\t\tcontinue\n\t\tcase <-timer.C:", to: "\t\tcase <-timer.C:", also: ["\t\tselect { // both may have been ready\n\t\tcase <-r.halt:\n\t\t\tcontinue\n\t\tdefault:\n\t\t}\n", ""],
    test: "TestStoppedCrowdSaysWhatIsMissing" },
  { phase: "p09", name: "the time limit is not enforced", file: audience("run"),
    from: "\t\tcase <-deadline.C:\n", to: "\t\tcase <-make(chan int):\n", test: "TestCrowdHasADeadlineAndALimit" },
  { phase: "p09", name: "people who were cut off count as gone", file: audience("run"),
    from: "\tcase trace.Interrupted: // still where they were, nobody saw them leave\n", to: "", test: "TestStoppedCrowdSaysWhatIsMissing" },
  { phase: "p09", name: "a stopped crowd keeps its seats and places", file: audience("run"),
    from: "back <- a.tidy(ctx)", to: "back <- 0", test: "TestStoppedCrowdSaysWhatIsMissing" },
  { phase: "p09", name: "a retry uses a new key", file: audience("journey"),
    from: '[]string{key + ":" + a.BuyerID}', to: '[]string{fmt.Sprint(key, a.BuyerID, a.run.since())}', test: "TestCrowdIsReconciledBuyerByBuyer" },
  { phase: "p09", name: "the verifier believes every buyer", file: crowdCheck,
    from: 'problem := contradiction(a, f); problem != ""', to: 'problem := contradiction(a, f); problem != "" && len(f.Orders) > 99', test: "TestCrowdIsReconciledBuyerByBuyer" },
  { phase: "p09", name: "the verifier overlooks who never came", file: crowdCheck,
    from: "len(seen) == planned && unfinished == 0", to: "len(seen) <= planned && unfinished >= 0", test: "TestStoppedCrowdSaysWhatIsMissing|TestCrowdIsReconciledBuyerByBuyer" },
  { phase: "p09", name: "the page can send any crowd", file: "internal/httpapi/audience.go",
    from: "if body.Preset != pagePreset {", to: "if body.Preset == \"\" {", test: "TestAudienceButton" },
  { phase: "p10", name: "the projector remembers how far it got instead of taking what is there", file: stream("project"),
    from: "case e.known || slices.Contains(eventIDs, e.eventID):", to: "case e.known || slices.Contains(eventIDs, e.eventID) || e.position < watermark[runID]:",
    also: ["\t\t\tcursor++\n", "\t\t\tcursor++\n\t\t\twatermark[runID] = max(watermark[runID], e.position)\n"],
    imports: ["// batch bounds one transaction", "var watermark = map[string]int64{}\n\n// batch bounds one transaction"], test: "TestF22LowerEventCommitsAfterAHigherOne" },
  { phase: "p10", name: "an event that comes again is shown again", file: stream("project"),
    from: "case e.known || slices.Contains(eventIDs, e.eventID):", to: "case false:", test: "TestRepeatedEventsAreCountedOnce" },
  { phase: "p10", name: "a change is shown before the one it follows", file: stream("project"),
    from: "case e.version > seat.version+1:", to: "case false:", test: "TestLaterChangeOfASeatWaitsForTheEarlierOne" },
  { phase: "p10", name: "everybody waits for the slowest spectator", file: stream("hub"),
    from: "\t\tdefault: // never wait for one of them\n\t\t\th.stats.Overflows++\n\t\t\tclose(v.slow)\n\t\t\th.leave(runID, r, v)\n", to: "", test: "TestQueuesAreShortAndLateArrivalsMissNothing" },
  { phase: "p10", name: "a slow spectator's queue has no end", file: stream("hub"),
    from: "make(chan delivery, h.Queue)", to: "make(chan delivery, 1<<16)", test: "TestQueuesAreShortAndLateArrivalsMissNothing" },
  { phase: "p10", name: "what happens while somebody joins is lost", file: stream("hub"),
    from: "if err := catchUp(joinedAt); err != nil {", to: "if err := catchUp(min(joinedAt, after)); err != nil {", test: "TestQueuesAreShortAndLateArrivalsMissNothing" },
  { phase: "p10", name: "a spectator is told again what they already have", file: stream("hub"),
    from: "if d.events[0].Cursor <= after {", to: "if false {", test: "TestWhoIsAheadOfTheRoomGetsNothingTwice" },
  { phase: "p10", name: "any page may listen in", file: "internal/httpkit/httpkit.go",
    from: ' && r.Header.Get("Upgrade") == "" {', to: " {", test: "TestStreamRefusals" },
  { phase: "p10", name: "the service leaves without a word", file: "internal/httpapi/stream.go",
    from: "case s.Life.Err() != nil:", to: "case s.Life == nil:", test: "TestSpectatorsAreToldWhenTheServiceStops" },
  { phase: "p10", name: "a message on its way is cut off when the service stops", file: "internal/httpapi/stream.go",
    from: "context.WithTimeout(context.Background(), writeWait)", to: "context.WithTimeout(ctx, writeWait)", test: "TestStoppingDoesNotCutAMessageShort" },
  { phase: "p10", name: "plans made for empty tables are kept for the whole sale", file: "internal/store/store.go",
    from: '= "force_custom_plan"', to: '= "auto"', test: "TestLongSaleCostsNoMoreThanAShortOne" },
  { phase: "p10", name: "the view locks the seats that buyers need", file: "db/migrations/0009_stream.sql",
    from: "    PRIMARY KEY (run_id, seat_id),\n", to: "    PRIMARY KEY (run_id, seat_id),\n    FOREIGN KEY (run_id, seat_id) REFERENCES seats,\n", test: "TestStuckProjectorDoesNotHoldUpTheSale" },
  { phase: "p10", name: "the verifier does not look at the seats", file: "internal/verify/stream.go",
    from: "viewed == r.Digest && rebuilt == r.Digest", to: "viewed != \"\" && rebuilt != \"\"", test: "TestVerifierNoticesDamagedLogs" },
  { phase: "p11", name: "a repeated request leaves no trace", file: commands,
    from: "VALUES ($1, $2, nullif($3, ''), clock_timestamp())`", to: "SELECT $1, $2, nullif($3, ''), clock_timestamp() WHERE false`", test: "TestSeatHistoryIsTheWholeChain" },
  { phase: "p11", name: "nobody writes down which request it was", file: "internal/httpapi/booking.go",
    from: "actor.RequestID = requestID(r)", to: "actor.RequestID = \"\"", test: "TestSeatHistoryIsTheWholeChain" },
  { phase: "p11", name: "evidence has the time zone of whoever asks", file: "internal/store/store.go",
    from: "ScanLocation: time.UTC", to: "ScanLocation: time.FixedZone(\"here\", -5*3600)", test: "TestSeatHistoryIsTheWholeChain" },
  { phase: "p11", name: "holds that ended without a sale are left out", file: "internal/booking/booking.go",
    from: "FROM reservations h LEFT JOIN orders o", to: "FROM reservations h JOIN orders o", test: "TestSeatHistoryIsTheWholeChain" },
  { phase: "p12", name: "the worker that may be killed takes everybody's payments", file: jobs,
    from: "AND (SELECT crew FROM runs r WHERE r.run_id = jobs.run_id) = $4", to: "AND $4 <> ''", test: "TestCrewsDoNotShareJobs" },
  { phase: "p12", name: "a stopped experiment keeps its seat", file: "internal/drill/stage.go",
    from: "for hold, b := range s.holds {", to: "for hold, b := range map[string]*buyer{} {", test: "TestStoppedDrillsLeaveNothingBehind" },
  { phase: "p12", name: "it does not matter whether the fault happened", file: "internal/drill/promises.go",
    from: "e.Ended != 0 && first.PID == e.Ended && next.PID != 0", to: "first.PID != 0", test: "TestDrillsKeepTheirPromises" },
  { phase: "p12", name: "the next experiment may start at once", file: "internal/httpapi/drills.go",
    from: "if wait > 0 {", to: "if wait > pause {", test: "TestDrillButtons" },
  { phase: "p12", name: "the harness obeys anybody", file: "internal/harness/harness.go", package: "./internal/harness",
    from: "[]byte(h.Secret)) != 1 {", to: "[]byte(h.Secret)) > 1 {", test: "TestHarnessControlsOneProcessOfItsOwn" },
  { phase: "p13", name: "a changed file is accepted if its length is right", file: recorded("check"),
    from: "case digest(raw) != f.SHA256:", to: "case false:", test: "TestF20RecordingIsCheckedWithoutADatabase" },
  { phase: "p13", name: "a missing ending is not noticed", file: recorded("check"),
    from: "if len(x.Stream.Chunks) == 0 || room.at != x.Stream.Cursor {", to: "if len(x.Stream.Chunks) == 0 {", test: "TestF20RecordingIsCheckedWithoutADatabase" },
  { phase: "p13", name: "the seats at the start of a part are trusted", file: recorded("check"),
    from: "!same(p.Start, want) {", to: "false && !same(p.Start, want) {", test: "TestF20RecordingIsCheckedWithoutADatabase" },
  { phase: "p13", name: "a buyer's order number is not compared with the seat", file: recorded("check"),
    from: "if sales[a.OrderID] != a.SeatID+\" \"+a.BuyerID {", to: "if false {", test: "TestF20RecordingIsCheckedWithoutADatabase" },
  { phase: "p13", name: "an order without a receipt goes unnoticed", file: recorded("check"),
    from: "if _, known := holder[id]; !known {", to: "if false {", test: "TestF20RecordingIsCheckedWithoutADatabase" },
  { phase: "p13", name: "a run is exported while seats are still held", file: recorded("build"),
    from: "if run.Held+run.PaymentPending > 0 {", to: "if false {", test: "TestF20RecordingIsCheckedWithoutADatabase" },
  { phase: "p13", name: "a run is exported whatever its check found", file: recorded("build"),
    from: "if report.Verdict != o.Expected {", to: "if false {", test: "TestF20RecordingIsCheckedWithoutADatabase" },
  { phase: "p14", name: "a value from outside becomes a label", file: "internal/metrics/metrics.go", package: "./internal/metrics",
    from: "\treturn Other\n}\n\n// each", to: "\treturn v\n}\n\n// each", test: "TestUnknownValuesDoNotCreateSeries" },
  { phase: "p14", name: "requests are counted by their path instead of their route", file: "internal/httpkit/httpkit.go",
    from: "route := r.Pattern", to: "route := r.URL.Path", test: "TestSeriesDoNotGrowWithBuyers" },
  { phase: "p14", name: "an old reading is passed off as a new one", file: "internal/pulse/pulse.go",
    from: "k.reading == nil || time.Since(k.readAt) > fresh", to: "k.reading == nil", test: "TestOperationsViewWithoutADatabase" },
  { phase: "p14", name: "the end of an attempt is not written down", file: checkout,
    from: "AND lease_token = $3 AND ended_at IS NULL`", to: "AND lease_token = $3 AND ended_at IS NOT NULL`", test: "TestTraceShowsAnAttemptNobodyFinished" },
  { phase: "p14", name: "slow payments are not listed first", file: "internal/pulse/trace.go",
    from: "t.took DESC, t.operation_key`", to: "t.took, t.operation_key`", test: "TestDelayedPaymentIsFoundByItsTrace" },
  { phase: "p14", name: "abandoned work does not count as waiting", file: "internal/pulse/pulse.go",
    from: "coalesce(lease_expires_at > now.at, false) AS leased", to: "lease_expires_at IS NOT NULL AS leased", test: "TestReadingCountsWhatWaits" },
  // Nobody wrote a test for these five. The sequences find them.
  { phase: "p15", name: "a late approval takes the seat, found by sequences", file: checkout, package: "./internal/booking",
    from: "stillOurs := seat.holdID == reservationID && seat.state == paymentPending", to: "stillOurs := seat.holdID != \"\" || reservationID == \"\"", test: "TestStoredSequencesAreRight" },
  { phase: "p15", name: "nobody looks at the clock, found by sequences", file: commands, package: "./internal/booking",
    from: "return !now.Before(deadline)", to: "return now.IsZero()", test: "TestSequencesAgreeWithTheModel" },
  { phase: "p15", name: "stored answers are ignored, found by sequences", file: commands, package: "./internal/booking",
    from: "if err != nil || replayed {", to: "if err != nil || (replayed && false) {", test: "TestStoredSequencesAreRight" },
  { phase: "p15", name: "a replaced worker is believed, found by sequences", file: checkout, package: "./internal/booking",
    from: "if token != 0 && token != lease {", to: "if token != 0 && lease == 0 {", test: "TestStoredSequencesAreRight" },
  { phase: "p15", name: "a stranger may cancel, found by sequences", file: commands, package: "./internal/booking",
    from: "if owner != a.BuyerID {", to: "if owner == \"\" {", test: "TestSequencesAgreeWithTheModel" },
  { phase: "p15", name: "the checker skips a step of a seat", file: complete,
    from: "case c.From != was.To || c.Version != was.Version+1:", to: "case false:", test: "TestCompleteCheckNoticesEveryKindOfDamage" },
  { phase: "p15", name: "the checker forgets what was there before", file: complete,
    from: "if !have[x] {", to: "if len(have) < 0 {", test: "TestCompleteCheckNoticesEveryKindOfDamage" },
  { phase: "p15", name: "a jump is only compared with itself", file: complete,
    from: "jumped != digests[at] || jumped != asked", to: "jumped != digests[at]", test: "TestCompleteCheckNoticesEveryKindOfDamage" },
  { phase: "p15", name: "payments that were given up are not named", file: complete,
    from: "(j.state <> 'DONE' OR a.status IS NOT NULL)", to: "(j.state = 'OPEN' OR a.status IS NOT NULL)", test: "TestCompleteCheckNoticesEveryKindOfDamage" },
  { phase: "p15", name: "a run that is not clean disappears among the others", file: complete,
    from: "out.Others = append(out.Others, line)", to: "_ = line", test: "TestCompleteCheckNoticesEveryKindOfDamage" },
  { phase: "p16", name: "a newcomer is counted as standing in front of themselves", file: line,
    from: "RETURNING last_ticket, waiting - 1", to: "RETURNING last_ticket, waiting", test: "TestNewcomerKnowsHowManyAreAhead" },
  { phase: "p16", name: "a newcomer is told how many there are in all, gone or not", file: line,
    from: "RETURNING last_ticket, waiting - 1", to: "RETURNING last_ticket, last_ticket - 1", test: "TestNewcomerKnowsHowManyAreAhead" },
  { phase: "p16", name: "the fast check forgets that people leave", file: "internal/verify/queue.go", package: "./internal/verify",
    from: "least(coalesce(t.closed_at, 'infinity'), coalesce(c.called_at, 'infinity'))", to: "coalesce(c.called_at, 'infinity')", test: "TestFastLineCheckEqualsThePlainOne" },
  { phase: "p16", name: "the fast check lets a second last too long", file: "internal/verify/queue.go", package: "./internal/verify",
    from: "interval '999999 microseconds'", to: "interval '1 second'", test: "TestFastLineCheckEqualsThePlainOne" },
  { phase: "p16", name: "the fast check lets somebody in before the one who leaves is out", file: "internal/verify/queue.go", package: "./internal/verify",
    from: "greatest(ended_at, issued_at), -1", to: "greatest(ended_at, issued_at) + interval '1 microsecond', -1", test: "TestFastLineCheckEqualsThePlainOne" },
];
const atOnce = 4; // each one compiles Go and opens its own database sessions

/** The sabotages of a phase, or the ones with these words in their name. A whole name means only itself. */
export function named(what) {
  if (Array.isArray(what)) return what.flatMap(named);
  const exact = mutations.filter((m) => m.name === what);
  return exact.length ? exact : mutations.filter((m) => !what || m.phase === what || (!/^p\d\d$/.test(what) && m.name.includes(what)));
}

/** Runs every sabotage, or only those that somebody named. */
export async function mutate(what) {
  const chosen = named(what);
  if (!chosen.length) throw new Error(`nothing is called ${what}. The names are in scripts/mutate.mjs`);
  for (const m of mutations) { // all of them, so that one that no longer fits the code is noticed at once
    const source = readFileSync(join(root, m.file), "utf8");
    if ([[m.from, m.to], m.also, m.imports].filter(Boolean).some(([from]) => source.split(from).length !== 2))
      throw new Error(`${m.name}: the code to change was not found exactly once`);
  }
  const cluster = Instance.test();
  const [already, cache] = [(await cluster.startPostgres()) === "already running", await cluster.startCache()];
  const base = join(root, ".data", "mutants");
  const clear = () => rmSync(base, { recursive: true, force: true, maxRetries: 20, retryDelay: 100 }); // Windows lets go of files late
  clear();
  try {
    const results = [];
    const next = chosen.entries();
    const sabotage = async ([i, m]) => {
      const dir = join(base, String(i));
      mkdirSync(dir, { recursive: true });
      for (const part of ["go.mod", "go.sum", "cmd", "contracts", "db", "internal", "experiments"])
        if (existsSync(join(root, part))) cpSync(join(root, part), join(dir, part), { recursive: true });
      const file = join(dir, m.file);
      let source = readFileSync(file, "utf8");
      for (const [from, to] of [[m.from, m.to], m.also, m.imports].filter(Boolean)) source = source.replace(from, () => to);
      writeFileSync(file, source);
      const started = performance.now();
      const r = await run(goExe, ["test", "-count=1", "-timeout=60s", "-run", `^(${m.test})$`, m.package ?? "./internal/httpapi"], {
        cwd: dir, capture: true, allow: [0, 1],
        env: { ...goEnv(), RUSH_REQUIRE_DB: "1", ...(cluster.cache ? { RUSH_TEST_REDIS_URL: cluster.redisUrl } : {}), RUSH_TEST_SWEEP: "1", RUSH_TEST_ADMIN_URL: cluster.toolEnv().RUSH_ADMIN_DATABASE_URL } });
      const failed = [...r.stdout.matchAll(/--- FAIL: (\w+)/g)].map((x) => x[1]);
      const reason = /\w+_test\.go:\d+: (.*)/.exec(r.stdout)?.[1]?.slice(0, 160);
      results[i] = { sabotage: m.name, caught: r.code === 1 && failed.length > 0, seconds: Math.round((performance.now() - started) / 100) / 10, failed, reason: reason ?? r.stdout.slice(0, 300) + r.stderr.slice(0, 300) };
    };
    // Every one ends before the folders go, also when another has failed.
    const ended = await Promise.allSettled(Array.from({ length: atOnce }, async () => { for (const one of next) await sabotage(one); }));
    const broken = ended.find((e) => e.status === "rejected");
    if (broken) throw broken.reason;
    return results;
  } finally {
    if (!already) await cluster.stopPostgres();
    if (cache === "started") await cluster.stopCache();
    clear();
  }
}
