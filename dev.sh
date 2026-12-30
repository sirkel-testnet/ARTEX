#!/usr/bin/env bash
# Development mode: run the backend (:8787), traffic proxy (:8788), and frontend next dev (:5173) together.
# The frontend proxies /api to the backend; Ctrl-C stops all processes.
#
# For the single-binary setup with an embedded frontend, see the corresponding section in README.
set -euo pipefail
cd "$(dirname "$0")"

# Stop all child processes in this process group on exit (backend + frontend).
cleanup() { kill 0 2>/dev/null || true; }
trap cleanup EXIT INT TERM

# Backend (regular go run, frontend not embedded); configure concurrent work agents in System Settings.
go run ./cmd/artex -addr :8787 -proxy 127.0.0.1:8788 &

# Frontend hot reload (Vite/Next dev server, /api proxied to :8787).
( cd web && npm run dev ) &

echo "[dev] Backend :8787 / proxy :8788 / frontend http://localhost:5173  (Ctrl-C to exit)"
wait
