#!/usr/bin/env bash
# ARTEX updater: 1) Docker update (pull new image and recreate)  2) local update (rebuild binary)
# Pairs with install.sh: install performs the initial setup; update upgrades to a new version.
# Database migrations do not need to be run manually—artex reapplies schema.sql idempotently
# on every startup (including ADD COLUMN / CREATE INDEX IF NOT EXISTS), so restart to migrate.
# Data (pgdata volume, ./data, ./skills) is unaffected.
set -euo pipefail
cd "$(cd "$(dirname "$0")" && pwd)"

info(){ printf '\033[36m[*]\033[0m %s\n' "$*"; }
ok(){   printf '\033[32m[+]\033[0m %s\n' "$*"; }
warn(){ printf '\033[33m[!]\033[0m %s\n' "$*"; }
die(){  printf '\033[31m[x]\033[0m %s\n' "$*" >&2; exit 1; }
ask(){  local p="$1" d="${2:-}" a; read -rp "$p${d:+ [$d]}: " a; echo "${a:-$d}"; }

# ── Optional: sync repository to latest code (Compose/scripts/local build source) ──
sync_repo(){
  [ -d .git ] && command -v git >/dev/null 2>&1 || { warn "Not a git working copy; skipping git pull"; return; }
  [ "$(ask 'Pull latest code (git pull --ff-only)? (y/n)' y)" = y ] || return
  if ! git pull --ff-only; then
    warn "git pull could not fast-forward (local changes or diverged branch); resolve manually and retry. Continuing with current code."
  fi
}

# ── 1) Docker update ──────────────────────────────
update_docker(){
  command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1 \
    || die "Docker / Docker Compose not detected; deploy with ./install.sh first"
  [ -f .env ] || die ".env not found; run ./install.sh for the initial deployment"

  # Optional: upgrade to a specific image tag (defaults to ARTEX_TAG in .env, or latest)
  local tag; tag="$(ask 'Target image tag (press Enter to keep .env / latest)' '')"
  if [ -n "$tag" ]; then
    if grep -q '^ARTEX_TAG=' .env; then
      sed -i.bak "s|^ARTEX_TAG=.*|ARTEX_TAG=${tag}|" .env && rm -f .env.bak
    else
      printf '\nARTEX_TAG=%s\n' "$tag" >> .env
    fi
    ok "Set ARTEX_TAG to ${tag}"
  fi

  # Only update artex: postgres is pinned to 16-alpine and does not need to be upgraded
  # (pulling it would waste bandwidth and major-version changes risk compatibility). artex
  # declares depends_on postgres, so `up` starts postgres if needed; a running database is
  # left as-is and is not recreated.
  info "Pulling new image (artex only)..."
  docker compose pull artex
  info "Recreating and starting (artex applies schema migrations on restart)..."
  docker compose up -d artex
  ok "Update complete → http://localhost:8787"
  info "View logs: docker compose logs -f artex"
  info "Remove old images (optional): docker image prune -f"
}

# ── 2) Local build update ─────────────────────────
update_local(){
  command -v go >/dev/null 2>&1 || die "Go (>=1.26) not found: https://go.dev/dl/"
  [ -f config.json ] || warn "config.json not found—if deploying for the first time, use ./install.sh"
  ok "Go: $(go version)"

  if command -v npm >/dev/null 2>&1; then
    info "Rebuilding static frontend assets..."
    ( cd web && npm ci && npm run build:static )
    rm -rf server/webui/dist && cp -r web/out server/webui/dist
    info "Recompiling embedded single binary..."
    CGO_ENABLED=0 go build -tags embedui -trimpath -o artex ./cmd/artex
  else
    warn "npm not found: building the backend **without an embedded frontend** (run npm run dev separately for the frontend)"
    CGO_ENABLED=0 go build -o artex ./cmd/artex
  fi
  ok "Build complete → ./artex"
  warn "Restart the running artex process to apply the update (schema migrates automatically on restart)"
}

echo "=============================="
echo "  ARTEX Updater"
echo "  1) Docker update (pull and recreate image)"
echo "  2) Local update (rebuild with Go)"
echo "=============================="
case "$(ask 'Choose' 1)" in
  1) sync_repo; update_docker ;;
  2) sync_repo; update_local ;;
  *) die "Invalid choice" ;;
esac
