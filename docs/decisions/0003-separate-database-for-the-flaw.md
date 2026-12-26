# 3. The flawed path gets its own database, role and program

**Context.** The unsafe version must exist to be shown, and must never be reachable from the booking service.

**Decision.** `rush_baseline` is a separate database. `rush_app` cannot connect to it, and `rush_baseline` cannot connect to the protected one. Tests assert both refusals, and that no package outside `experiments` imports the code. The page only ever plays a recording of it.

**Cost.** Two schemas to migrate, and no live unsafe button.

**Reconsider when** never for the service. The experiment itself moves to confirmed receipts on both sides in P06.
