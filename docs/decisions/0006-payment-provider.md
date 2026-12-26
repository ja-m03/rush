# 6. A payment provider that can be lost and asked again

**Context.** Checkout must survive a payment service that stays silent, answers twice or answers late. That can only be tested against something that fails like a separate service. No real money, card or bank detail may exist in the project.

**Decision.** `cmd/provider` is its own program with its own database and role. The booking role cannot open that database, and the provider's role cannot open the booking one.

- **An operation is one URL.** `PUT` performs it, `GET` looks it up. The caller picks the key once per intent and reuses it for every retry.
- **Answers are only ever added.** The provider's role can read and insert, nothing else. The answer and its effect commit together.
- **An authorization ends once.** A unique constraint allows one settlement, a capture or a void. The later request is refused and told which came first.
- **Silence is "unknown".** The [client](../../internal/payment/payment.go) returns `declined` only for a complete, matching, final answer. Timeouts, dropped connections, 5xx replies and garbled bodies are all `unknown`. A lookup that finds nothing is `not_recorded`, because the first request may still arrive.
- **The client never retries.** The caller has to survive its own crash between attempts, so retries belong in a durable job (P06).

**Scenarios.** Each buyer gets one, fixed before they pay: approve, decline, first request ignored, first reply lost, answer late. Faults hit the first attempt of each key. Attempts are counted in the database, so a restart does not bring a fault back.

**Alternatives.** A fake inside the booking process would share its memory and its crashes. `POST` with a key header works, but then a lookup needs a second address for the same thing. Storing `pending` and updating it later would need permission to edit answers. Here the outcome is stored at once with the time it may be told.

**Evidence.** The [P05 gate](../../evidence/gates/p05.json) kills the process with 64 requests open and then crashes PostgreSQL. Some unanswered requests had taken effect and some had not. After the restart, resending every key left one effect each, and no answer that had been given changed.

**Cost.** A caller that loses its key cannot start again: a payment accepts one authorize key, ever. That is deliberate, and it means the key must be stored before the first call.

**Limits.** Any program on this computer can call it, because it checks only for loopback and same origin. It refuses to listen anywhere else, and no setting changes that.

**Reconsider when** checkout needs partial captures or refunds.

**Since P06** the provider also announces its answers with signed callbacks. See [decision 7](0007-durable-checkout.md).
