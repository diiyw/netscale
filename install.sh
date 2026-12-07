#!/usr/bin/env bash
set -euo pipefail

release_repo=diiyw/netscale
release_assets="https://github.com/$release_repo/releases/latest/download"
interactive=false
https_domain='^https://([a-zA-Z0-9-]+(\.[a-zA-Z0-9-]+)+)/?$'

usage() {
  printf 'Usage: %s\n' 'install.sh [client|dashboard] [directory]'
  printf '%s\n' '  Run without arguments in a terminal for the interactive installer.'
  printf '%s\n' '  client     Install netscale to ~/.local/bin by default.'
  printf '%s\n' '  dashboard  Deploy netscale-dashboard to ./netscale-dashboard by default.'
}

fail() {
  printf 'netscale installer: %s\n' "$*" >&2
  exit 1
}

download() {
  if command -v gh >/dev/null && gh auth token --hostname github.com >/dev/null 2>&1; then
    gh release download --repo "$release_repo" --pattern "$1" --output "$2"
    return
  fi

  curl --fail --silent --show-error --location --retry 3 \
    --output "$2" "$release_assets/$1" ||
    fail "Could not download $1. For private releases, run gh auth login --hostname github.com and try again."
}

ask() {
  printf '%s' "$1" >&3
  IFS= read -r reply <&3 || fail "Input closed."
}

ask_url() {
  local url_pattern='^https?://([A-Za-z0-9._-]+|\[[0-9a-fA-F:]+\])(:[0-9]+)?/?$'
  while :; do
    ask "$1"
    if [[ -z $reply || $reply =~ $url_pattern ]]; then
      return
    fi
    printf '%s\n' 'Enter an HTTP or HTTPS address without a path.' >&3
  done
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
  rm -rf -- "$work_dir"
  trap - EXIT
  printf 'Installed %s\n' "$destination/$executable"
  if "$interactive"; then
    ask_url 'Control server URL (Enter to finish without connecting): '
    if [[ -n $reply ]]; then
      "$destination/$executable" up -control-url "$reply" <&3
      return
    fi
  fi
  printf 'Connect with %q up -control-url https://control.example.com\n' "$destination/$executable"
)

configure_dashboard() {
  local public_url= auto_https=false admin_token
  if "$interactive"; then
    ask_url 'Dashboard public URL (Enter for local use): '
    public_url=$reply
    if [[ $public_url =~ $https_domain ]]; then
      ask 'Set up HTTPS with Caddy? Requires DNS and free TCP ports 80/443 [Y/n]: '
      if [[ -z $reply || $reply == [Yy] || $reply == [Yy][Ee][Ss] ]]; then
        auto_https=true
      fi
    fi
  fi

  admin_token=$(od -An -N 32 -tx1 /dev/urandom | tr -d '[:space:]')
  (
    umask 077
    printf '# NETSCALE_AUTO_HTTPS=%s\nADMIN_TOKEN=%s\nPUBLIC_URL=%s\n' \
      "$auto_https" "$admin_token" "$public_url" > "$work_dir/env"
  )
  mv -n -- "$work_dir/env" data/.env
}

configure_https() {
  local domain
  [[ ! -e docker-compose.https.yaml ]] || return 0
  grep -qx '# NETSCALE_AUTO_HTTPS=true' data/.env || return 0
  [[ $public_url =~ $https_domain ]] || fail "Automatic HTTPS requires an HTTPS domain in data/.env."
  domain=${BASH_REMATCH[1]}
  cat > "$work_dir/docker-compose.https.yaml" <<EOF
services:
  caddy:
    image: caddy:2-alpine
    restart: unless-stopped
    command: ["caddy", "reverse-proxy", "--from", "https://$domain", "--to", "netscale-dashboard:8787"]
    ports:
      - "80:80"
      - "443:443"
    volumes:
      - ./data/caddy:/data
EOF
  mv -n -- "$work_dir/docker-compose.https.yaml" docker-compose.https.yaml
}

pull_dashboard() {
  local registry_user
  printf '%s\n' 'Pulling container images...'
  if "${compose[@]}" pull 2>"$work_dir/pull.log"; then
    return
  fi
  cat "$work_dir/pull.log" >&2
  if ! grep -Eiq 'ghcr\.io.*denied|pull access denied|unauthorized|authentication required' "$work_dir/pull.log"; then
    return 1
  fi
  if ! "$interactive"; then
    fail "If the GHCR image is private, run docker login ghcr.io and try again."
  fi

  ask 'GitHub username for GHCR (Enter to exit): '
  registry_user=$reply
  [[ -n $registry_user ]] || fail "Image pull requires registry access."
  printf '%s\n' 'At the Docker password prompt, enter a GitHub classic token with read:packages.' >&3
  docker login ghcr.io --username "$registry_user" <&3 >&3
  "${compose[@]}" pull
}

