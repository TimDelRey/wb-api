# CLAUDE.md

Guidance for a Claude Code session working in this repository.

## Project

A Go service that syncs seller warehouse stock to Wildberries (FBS) from a
CSV file, with a priority queue, adaptive rate control, and a small status
UI. See `README.md` for what it does and how to run it, and
`DECISIONS.md` for the reasoning behind every non-obvious design choice.

## Directory diagrams

This is a small, single-purpose project with a flat, predictable layout
(`cmd/wbstocks`, `internal/<package>` — one package per concern). **Do not
spend effort building or printing a directory tree / file diagram of this
project in your responses.** If you need to see the layout, just list
`internal/` directly; it is short enough to read in one glance and does
not need a diagram.

## Working in this codebase

- Go stdlib only — no third-party dependencies. Keep it that way.
- TDD is already the established rhythm here: every package has its test
  file written and failing before the implementation. Keep following it
  for new work.
- Always run `gofmt -w .`, `go vet ./...`, and `go test ./... -race`
  before considering a change done. The whole suite runs in a few seconds.
- No CI/CD and no database — state lives in local files only
  (`STATE_FILE_PATH`), by design (see `DECISIONS.md`).
- Don't add git plumbing (`git init`, commits, hooks) unless the user
  explicitly asks — this repo is intentionally left as an uncommitted
  working tree.
