#!/usr/bin/env bash
set -euo pipefail

release_assets=https://github.com/diiyw/netscale/releases/latest/download

usage() {
  printf 'Usage: %s\n' 'install.sh [client|dashboard] [directory]'
  printf '%s\n' '  client     Install netscale to ~/.local/bin by default.'
  printf '%s\n' '  dashboard  Deploy netscale-dashboard to ./netscale-dashboard by default.'
}

fail() {
  printf 'netscale installer: %s\n' "$*" >&2
  exit 1
}

download() {
  curl --fail --silent --show-error --location --retry 3 \
    --output "$2" "$release_assets/$1"
}

install_client() (
  destination=$1
  system=$(uname -s)
  machine=$(uname -m)
  executable=netscale

  case "$system" in
    Linux) platform=linux ;;
    Darwin) platform=darwin ;;
    MINGW*|MSYS*)
      platform=windows
      machine=${PROCESSOR_ARCHITEW6432:-${PROCESSOR_ARCHITECTURE:-$machine}}
      executable=netscale.exe
      command -v powershell.exe >/dev/null || fail "Git Bash requires PowerShell to unpack the Windows release."
      ;;
    *) fail "Unsupported client operating system: $system." ;;
  esac

  case "$machine" in
    x86_64|amd64|AMD64) architecture=amd64 ;;
    aarch64|arm64|ARM64) architecture=arm64 ;;
    *) fail "Unsupported client architecture: $machine." ;;
  esac

  mkdir -p -- "$destination"
  destination=$(cd -- "$destination" && pwd)
  [[ ! -d "$destination/$executable" ]] || fail "$destination/$executable is a directory."
  work_dir=$(mktemp -d "$destination/.netscale-install.XXXXXX")
  trap 'rm -rf -- "$work_dir"' EXIT
  asset="netscale-$platform-$architecture"

  if [[ "$platform" == windows ]]; then
    [[ ! -d "$destination/wintun.dll" ]] || fail "$destination/wintun.dll is a directory."
    download "$asset.zip" "$work_dir/client.zip"
    (
      cd -- "$work_dir"
      powershell.exe -NoProfile -NonInteractive -Command \
        'Expand-Archive -LiteralPath "client.zip" -DestinationPath "."'
    )
    [[ -f "$work_dir/wintun.dll" ]] || fail "The Windows release is missing wintun.dll."
  else
    download "$asset.tar.gz" "$work_dir/client.tar.gz"
    tar -xzf "$work_dir/client.tar.gz" -C "$work_dir" ./netscale
  fi

  [[ -f "$work_dir/$executable" ]] || fail "The release is missing $executable."
  chmod 755 "$work_dir/$executable"
  if [[ "$platform" == windows ]]; then
    mv -f -- "$work_dir/wintun.dll" "$destination/wintun.dll"
  fi
  mv -f -- "$work_dir/$executable" "$destination/$executable"
  printf 'Installed %s\n' "$destination/$executable"
  printf 'Connect with %q up -control-url https://control.example.com\n' "$destination/$executable"
)

install_dashboard() (
  destination=$1
  docker compose version >/dev/null 2>&1 || fail "Install Docker with the Compose plugin to deploy the dashboard."

  mkdir -p -- "$destination"
  cd -- "$destination"
  mkdir -p data

  if [[ ! -e docker-compose.yaml ]]; then
    work_dir=$(mktemp -d .netscale-install.XXXXXX)
    trap 'rm -rf -- "$work_dir"' EXIT
    download docker-compose.yaml "$work_dir/docker-compose.yaml"
    mv -n -- "$work_dir/docker-compose.yaml" docker-compose.yaml
  fi

  if [[ ! -e data/.env ]]; then
    admin_token=$(od -An -N 32 -tx1 /dev/urandom | tr -d '[:space:]')
    (
      umask 077
      set -C
      printf 'ADMIN_TOKEN=%s\n' "$admin_token" > data/.env
    )
  fi

  docker compose -f docker-compose.yaml pull
  docker compose -f docker-compose.yaml up -d
  printf 'Dashboard deployed to %s\n' "$PWD"
  printf 'Service settings and the admin token are in %s/data/.env\n' "$PWD"
)

main() {
  if [[ ${1:-} == -h || ${1:-} == --help ]]; then
    usage
    return
  fi
  (( $# <= 2 )) || fail "Expected a component and an optional installation directory."
  command -v curl >/dev/null || fail "Install curl to download GitHub Release assets."

  case "${1:-client}" in
    client) install_client "${2:-$HOME/.local/bin}" ;;
    dashboard) install_dashboard "${2:-./netscale-dashboard}" ;;
    *) usage >&2; exit 1 ;;
  esac
}

main "$@"
