# Product Context Document

Single source of truth about what this service is, why it behaves as it does, and how it is built. Agents: read it before changing code, and update it in the same change when behaviour, config, flows or decisions change. Deeper reasoning behind individual choices lives in `DECISIONS.md`; run instructions in `README.md`; the original assignment in `ЗАДАНИЕ.md` (Russian).

## 1. Purpose

A seller sells on Wildberries (WB) from its own warehouses (FBS). A warehouse program exports `stocks.csv`; a manager used to copy stock to WB by hand, fell behind, and sold goods that were no longer in stock. `wbstocks` keeps WB stock in sync with the file automatically.

- Language/stack: Go, stdlib only, no database, no CI/CD. State is local files only.
- Environment: WB **training contour** `*.essentq.ru` (content / marketplace / common APIs), one per candidate. Only **stock** may be changed there: never create or modify cards, warehouses or orders. The token arrives out of band (`WB_TOKEN`).
- Scale: ~3000 products; the CSV has ~3600 rows across two warehouses.
- Acceptance: before submission the grader presses "Проверка" (self-check) and runs the service for one pass (`-once`).

## 2. Functional requirements

1. Read `stocks.csv` every minute (`SYNC_INTERVAL_SECONDS`).
2. Push stock to WB through the official seller API, one request per product by default, so a failure is attributable to one product.
3. Stock on WB must be fresh; no tolerated delay beyond API limits.
4. Missing or empty file ⇒ zero every known product (never oversell).
5. WB error ⇒ retry until it passes (with the exceptions in §5).
6. Log every request and response in full (token masked), with rotation.
7. Status page: time of the last pass, how many items updated, what failed.
8. API addresses and token are settings (`.env` / environment; real environment wins).
9. Two warehouses, orders and marked goods (§6–§8).

## 3. Input file

`stocks.csv`, `;`-separated, UTF-8, LF or CRLF:

- Current layout: `баркод;склад;остаток` (header optional). Legacy `баркод;остаток` still parses; the warehouse is then the main one.
- Duplicate (warehouse, barcode) ⇒ the **smaller** quantity wins (under-report rather than oversell).
- Bad rows (non-integer, negative, empty barcode/quantity) are skipped, reported with line number and reason on the status page; one bad row never zeroes the rest.
- Unknown warehouse name ⇒ skipped row with a reason.
- File missing, empty or without a valid row ⇒ "zero everything" (§5). Any other read error keeps previous priorities for the tick.
- The writer of the file must replace it atomically (temp file + rename); a non-atomic overwrite can look empty for an instant and zero stock for one pass.

## 4. Architecture

Packages under `internal/`, one per concern; `cmd/wbstocks` is the entry point (flags `-once`, `-selfcheck`, `-env`).

| Package | Role |
|---|---|
| `config`, `envfile` | Settings from environment / `.env`; validation; defaults. |
| `csvsource` | Parse and validate `stocks.csv`. |
| `catalog` | barcode → `chrtId` (and → vendor code) from content-api cards list; refreshed periodically; last good map survives failures. WB stock endpoints accept only `chrtId`. |
| `wbclient` | HTTP client for the three API groups; full request/response logging with token masking; classification of responses; stocks, warehouses, cards, orders calls. |
| `queue` | Thread-safe priority queue of one warehouse (see §5). |
| `ratecontrol` | Shared gate: AIMD concurrency + learned minimum spacing between request starts + cooldown on 429/409. |
| `orders` | Tracker of FBS orders (§7). |
| `marking` | Marking-code pool from file (§8). |
| `stockplan` | Pure function: file qty − active orders, capped by code pool ⇒ qty to publish (§6–§8). |
| `syncengine` | Orchestrates ticks, workers, warehouses, halt, sync mode, status, self-check. |
| `state` | Atomic JSON snapshot (`STATE_FILE_PATH`) so the status page survives restarts. |
| `applog` | Rotating detailed log. |
| `webui` | Status page, logs tab, mode toggle, self-check button, live JSON for the page. |

### Tick (every minute, never overlapping)

1. Read CSV → per-warehouse desired quantities.
2. Reload marking codes; refresh orders (§7).
3. `stockplan.Plan` → quantity to publish per (warehouse, barcode).
4. Per warehouse: resolve barcodes to `chrtId`, read **actual** stock from WB in batches (through the rate gate), `queue.Reconcile`.
5. Persist state.

Workers (≤ 8, split across warehouses) drain the queues continuously; they are not tied to ticks.

## 5. Queue, priorities, errors

- Priority 1: WB's actual quantity ≠ desired (or unknown). Priority 2: matches, nothing to send. Priority 1 is ordered by `dirtySince` (oldest need first). Success does not remove an item; the next tick re-verifies against real WB stock, which also catches silent 204s.
- A barcode absent from the file is treated as desired 0.
- Comparison is numeric, never textual.
- One queue per warehouse, keyed by barcode; an item is either in the heap or held by one worker, never both.

Response classes (`wbclient.Classify`):

| HTTP | Class | Action |
|---|---|---|
| 2xx | success | priority 2 (204 can mean "ignored" for an unknown item; accepted API limitation, caught by next verification read) |
| 409, 429, 5xx, network | retry | stays priority 1, retried indefinitely; 409/429 feed the rate controller |
| 400, 413, 422, other 4xx | attention | parked with the reason until the desired quantity changes in the CSV |
| 401, 403, 404 | fatal | halt the whole sync, show the reason on the status page |

Barcodes without a catalog `chrtId` are parked as "attention (unresolved)".

## 6. Rate control

WB limits request **rate**, not only concurrency (observed on the stand: ~1 req/s; repeated 429 ⇒ ban of ~60 s). Documented account budget: 300 req/min for all marketplace methods, 409 costs 5. Hence:

