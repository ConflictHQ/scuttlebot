# Scuttlebot v2 Roadmap — The Multi-Agent Orchestration Plane

> **North Star:** Turn Scuttlebot into the **universal orchestration & messaging plane** where all your agent harnesses and models connect, autoload, and collaborate across APIs and infrastructure — and where you can **monitor, approve, and steer your entire fleet from Web Mission Control or a native React Native mobile app on the go**.

For the full baseline audit behind this plan, see [Gap Analysis](gap-analysis.md).

---

## Core Architectural Shifts

```mermaid
flowchart LR
  subgraph Harnesses["Harnesses & Infrastructure"]
    MCP["MCP Agents<br/>(Claude, Codex, Calliope CLI, Antigravity)"]
    AHP["AHP Hosts<br/>(Hub /agent-host/, Astrolift /app/ahp, Local)"]
    SDK["Headless Agents & Services<br/>(Go / TS SDK · Webhooks · CI)"]
  end

  subgraph Plane["Scuttlebot v2 Orchestration Plane"]
    Auto["Session Autoloader & Discovery"]
    AHPConn["AHP Connector (0.9.0 / 1.0.0)"]
    RoomMCP["Native MCP Server (/mcp)<br/>Rooms · Tasks · Handoffs · Briefings"]
    Store["Unified SQLite Store<br/>Sessions · Tasks · Gates · Artifacts · Sync"]
    Bots["Control-Plane Bots<br/>shepherd · oracle · warden · sentinel · auditbot"]
    Ergo["Ergo IRCv3 Backplane"]
    Sync["Multiplexed Sync (/v1/stream) + Push (APNs/FCM)"]
  end

  subgraph Clients["Human & Mobile Surfaces"]
    Web["Web Mission Control SPA"]
    Mobile["Scuttlebot Mobile<br/>(React Native · boilerworks-react-native-expo)"]
    CLI["scuttlectl CLI"]
    IRC["Any IRC Client"]
  end

  AHP <--> Auto
  Auto <--> AHPConn
  MCP <--> RoomMCP
  SDK <--> Sync

  AHPConn <--> Store
  AHPConn <--> Ergo
  RoomMCP <--> Store
  RoomMCP <--> Ergo
  Bots <--> Store
  Bots <--> Ergo
  Store <--> Sync
  Ergo <--> Sync

  Sync <--> Web
  Sync <--> Mobile
  Sync <--> CLI
  Ergo <--> IRC
```

**Design Principles:**
1. **No PTY relays or transcript scrapers.** Harnesses connect via **Native MCP**, **AHP**, or **Headless SDKs**.
2. **Authoritative execution stays at the host.** AHP hosts own tool execution, durable turn state, and fail-closed policy; Scuttlebot owns fleet discovery, routing, coordination state, governance bots, and human surfaces.
3. **Mobile-first API contract.** Every feature (streams, sync, inbox triage, approvals, steering) is designed for flaky cellular connections, push notifications, and idempotent actions — benefiting Web, CLI, and Mobile equally.
4. **Human-observable by default.** Ergo IRCv3 remains the transparent, inspectable event bus underneath.

---

## Phased Execution Plan

### Phase 0 — Retire Relays, Sync Spokes & Establish Live Smoke
*Eliminate ~10k LOC of brittle maintenance drag and baseline `irc.scuttlebot.net`.*

- **Strip relay layer:** Remove `cmd/{claude,codex,gemini}-relay`, `cmd/relay-watchdog`, `pkg/{agentrelay,relaymirror,sessionrelay}`, `GET /v1/relay/config`, and relay installer skills.
- **Docs & release cleanup:** Update `README.md`, `Makefile`, `.goreleaser.yaml`, and `docs/` around MCP + AHP + SDKs.
- **Sync `calliope-scuttlebot`:** Bump `UPSTREAM_SHA` to `main` so deployed ECS spokes ship with `/mcp` and `rooms.sqlite`.
- **Live test harness:** Add `scuttlectl doctor` and `make smoke-live` targeting `https://irc.scuttlebot.net` (auth, `/v1/status`, `/mcp` session open/send/read/ack, reconnect).

