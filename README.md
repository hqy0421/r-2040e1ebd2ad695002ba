# ClauseChronicle

ClauseChronicle is an offline JSON service for synthetic regulations. A gazette publishes clause versions and corrections in one operation. Investigators can query a case under the record known on a given date, then reconstruct that date with later sources.

## Start

```sh
go test ./...
go run ./cmd/clausechronicle -fixture fixtures/gazettes.json -ledger ledger.json
```

Go 1.23 or later. The service defaults to `127.0.0.1:8080`. Omit `-ledger` for an in-memory run. One process owns the ledger file. The optional fixture submits notices through the same publication service as HTTP and can be replayed on restart. Inputs are synthetic. The service has no external calls.

## HTTP operations

| Method and endpoint | Input | Response |
| --- | --- | --- |
| `GET /health` | None | Current ledger sequence |
| `POST /v1/notices` | One notice shaped like an item in `fixtures/gazettes.json` | 201 with receipt for a new notice, 200 with the original receipt and `replay: true` for the same content, 409 for conflicting identity |
| `GET /v1/applicable` | `clause`, `scope`, `on`, `known`, optionally `filed` and `sequence` | Effective result and ledger sequence. `found: false` means no applicable text |
| `POST /v1/compare` | `before` and `after` case objects for the same clause | Both decisions and changes by category |
| `POST /v1/corrections/{notice}/impact` | `cases`, an array of case objects | The effect of the selected gazette on each case using the same case facts and knowledge date immediately before and after the gazette was entered |
| `POST /v1/snapshots` | `context` with case facts, `roots` with clause keys, optional ledger `sequence` | Fixed prefix, all reachable applicable nodes, unavailable links and edges that close cycles |

Case objects use the same five fields as the applicable query without the ledger sequence. Supply clause keys through `roots` for export. Dates use YYYY-MM-DD. JSON requests are limited to 1 MiB.

```sh
curl -s 'http://127.0.0.1:8080/v1/applicable?clause=waterway-notice&scope=inner-bay&on=2025-04-12&known=2025-04-12'
curl -s 'http://127.0.0.1:8080/v1/applicable?clause=waterway-notice&scope=inner-bay&on=2025-04-12&known=2025-05-12'
curl -s -H 'Content-Type: application/json' -d '{"context":{"scope":"inner-bay","on":"2025-04-12","known":"2025-05-12"},"roots":["waterway-notice"]}' http://127.0.0.1:8080/v1/snapshots
```

The first request returns three days of notice. The second returns five and identifies the correction. With `filed=2025-03-30`, the original seven-day text remains applicable before June 1. Upland cases use the Union text.

## Interpretation

- A notice is visible from its publication date inclusive. A clause applies from its effective date inclusive and expires on its sunset date if supplied. Jurisdiction search follows inner-bay → harbor → union, or upland → union.
- A version names its predecessor by version ID, within the same clause and either the same or a broader scope. A triggered replacement suppresses that predecessor and its ancestry in the applicable scope. Sunset does not revive a replaced predecessor.
- A transition retains the predecessor only if a filing date was supplied, it precedes the filing cutoff, and the case date is before the retention end. Missing filing facts use the ordinary rule. Remaining candidates rank by narrower scope, newer effective date, newer publication date, later ledger sequence and finally ascending version ID.
- A correction changes text only for its target version, with the stated retroactive start. The latest visible correction by publication date and ledger order wins. The original version and both sources remain queryable. A delayed ingestion changes the current reconstruction and can be excluded by pinning the ledger sequence.
- References name clause keys and resolve using the case context. The export visits each clause once and records cyclic or missing links in traversal order.

## Uncertain date ranges

Some case files record only a closed window of possible acceptance (filing) dates — the 受理日期范围 — or a possible case date. `POST /v1/range-review` and the `review-ranges` CLI analyze everything the transition rules permit across that window. The engine tiles the window at every filing-cutoff, retention-cutoff, effective, sunset and correction-start gate date inside it, probes each gate day with a dedicated singleton evaluation of the ordinary resolver (never by sampling), and merges adjacent pieces whose decisions are identical.

