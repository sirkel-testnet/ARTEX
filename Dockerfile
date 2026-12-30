# syntax=docker/dockerfile:1
#
# Runtime image (does not compile in the image): installs common tools and includes a **precompiled Linux single binary**.
# The binary is cross-compiled by the CI binaries job (pure Go, no QEMU) and placed at
# dist/<TARGETARCH>/artex in the build context. This means multi-architecture builds only emulate the apt layer for arm64,
# rather than emulating Next/Go compilation, which is much faster.
#
# To build the image manually locally, prepare the binary first:
#   cd web && npm run build:static && cd ..
#   cp -r web/out server/webui/dist
#   CGO_ENABLED=0 GOARCH=amd64 go build -tags embedui -o dist/amd64/artex ./cmd/artex
#   docker build -t artex:local .
FROM python:3.12-slim-bookworm
ARG TARGETARCH
# Common tools: ripgrep / curl / vim, plus a set of standard recon tools (add or remove as needed).
# Install Node 20.x from NodeSource: Bookworm ships apt nodejs 18, while Playwright requires >=20.
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates ripgrep curl wget vim git jq unzip \
      dnsutils iputils-ping netcat-openbsd inetutils-telnet whois nmap \
    && curl -fsSL https://deb.nodesource.com/setup_20.x | bash - \
    && apt-get install -y --no-install-recommends nodejs \
    && rm -rf /var/lib/apt/lists/*
# Install Playwright MCP and CLI globally so runtime does not need to download them via npx.
# @playwright/mcp: the browser MCP runs directly with `npx @playwright/mcp` (already installed globally; no -y/@latest needed).
# @playwright/cli: provides playwright-cli; run --help after installation to verify it is executable.
# Then install playwright (provides browser management) and use --with-deps to install Chromium and its system dependencies,
# so MCP/CLI can be used on first launch in the container without downloading a browser.
RUN npm install -g @playwright/mcp@latest @playwright/cli@latest playwright@latest \
    && playwright-cli --help \
    && playwright install --with-deps chromium \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
# Precompiled binary for the target architecture (dist/amd64/artex or dist/arm64/artex)
COPY dist/${TARGETARCH}/artex /app/artex
# Supervising startup script: decides whether to restart based on the exit code when the process exits; the one-click UI update relies on it to replace the binary.
# It also forwards SIGTERM to artex — docker stop sends the signal only to PID 1,
# so without forwarding, artex cannot receive it or shut down gracefully and is force-killed by SIGKILL after 10 seconds.
COPY start.sh /app/start.sh
RUN chmod +x /app/artex /app/start.sh
COPY skills/ /app/skills/
# Persistence location for data (SQLite + jwt.key)
VOLUME ["/app/data"]
EXPOSE 8787 8788
ENTRYPOINT ["/app/start.sh"]
CMD ["-addr", ":8787", "-proxy", ":8788"]
