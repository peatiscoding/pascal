# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

PASCAL (Personal Assistant for Statistics, Context, Actions & Logging) — local-network Go server for personal event logging, stats aggregation, and dashboards. Single-user, no auth.

## Architecture

- **API Server** (`cmd/server`) — Go binary: HTTP API + queue worker goroutine + WebSocket hub + embedded static files
- **Discord Bot** (`cmd/bot`) — Separate Go binary, calls server API over HTTP
- **Two SQLite files:** `runtime/pascal.db` (permanent data), `runtime/queue.db` (ephemeral ingestion queue)
- **Three ingestion paths:** Structured (direct DB write), Generic Webhooks (pattern/field_map/Ollama), Google Calendar sync (push notifications)
- **Queue worker** uses unified 3-phase pipeline: (1) Extract — resolve recipe + required values/tags, mark essentials, LLM extract missing fields; (2) Title — strip essential annotations, replace remaining with readable text, optional LLM summarize; (3) Description — replace all annotations with readable text
- **MCP Server** (`cmd/mcp`) — stdio JSON-RPC server for Claude Code integration, calls API server over HTTP
- **Frontend:** Pure HTML/JS/CSS, no frameworks, served via Caddy (static files + reverse proxy)

## Tech Stack

- Go with `chi` router, `modernc.org/sqlite` (pure Go, no CGO), `coder/websocket`, `discordgo`
- Caddy for static file serving + reverse proxy (`:7601` → API on `:7600`, replaces `cmd/web`)
- Ollama for LLM inference (unstructured text → structured records)
- Raw SQL migrations embedded via `go:embed`, applied on startup

## Data Model

Short field names throughout. UUIDv7 as `BLOB(16)` for record IDs. Key tables:

- `record` — main entity (title, detail, status, created, recipe FK, optional ext_id for external system dedup)
- `record_tags` — junction table (record ↔ tag) with `scope_path` (denormalized materialized path from tag's scope ancestry)
- `record_values` — numeric values per record (immutable, set once)
- `record_log` — status change audit trail
- `scope` — hierarchy master table (parent_id chain) for tag grouping and autocomplete
- `tag` — tags with optional scope FK (`tag.s → scope.id`); tags sharing a scope are exclusive per record
- `master_value` — value type registry (THB, TOKEN, etc.)
- `recipe` — templates with `default_st`, optional `type` (NULL=normal, 'cloud_build', etc.), linked to `recipe_values` and `recipe_scopes`
- `webhook` — configurable ingestion endpoints (pattern, field_map, optional recipe binding)
- `gcal_sync` — Google Calendar watch channel config
- `ingest_queue` (in runtime/queue.db) — pending unstructured text for Ollama processing

Deletion strategy: `ON DELETE CASCADE` everywhere, no soft delete.

Network: VPS with public endpoints (webhooks, gcal push) + Tailscale for everything else.

## Development

- `make dev` — run all 3 servers (foreground, Ctrl-C kills all)
- `make dev-detached` — run all 3 servers in background
- `make dev-kill` — kill all servers (ports 7600, 7601, 7602)
- `make server` / `make bot` / `make web` / `make mcp` — run individual server
- `make test` — run all tests
- `make build` — compile binaries (Go only; Caddy installed separately)
- `make tidy` — go mod tidy
- `make check-deps` — verify go and caddy are installed

**Prerequisites:** Go, Caddy (`brew install caddy`)

## Design Documents

- `design.md` — Full design specification (schema DDL, API, architecture diagram, queue design)
- `ingestion.md` — Ingestion system design (webhooks, gcal sync, queue, network topology)
- `analysis.md` — Architecture analysis with decision rationale

## Design System (web UI)

**MANDATORY: All styling MUST use design tokens from `tokens.css`. Never use hard-coded values.**

### Token usage rules

- **Colors:** Always `var(--ink)`, `var(--paper)`, `var(--mod-stat)`, etc. — never hex like `#111318` or `rgba(...)` in CSS or inline styles.
- **Font sizes:** Always `var(--fs-0)` through `var(--fs-8)` — never `13px`, `14px`, `0.85rem`, etc.
- **Spacing/padding/margin/gap:** Always `var(--s-1)` through `var(--s-9)` (Fibonacci: 2,3,5,8,13,21,34,55,89px) — never raw `px` or `rem`.
- **Border radius:** Always `var(--r-0)` through `var(--r-3)` — never raw `px`.
- **Borders:** Use `var(--rule)` for standard borders, `var(--grid)` / `var(--line)` / `var(--line-2)` / `var(--ink)` for border colors.
- **Font families:** `var(--font-sans)`, `var(--font-mono)`, `var(--font-math)` — never raw font names.
- **Focus/outline:** Use `var(--focus)` — never custom outline styles.

### Tokens reference

- Tokens live in `cmd/web/static/tokens.css` (loaded before `style.css`).
- Type: `--fs-0…8` = 12·1.25ⁿ. Fonts: Geist (words), Geist Mono + `.num` (all numbers, tabular), STIX Two italic `.math` (symbols).
- Space/radius: Fibonacci only (`--s-1…9` = 2,3,5,8,13,21,34,55,89; `--r-*`). No shadows, 1px rules.
- Modules: σ stats `--mod-stat`, ∫ context `--mod-ctx`, Δ actions `--mod-act`, Σ logging `--mod-log` — always pair color with symbol. Sign: `--pos`/`--neg`/`--warn` with + / − / ≈.
- Carbon web components are themed via `--cds-*` overrides in `tokens.css`.

### Frontend file structure

- `config.js` — runtime config (API/bot URLs), loaded first
- `client.js` — all API calls via `Client.*` object (records, recipes, drafts, tags, scopes, values, health, WS, SSE)
- `app.js` — UI logic, routing, rendering (no direct `fetch()` calls — uses `Client.*`)

### Inline styles in `app.js`

Same rules apply. Use `var(--…)` in inline `style=""` attributes. Example:
- ✅ `style="margin-top:var(--s-5);color:var(--ink-3);font-size:var(--fs-0)"`
- ❌ `style="margin-top:1rem;color:#4A4E57;font-size:0.85rem"`