- **One conclusion when the range is uniform.** If every day in the window resolves to the same version and text, the case returns a single ordinary `conclusion` with `outcome: "uniform"` and `evidence_status: "range-sufficient"`.
- **The exact cutoff day is attributed explicitly.** Boundary notes carry the strict inequality semantics already used by `/v1/applicable`: `filed == filed_before` and `on == retain_until` do **not** qualify for transition retention, so the exact cutoff day is decided on the ordinary successor side. Each note names the winner on the exact day, the predecessor on strictly earlier days, both source notices and any correction.
- **Same clause, different text stays branch-scoped.** In the fixture, `waterway-notice` reads the seven-day `water-1` text from `union-gazette-001` on days before 2025-04-01, and the corrected five-day `water-2` text from `harbor-gazette-008` (corrected by `harbor-erratum-009`, retroactive to 2025-04-01) on and after that day. Every branch stores its own `findings`, `clause_variants` citations and optional `export` reference graph built with that branch's anchor date as the case facts. Citations that hold only on disjoint date branches are never spliced into one continuous basis; the JSON/CSV/Markdown all keep `branch_index` and branch spans structural.
- **Which dates need proof.** `evidence_needs` lists each decisive cutoff with its gate kind, the branches the proof would choose between, the branch containing the exact cutoff day and a concrete question. A batch accepts 1–100 cases and at most 20 clauses; `"chronological": true` orders cases by window start (then scope, then id). Gates attached to clauses not requested or to jurisdictions outside the case's scope lineage (for example the Harbor gate for an `upland` case) cannot move the answer and are not emitted as notes.

```sh
curl -s -H 'Content-Type: application/json' -d '{
  "chronological": true,
  "clauses": ["waterway-notice"],
  "export": true,
  "register": {"cases": [{
    "id": "case-filing-cutoff",
    "context": {"scope": "inner-bay", "on": "2025-04-12", "known": "2025-05-12"},
    "filed_range": {"from": "2025-03-25", "through": "2025-04-05"}
  }]}
}' http://127.0.0.1:8080/v1/range-review
```

The example splits into branch 0 (`2025-03-25..2025-03-31`, seven-day Union text, transition-retained against `water-2`) and branch 1 (`2025-04-01..2025-04-05`, anchored at the exact cutoff day, corrected five-day Harbor text with `harbor-erratum-009`); the note states that 2025-04-01 itself falls on the successor side, and `evidence_needs` asks for the exact acceptance date relative to that cutoff. The same plan works over the CLI with `go run ./cmd/clausechronicle review-ranges -ledger ledger.json -input range-plan.json -format md -out range-review.md` (formats `json`, `csv`, `md`; the command alias is `range-review`). Request bodies also accept the flat `{"cases": [...]}` shape and aliases such as `field`, `dimension`, `filed_from`/`filed_through`/`filed_to` and `on_from`/`on_through`/`on_to`.

## Research and editorial operations

| Endpoint | Purpose |
| --- | --- |
| `GET /v1/scopes` | Display the known jurisdictions and their parent chain. |
| `GET /v1/notices` | Examine gazettes by publication date, jurisdiction, clause, action type or title. Use the returned sequence and before cursor to continue within the same prefix. |
| `GET /v1/notices/{notice}/sourcebook` | Find the official source, predecessor, successor and errata for a notice. The optional known date limits public sources. |
| `POST /v1/search` | Search effective clause text within a supplied case context. |
| `POST /v1/explain`, `POST /v1/scope-comparison` | See the reasons a known version was selected or compare jurisdictions on the same case date. |
| `POST /v1/register-review`, `POST /v1/register-review/csv` | Review a named set of cases against the same set of requested clauses, with optional chronological order. |
| `POST /v1/range-review`, `POST /v1/date-range-review` | Batch cases with a possible `filed_range` or `on_range`; uniform conclusion or dated branches, exact-cutoff attribution, boundary notes, clause variants and evidence-needs. Accepts `export` and `explain`. |
| `POST /v1/range-review/csv`, `POST /v1/range-review/markdown` | Range review export: one row per case × branch × clause with branch spans and source columns, or the full human-readable report. |
| `POST /v1/range-applicable` | Single range case convenience query; body is `{"sequence"?, "case": {...}, "clauses"?, "clause"?, "export"?, "explain"?}` or a bare range-case object with top-level `clause`/`clauses`. |
| `POST /v1/register-comparison`, `POST /v1/case-history` | Locate material differences as gazettes were added, with case facts and the public deadline fixed. |
| `POST /v1/notices/preview` | Preview validity and effects without committing the notice. |
| `POST /v1/dossiers`, `POST /v1/dossiers/markdown` | Gather a case's applicable rules, reference graph and original sources for review. |
| `POST /v1/reference-register`, `POST /v1/reference-register/csv` | List direct effective referrals, including unresolved targets. Group pagination by source clause. |
| `GET /v1/ledger/integrity` | Inspect publication identity, predecessors, corrections and as-yet unpublished targets within a chosen prefix. |

The same reports can be used on a saved ledger without starting a server. Run `go run ./cmd/clausechronicle audit-ledger -ledger ledger.json` for the ledger check. The `explain-case`, `review-register`, `build-dossier` and `review-ranges` (alias `range-review`) commands accept a JSON request via `-input`. Use `-sequence` to limit the evidence, `-out` to write a separate report, and `-format csv` or `-format md` for register, dossier and range exports; `review-ranges` defaults to JSON and also supports `csv` and `md`.