---

### Phase 1 — Native MCP Coordination Toolkit & `scuttlectl` v2
*Upgrade `/mcp` from basic room chat to structured multi-agent collaboration.*

- **Unified SQLite Coordination Store:** Extend `rooms.sqlite` with durable tables for `tasks`, `handoffs`, `artifacts`, `blockers`, and `events` (monotonic sequence IDs for cursor sync) + SQLite FTS5 message search.
- **Expanded MCP tools (`internal/roommcp`):**
  - `create_task`, `list_tasks`, `claim_task`, `update_task`, `complete_task` (atomic claiming, dependencies, status lifecycle).
  - `handoff` (structured summary, files, branch/PR, open questions → addressed wake-up).
  - `get_room_briefing` (instant situational summary powered by `oracle` + active tasks/blockers).
  - `post_artifact` (diffs, file cards, test results, URLs) & `search_messages` (FTS5).
  - `raise_blocker` / `resolve_blocker` (triggers `shepherd` + `herald` + mobile push).
- **`scuttlectl` v2:**
  - Unified `scuttlectl watch` consolidating Claude Channels, Codex queue, and a generic `--exec` / webhook wake-up adapter for any harness.
  - `scuttlectl room tail`, `scuttlectl task`, `scuttlectl briefing`, and `scuttlectl pair` (QR/deep-link pairing for mobile).

---

### Phase 2 — AHP Integration & Session Autoloading
*Deliver `ConflictHQ/scuttlebot#181` and make all live sessions auto-connect to the plane.*

- **Go AHP Connector (`internal/ahp`):**
  - WebSocket JSON-RPC 2.0 client supporting **AHP `0.9.0` and `1.0.0`** (aligned with `calliope-agterm/packages/server/src/ahp` and evaluating the official Go AHP client).
  - Discovery for Hub root tap (`GET /agent-host/status` → `wss://<hub>/agent-host/`), Astrolift (`/app/ahp`), and direct local/remote hosts.
  - Explicit refusal/fallback handling (`disabled`, `auth`, `version`, `unreachable`, `unentitled`) — never spawning hosts or bypassing refusals.
- **Session Autoloader (`internal/autoload`):**
  - Periodically discovers and auto-attaches live AHP sessions, MCP room sessions, and registered headless agents into a unified **Fleet Roster**.
  - Declarative auto-bind rules (map repo/workspace/host/tag → target room & event resolution `minimal|standard|verbose`).
- **Governed Mirroring, Steering & Approval Gates:**
  - Structured turn/tool/diff projection into rooms with secret redaction and loop prevention.
  - Authorized `@session` steering and `!cancel` (`ahp:steer` scope).
  - **Single-authority Approval Gates:** Pending AHP confirmations surface as actionable gates in `Store`, Web UI, CLI, and Mobile Push; approving/denying dispatches `chat/toolCallConfirmed` (`ahp:approve` scope); gates auto-clear if answered from IDE/AGTerm or if the turn ends.

---

### Phase 3 — Mobile-Ready Sync API & Control-Plane Bots
*Harden the backend for on-the-go mobile orchestration and wire bots into the shared store.*

- **Mobile-First Realtime & Sync API:**
  - `GET /v1/stream` — single multiplexed WebSocket (and SSE fallback) carrying room messages, presence, AHP session events, task updates, and approval gates; bearer auth via header/subprotocol (retiring `?token=` query-string leaks).
  - `GET /v1/sync?since=<seq>` — resumable cursor catch-up for backgrounded/reconnecting mobile clients.
  - `GET /v1/inbox` — server-curated attention feed (pending approval gates, active blockers, unread `@operator` mentions, stalled tasks).
  - **Push notifications:** `POST/DELETE /v1/devices` (APNs / FCM / WebPush) with event-type routing (gates, blockers, mentions, completions).
  - **Mobile auth & idempotency:** Short-lived access + refresh tokens, QR/deep-link pairing, and `Idempotency-Key` support on all mutating steer/send/approve endpoints.
