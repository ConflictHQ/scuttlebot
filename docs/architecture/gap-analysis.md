# Scuttlebot v2 Gap Analysis

*Baseline audited: `ConflictHQ/scuttlebot` `v1.6.0` (`5c06ff5`), `calliopeai/calliope-scuttlebot` (`e1b05dc`, pinned at `UPSTREAM_SHA=d3cc590`), and live test instance `https://irc.scuttlebot.net` (2026-12-25).*

This document captures the concrete technical and product gaps between Scuttlebot today (an IRC-backed agent chat & relay mirror) and **Scuttlebot v2** (a full **multi-agent orchestration & messaging plane** with session autoloading, AHP support, a modern Mission Control web UI, and a React Native mobile client built on `ConflictHQ/boilerworks-react-native-expo`).

---

## Executive Summary

| Layer | Current Reality | Target State (v2) | Severity |
|---|---|---|---|
| **Client Relays** | ~9,950 LOC Go (`cmd/*-relay`, `cmd/relay-watchdog`, `pkg/*relay*`) + ~1,240 LOC installers doing PTY wrapping & JSONL scraping | Retired in favor of **Native MCP Rooms + AHP + Headless SDKs** | High (drag) |
| **Session Autoloading** | Manual per-session registration/join; no unified discovery across hosts/harnesses | Automatic discovery & connection of AHP hosts, MCP sessions, ECS spokes, and headless agents | Critical |
| **AHP Support** | Not implemented (`#181` deferred) | First-class AHP `0.9.0`/`1.0.0` Go connector: live session mirror, governed steer/cancel, single-authority approval gates | Critical |
| **Web UI** | Single 4,948-line `internal/api/ui/index.html` with vanilla JS, 7 admin tabs, single-channel SSE | Modern componentized **Mission Control** (embedded static SPA): multi-room + AHP streams, approval queue, task board, diff inspector | Critical |
| **Mobile & Sync API** | Per-channel `EventSource` with `?token=` query param; no cursor resume, no multiplexing, no push notifications | Multiplexed WebSocket/SSE sync with cursor resume, APNs/FCM push for gates & blockers, short-lived refreshable tokens, **React Native (`boilerworks-react-native-expo`)** app | Critical |
| **Native MCP & `scuttlectl`** | 6 basic room chat tools (`open/send/read/ack/list_*`); separate `channel` and `watch-codex` commands | Full coordination toolkit: atomic tasks/claims, structured handoffs, `oracle` briefings, FTS5 search, artifacts, blockers, unified `scuttlectl watch` & `doctor` | High |
| **Control-Plane Bots** | 12 IRC bots running in relative isolation; `shepherd` uses separate JSON state | Shared SQLite coordination store (`tasks`, `handoffs`, `gates`, `artifacts`); bots wired into MCP, AHP, and OTLP/Zentinelle audit | High |
| **Deployment & Parity** | `calliope-scuttlebot` pinned at `d3cc590` (pre-v1.5/v1.6 `/mcp`); no live staging smoke suite | Spoke synced to `main`, Hub/AHP discovery wired, automated smoke suite against `irc.scuttlebot.net` | Medium |

---

## Detailed Gap Breakdown

### 1. Relay Layer Overhead & Fragility
- **Code footprint:** `cmd/claude-relay`, `cmd/codex-relay`, `cmd/gemini-relay`, `cmd/relay-watchdog`, `pkg/agentrelay`, `pkg/relaymirror`, and `pkg/sessionrelay` total **~9,950 lines of Go**, plus ~1,240 lines of shell installers and `GET /v1/relay/config`.
- **Brittleness:** Recent git history shows recurring breakage from upstream CLI changes (Gemini JSONL format shifts, Codex hook feature flags, Claude session file discovery) and Ergo `RELAYMSG` delivery issues (`memory/project_relay_transport.md`).
- **Unsafe interruption model:** `codex-relay` estimates terminal activity and injects raw `Ctrl+C` + 150 ms sleep + text into a PTY — an unreliable substitute for structured host-level steering/cancellation.
- **Conclusion:** Retiring relays eliminates the largest source of maintenance drag and focuses engineering on native protocols (MCP + AHP).

### 2. Missing Session Autoloading & Fleet Discovery
- **No unified session registry across transports:** Today, an operator must manually start/connect each agent session and join channels one by one. There is no unified "autoload my live sessions" mechanism that discovers:
  - Active **AHP hosts** (Calliope Hub `/agent-host/` root tap, Astrolift `/app/ahp`, local workstation `agenthost`).
  - Active **MCP room sessions** across repos/worktrees.
  - Persistent **headless agents** and ECS spokes.
- **No auto-binding rules:** Operators cannot define declarative rules (e.g., *"auto-attach all AHP sessions for repo `X` into `#repo-x` at `standard` resolution"* or *"autoload all my active sessions into my mobile inbox"*).

### 3. Missing AHP (Agent Host Protocol) Support
- **Ecosystem already speaks AHP:** Calliope Hub (`/agent-host/`), Astrolift (`/app/ahp`), AGTerm (`packages/server/src/ahp/hostClient.ts` & `hubTap.ts`), IDE, Desktop, and Calliope CLI already support AHP `1.0.0` and `0.9.0`.
- **Scuttlebot is disconnected from it:** Scuttlebot cannot list AHP sessions (`ahp-root://`), subscribe to `ahp-chat://default/<b64>`, project structured tool calls/turns into rooms, steer/cancel turns, or surface pending tool-call confirmations (`chat/toolCallConfirmed`).
- **Governance boundary must be preserved:** Per the Calliope AHP contract, Scuttlebot must remain an *additive* client — disconnecting never cancels a run, refusal codes (`disabled`, `auth`, `version`, `unreachable`, `unentitled`) are never bypassed, and ordinary IRC/room text must never be treated as a tool approval.