offer_initial_network() {
  local local_url=$1 admin_token networks cidr response invite_code
  admin_token=$("${compose[@]}" exec -T netscale-dashboard sh -c 'printf "%s" "$ADMIN_TOKEN"')
  [[ -n $admin_token ]] || return 0
  networks=$(curl -fsS --noproxy '*' --max-time 5 --header @- "$local_url/v1/admin/networks" \
    <<< "Authorization: Bearer $admin_token")
  [[ $networks == '{"networks":[]}' ]] || return 0

  while :; do
    ask 'Initial network CIDR [10.88.0.0/24] (type - to skip): '
    cidr=${reply:-10.88.0.0/24}
    [[ $cidr != - ]] || return 0
    if [[ $cidr =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}/[0-9]{1,2}$ ]] &&
      response=$(curl -fsS --noproxy '*' --max-time 5 --header @- -H 'Content-Type: application/json' \
        -d "{\"name\":\"netscale\",\"cidr\":\"$cidr\"}" "$local_url/v1/admin/networks" \
        <<< "Authorization: Bearer $admin_token"); then
      invite_code=$(sed -nE 's/.*"invite_code":"([A-Za-z0-9_.-]+)".*/\1/p' <<< "$response")
      printf 'Device invite code: %s\n' "${invite_code:-$response}"
      return
    fi
    printf '%s\n' 'Could not create the network. Enter a valid IPv4 CIDR or type - to skip.' >&3
  done
}

install_dashboard() (
  destination=$1
  compose=(docker compose -f docker-compose.yaml)
  docker compose version >/dev/null 2>&1 || fail "Install Docker with the Compose plugin to deploy the dashboard."

  mkdir -p -- "$destination"
  cd -- "$destination"
  mkdir -p data
  work_dir=$(mktemp -d .netscale-install.XXXXXX)
  trap 'rm -rf -- "$work_dir"' EXIT

  if [[ ! -e docker-compose.yaml ]]; then
    download docker-compose.yaml "$work_dir/docker-compose.yaml"
    mv -n -- "$work_dir/docker-compose.yaml" docker-compose.yaml
  fi

  if [[ ! -e data/.env ]]; then
    configure_dashboard
  fi
  public_url=$(sed -n 's/^PUBLIC_URL=//p' data/.env)
  configure_https

  if [[ -f docker-compose.https.yaml ]]; then
    compose+=(-f docker-compose.https.yaml)
  fi
  pull_dashboard
  "${compose[@]}" up -d
  if "$interactive"; then
    address=$("${compose[@]}" port netscale-dashboard 8787)
    local_url="http://$address"
    curl -fsS --noproxy '*' --max-time 5 --retry 5 --retry-connrefused "$local_url/v1/health" >/dev/null ||
      fail "Dashboard did not pass its health check. Run docker compose logs netscale-dashboard in $PWD."
    printf 'Control server URL: %s\n' "${public_url:-$local_url}"
    offer_initial_network "$local_url"
  fi
  printf 'Dashboard deployed to %s\n' "$PWD"
  printf 'Service settings and the admin token are in %s/data/.env\n' "$PWD"
)

choose_component() {
  printf '%s\n' 'netscale installer' '  1) Deploy or update Dashboard' '  2) Install or update client' '  0) Exit' >&3
  while :; do
    ask 'Select [1/2/0]: '
    case "$reply" in
      1) component=dashboard; return ;;
      2) component=client; return ;;
      0) exit 0 ;;
    esac
  done
}

main() {
  local component destination default_dir reply
  if [[ ${1:-} == -h || ${1:-} == --help ]]; then
    usage
    return
  fi
  (( $# <= 2 )) || fail "Expected a component and an optional installation directory."

  component=${1:-client}
  if (( $# == 0 )) && { exec 3<>/dev/tty; } 2>/dev/null; then
    interactive=true
    choose_component
  fi

  case "$component" in
    client) default_dir="$HOME/.local/bin" ;;
    dashboard) default_dir=./netscale-dashboard ;;
    *) usage >&2; exit 1 ;;
  esac
  destination=${2:-$default_dir}
  if "$interactive"; then
    ask "Install directory [$default_dir]: "
    destination=${reply:-$default_dir}
  fi
  if [[ $destination == '~/'* ]]; then
    destination="$HOME/${destination#\~/}"
  fi
  command -v curl >/dev/null || fail "Install curl to download releases and check Dashboard health."

  case "$component" in
    client) install_client "$destination" ;;
    dashboard) install_dashboard "$destination" ;;
  esac
}

main "$@"
