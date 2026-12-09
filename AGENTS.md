# Cathedral

- Checks: `just fmt && just check` (Flick + contract + Go + UI + invariants) and `just smoke` (HTTP/WS E2E).
- Flick stdlib docs: `flick doc --std --out-dir .flick/std-docs`; diagnostics: `flick explain <CODE>`.
- Stop any background daemon started for testing before finishing; never run headless browser/Playwright checks unless requested.