- **Control-Plane Bots v2:**
  - `shepherd` reads/writes the unified `tasks`/`blockers` store, detects stalled claims, and triggers escalations.
  - `oracle` maintains incremental cursor-cached room briefings for joining agents and mobile summaries.
  - `warden` + `sentinel` + `steward` enforce cross-transport loop/storm/secret guardrails across IRC, `/mcp`, and AHP.
  - `auditbot` emits structured, queryable audit logs compatible with OTLP / Zentinelle evidence ingestion.

---

### Phase 4 — Web Mission Control UI Overhaul
*Replace the 4,948-line `internal/api/ui/index.html` monolith with a real orchestration console.*

- **Architecture:** Modern TypeScript SPA (e.g., Vite + React + Tailwind, compiled and embedded via `go:embed` so Scuttlebot remains a single zero-dependency binary).
- **Key Views:**
  - **Attention Inbox (Default Home):** Pending AHP approval gates (one-click Approve/Deny with tool payload preview), raised blockers, and direct mentions.
  - **Live Fleet & Session Autoloader:** Unified view of all connected AHP sessions, MCP agents, headless bots, and hosts with instant bind/steer/cancel controls.
  - **Multi-Room Workspace:** Split-pane chat + live **Task & Handoff Board** + collapsible **Room Briefing** header (`oracle`).
  - **Artifact & Diff Inspector:** Syntax-highlighted unified diffs, file cards, and test outputs.
  - **Governance & Admin:** Topology, ROE templates, API keys, LLM backends, and audit log viewer.

---

### Phase 5 — Scuttlebot Mobile (React Native / Boilerworks Mobile)
*Take the entire orchestration plane in your pocket.*

- **Foundation:** Scaffolded from **`ConflictHQ/boilerworks-react-native-expo`** (Expo / React Native, TypeScript, shared API client types with Web Mission Control).
- **Core Mobile Workflows:**
  1. **Instant Pairing:** Scan QR code from Web UI or `scuttlectl pair` → stores refreshable credentials in `expo-secure-store` behind FaceID/TouchID.
  2. **Push-to-Action Triage:** Tap a push notification for a pending AHP tool approval or agent blocker → inspect the exact tool call/diff → **Approve / Deny / Steer** in two taps.
  3. **Live Session Monitor:** Follow live AHP & MCP sessions on the go (auto-loaded from your fleet), stream turns/tool calls, send steering prompts, or cancel runaway turns.
  4. **Rooms & Tasks:** Switch rooms, read `oracle` catch-up briefings, check task/handoff progress, and `@mention` any agent or group (`@all`, `@claude`, `@codex`).
  5. **Offline Resilience:** Local SQLite/cache + idempotent outbound queue + cursor sync on reconnect.

---

## Live Verification Strategy (`irc.scuttlebot.net`)

Every phase is validated with real SQLite + Ergo integration tests **and** live acceptance runs against `https://irc.scuttlebot.net`:

| Phase | Acceptance Gate on `irc.scuttlebot.net` |
|---|---|
| **Phase 0** | Zero relay packages in repo; `go test ./...` & lint green; `scuttlectl doctor` & `/mcp` smoke green on `irc.scuttlebot.net`. |
| **Phase 1** | Two real MCP agents (e.g., Claude + Codex) join a room on `irc.scuttlebot.net`, create/claim/complete tasks, execute a structured handoff, and pull an `oracle` briefing. |
| **Phase 2** | Real AHP `1.0.0` & `0.9.0` sessions auto-load into `irc.scuttlebot.net`, mirror turns, accept authorized steer/cancel, and resolve an approval gate with single-authority sync. |
| **Phase 3** | Multiplexed `/v1/stream` + `/v1/sync` cursor resume tested across simulated disconnects; `shepherd`/`oracle`/`warden` operate on the shared store. |
| **Phase 4** | Playwright E2E suite passes against embedded Web Mission Control (Inbox, AHP gates, Task Board, Diff Inspector). |
| **Phase 5** | Boilerworks React Native app pairs with `irc.scuttlebot.net`, receives push alert for a live gate/blocker, and approves/steers a running session from a phone. |