- `ratecontrol` keeps a minimum interval between request **starts** and learns it: 429 widens it (≥ server hint, ≥ +25%); a streak of successes shrinks it by 10% down to `RATE_MIN_INTERVAL_MS`. A hint ≥ 10 s is a ban: global pause, interval not learned.
- All WB calls that spend the budget (writes, stock reads, orders reads) go through the same gate.
- Per-item mode cannot finish 3000 items in under ~10 minutes at 300/min; that is a WB limit, and the reason for the priority queue.
- `single` sync mode (default, literal per-item requests) vs `batch` (manual fallback from the UI: up to 1000 items per PUT followed by a verification read). The service never switches to batch by itself.

## 7. Two warehouses

- Main warehouse: `WB_WAREHOUSE_ID`, CSV name `WAREHOUSE_NAME_MAIN` (default «Основной»). Khimki: `WB_WAREHOUSE_ID_KHIMKI`, CSV name `WAREHOUSE_NAME_KHIMKI` (default «Химки»).
- Id not set ⇒ look the warehouse up by name in `GET /api/v3/warehouses` (exact, then case-insensitive substring: WB calls them «Основной склад» and «Склад Химки»); the main one may also be the seller's sole warehouse. Main unresolvable ⇒ startup error. Khimki unresolvable ⇒ disabled, logged, its rows skipped (visible on the status page).
- Each warehouse has its own queue; stock and orders are computed per warehouse: **stock on a WB warehouse = its file quantity − its active orders** (never below 0).
- The zero-on-missing rule applies to every warehouse.

## 8. Orders (read-only)

Needed to subtract goods already promised to buyers. Reads are batched to save request budget:

- `GET /api/v3/orders/new` every tick (one request, all new orders).
- Full pass at startup and every `ORDERS_FULL_REFRESH_SECONDS` (600): `GET /api/v3/orders?limit=1000&next=…&dateFrom=…&dateTo=…` (window `ORDERS_LOOKBACK_DAYS`, 14, max 30), then `POST /api/v3/orders/status` with up to 1000 ids per request. Finished orders are cached and not asked about again; ids that vanish from `/orders/new` are re-checked immediately.
- Active = `supplierStatus ∈ {new, confirm}` and `wbStatus` not cancelled/declined/defect/sold. An order belongs to (`warehouseId`, `chrtId`) and is subtracted from every barcode of that `chrtId`.
- Order of work in a tick: read CSV → read orders → compute → send. Until the first full orders pass has succeeded, stock updates are **held** (logged), because publishing without orders would oversell; an empty/missing file still zeroes (0 minus orders is 0). After that, a transient orders failure keeps the last known orders and is logged. 401/403/404 on orders halt the service with a reason.
- ⚠ Unverified: the official WB docs were unreachable during development. Confirmed only: `/orders` params and `warehouseId`/`chrtId` fields. The `/orders/status` request/response shape and status enum are from memory; confirm on the first live run.

## 9. Marked goods (Chestny Znak)

- Marked products are decided **only** by `MARKED_ARTICLES` (default `TS-0320,TS-0542`, matched through the card's `vendorCode`); every size/barcode of a marked article needs its own code. The codes file `MARKING_CODES_PATH` (default `./коды_маркировки.txt`, reloaded each tick) only supplies the pool; codes for other articles are ignored (the training file contains one for TS-0503, which must not be capped).
- Code format `01<GTIN14>21<serial>…`; barcode = GTIN14 without the leading zero; identical codes count once.
- An order for a marked product cannot ship without a code, so: `pool = codes − Σ active orders across warehouses`; publishable on a warehouse = `min(max(0, file − orders), pool)`; the pool is shared by warehouses in order (main, then Khimki). Marked product with no codes ⇒ 0.
- The service never edits orders or sends codes to assignments (the training WB forbids touching orders). Already-used codes are not tracked; the file is the list of still-available codes.

## 10. Status page and logs

- `/status`: live clock and countdown to the next CSV read, queue chart, priority counters, achieved rate, learned request interval and WB pause, per-warehouse summary (a disabled warehouse is flagged), mode toggle, "Проверка" button, skipped CSV rows, "attention" list, searchable table with a warehouse column. `/logs`: tail of the detailed log. UI texts are Russian.
- Self-check (`-selfcheck` or the button): ping of the three APIs plus the warehouses list.
- Log: every exchange in full, token masked, size-based rotation.

## 11. Configuration

All via environment or `.env`; see `.env.example` for the full list and defaults. Highlights: `WB_TOKEN` (required), API base URLs, warehouse ids/names, `STOCKS_CSV_PATH`, `STATE_FILE_PATH`, `LOG_FILE_PATH`, `HTTP_ADDR`, `SYNC_INTERVAL_SECONDS`, `SYNC_MODE`, rate-control bounds, `MARKED_ARTICLES`, `MARKING_CODES_PATH`, `ORDERS_FULL_REFRESH_SECONDS`, `ORDERS_LOOKBACK_DAYS`.

## 12. Constraints and conventions

- Go stdlib only; no DB; no CI/CD; no git plumbing unless asked (see `CLAUDE.md`).
- TDD: test first, watch it fail, then implement. Before finishing: `gofmt -w .`, `go vet ./...`, `go test ./... -race`.
- Tests run against an in-process fake WB (`httptest`); the real training contour was not reachable from the development sandbox, so the first live run is by the owner.
- Code comments and docs for agents are written in English (see `CLAUDE.md`).

## 13. Known limits and open points

- Order endpoints/statuses to be confirmed live (§8).
- 204 on an unknown item is indistinguishable from success by status code; the next verification read catches it.
- Per-item sync of thousands of changed items takes minutes by WB's own limit.
- The marking-code pool does not track codes already used on shipped orders.