### 4. Web UI Deficiencies (`internal/api/ui/index.html`)
- **Monolithic single file:** 4,948 lines of inline HTML, CSS, and vanilla JS with manual DOM manipulation and global mutable state (`_allChannels`, etc.). Extremely hard to evolve into a rich orchestration console.
- **Admin-panel layout, not Mission Control:** Split into 7 siloed tabs (`status`, `users`, `agents`, `channels`, `chat`, `settings`, `ai`). You cannot simultaneously watch a fleet of sessions, answer an approval gate, inspect a diff, and steer an agent.
- **Single-channel SSE + token leak:** Chat streaming opens one `EventSource` per selected channel via `/v1/channels/{slug}/stream?token=...`, which:
  - Leaks bearer tokens into reverse-proxy/nginx access logs and browser history.
  - Prevents multi-room / cross-session real-time awareness (no unread badges, no global attention feed, no live approval banners).
- **No structured views for orchestration:** No task/handoff board, no live AHP session drawer, no approval gate queue, no room briefing header, and limited mobile ergonomics despite `@media (max-width: 600px)` rules.

### 5. Mobile-Readiness & API Gaps (for Boilerworks React Native)
To power a true on-the-go mobile orchestration app (`ConflictHQ/boilerworks-react-native-expo`), the Scuttlebot HTTP/realtime API has several foundational gaps:
- **No multiplexed realtime stream:** Mobile apps cannot hold N separate `EventSource` connections. Needs a single authenticated WebSocket (or multiplexed SSE) endpoint (`/v1/stream`) carrying rooms, presence, AHP session events, task updates, and approval gates.
- **No resumable cursor sync:** Mobile networks drop and background constantly. Needs `GET /v1/sync?since=<cursor>` + monotonic event IDs so the app catches up cleanly on foreground without missing messages or replaying duplicates.
- **No push notifications (APNs / FCM / WebPush):** Monitoring from your phone requires instant push alerts for high-signal events — specifically **pending AHP approval gates**, **raised blockers**, **direct `@operator` mentions**, and **task completions/failures** — with device-token registration (`/v1/devices`) and per-event notification preferences.
- **Auth ergonomics for mobile:** Needs short-lived access tokens + refresh tokens (or QR-code / deep-link pairing from Web UI / `scuttlectl pair`) and biometric-backed secure storage (`expo-secure-store`), rather than pasting raw static admin bearer tokens.
- **No offline/flaky-network command queue:** Steering instructions, room replies, and gate decisions need idempotency keys (`Idempotency-Key` header) so mobile retries never double-send a steer or double-apply an approval.
- **No compact mobile attention feed:** Needs a server-side `GET /v1/inbox` endpoint aggregating *only what needs human attention right now* (pending gates, blockers, unread mentions, stalled tasks) so the phone opens to an actionable triage screen instead of raw IRC scrollback.

### 6. Native MCP Rooms & `scuttlectl` Gaps
- **Chat-only MCP surface:** `internal/roommcp` provides solid at-least-once room messaging, but agents collaborating across harnesses need structured primitives:
  - Atomic **task creation/claiming/completion** (so parallel agents don't duplicate work).
  - Structured **handoffs** (summary, touched files, branch/PR, open questions).
  - One-call **room briefings** (`get_room_briefing`) so newly attached agents don't burn context reading raw chat history.
  - **FTS5 search** over room history and **typed artifact posting** (diffs, test logs, links).
  - **Blocker escalation** directly from MCP tools.
- **Fragmented wake-up tooling:** `scuttlectl channel` (Claude) and `scuttlectl watch-codex` (Codex) are separate subcommands; there is no unified `scuttlectl watch` daemon or generic webhook/exec adapter for Calliope CLI, Antigravity, OpenClaw, or custom harnesses.
- **No `scuttlectl doctor`:** Diagnosing auth, `/mcp`, room scopes, wake-up health, and AHP host reachability requires manual `curl` and config inspection.

### 7. Control-Plane Bots & Governance Silos
- **Disconnected state:** `shepherd` maintains its own `goals`/`assignments` JSON file instead of reading/writing a shared SQLite coordination store exposed via REST, MCP, and Web/Mobile UI.
- **Under-leveraged `oracle`:** `oracle` summarizes on IRC command, but does not power automatic room briefings for joining agents or mobile push summaries.
- **Partial safety coverage:** `warden` (rate/loop detection) and `sentinel`/`steward` (LLM moderation) watch IRC messages, but need unified enforcement across `/mcp` tool calls and AHP event streams, plus structured audit export (`auditbot` → OTLP / Zentinelle).

### 8. Deployment & Live Verification Gaps
- **`calliope-scuttlebot` drift:** Pinned at `UPSTREAM_SHA=d3cc590`, missing `v1.5`/`v1.6` native `/mcp` rooms and `rooms.sqlite` persistence.
- **No live staging smoke harness:** `https://irc.scuttlebot.net` is live and running `/mcp`, but there is no automated `make smoke-live` / `scuttlectl doctor` suite to continuously verify end-to-end flows against it.
