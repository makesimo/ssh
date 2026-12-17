#!/usr/bin/env bash
set -euo pipefail
gateway_root="$(cd "$(dirname "$0")/../.." && pwd)"
gateway_version="${GATEWAY_VERSION:-0.1.0}"
gateway_stage="$(mktemp -d)"
trap 'rm -rf -- "$gateway_stage"' EXIT

cd "$gateway_root"
mkdir -p "$gateway_root/dist" "$gateway_stage/agents"

# Build Windows desktop/server binary (embedded web/dist + local public tunnel listener).
go -C desktop run ./tools/winres
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go -C desktop build -trimpath \
  -tags 'desktop,production' \
  -ldflags "-H windowsgui -X ssh-gateway/updater.Version=$gateway_version -X ssh-gateway/updater.Repository=${GATEWAY_RELEASE_REPOSITORY:-}" \
  -o "$gateway_root/dist/ssh-gateway-desktop-windows.exe" .

cp "$gateway_root/dist/ssh-gateway-desktop-windows.exe" "$gateway_stage/ssh-gateway-desktop-windows.exe"
install -m644 "$gateway_root/packaging/windows/PORTABLE.txt" "$gateway_stage/PORTABLE.txt"

# Bundle tunnel agents for Linux (amd64/arm64) and Windows (amd64) alongside the Windows EXE.
for agent_arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=linux GOARCH="$agent_arch" go build -trimpath \
    -ldflags "-X ssh-gateway/updater.Version=$gateway_version" \
    -o "$gateway_stage/agents/ssh-ai-agent-linux-$agent_arch" ./cmd/ssh-gateway-tunnel
done
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath \
  -ldflags "-X ssh-gateway/updater.Version=$gateway_version" \
  -o "$gateway_stage/agents/ssh-ai-agent.exe" ./cmd/ssh-gateway-tunnel

# Bundle TightVNC MSI if present in bin/agents/.
shopt -s nullglob
for vnc_msi in "$gateway_root"/bin/agents/[tT][iI][gG][hH][tT][vV][nN][cC]*.msi; do
  install -m644 "$vnc_msi" "$gateway_stage/agents/$(basename "$vnc_msi")"
done
shopt -u nullglob

out_zip="$gateway_root/dist/ssh-gateway-windows-amd64-${gateway_version}.zip"
rm -f "$out_zip" "$out_zip.sha256"
python3 - "$gateway_stage" "$out_zip" <<'PY'
import os, sys, zipfile
src, dst = sys.argv[1], sys.argv[2]
with zipfile.ZipFile(dst, "w", compression=zipfile.ZIP_DEFLATED) as zf:
    for root, _, files in os.walk(src):
        for name in sorted(files):
            full = os.path.join(root, name)
            rel = os.path.relpath(full, src)
            zf.write(full, rel)
PY
sha256sum "$out_zip" > "$out_zip.sha256"
printf 'Windows package created: %s\n' "$out_zip"
