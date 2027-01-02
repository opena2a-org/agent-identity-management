#!/usr/bin/env bash
set -euo pipefail

# AIM Quickstart — one command to run the full stack
#
# Recommended (download, inspect, then run — no pipe to shell):
#   curl -sSLO https://raw.githubusercontent.com/opena2a-org/agent-identity-management/main/scripts/quickstart.sh
#   bash quickstart.sh --check  # optional prerequisite check
#   bash quickstart.sh
#
# We deliberately do NOT recommend piping a network download straight
# into a shell interpreter: a compromised or MITM-ed mirror could inject
# anything between the download and the interpreter, and there is no
# opportunity to inspect or checksum the payload first.

COMPOSE_URL="https://raw.githubusercontent.com/opena2a-org/agent-identity-management/main/docker-compose.quickstart.yml"
INSTALL_DIR="${AIM_DIR:-aim}"

info()  { printf '\033[1;34m[AIM]\033[0m %s\n' "$*"; }
error() { printf '\033[1;31m[AIM]\033[0m %s\n' "$*" >&2; exit 1; }

check_only=no
case "$#:${1:-}" in
  0:) ;;
  1:--check) check_only=yes ;;
  *) error "Usage: bash quickstart.sh [--check]" ;;
esac

# Compose names each volume <project>_<volume>. The project is
# COMPOSE_PROJECT_NAME when set, otherwise the install directory's base name,
# lower-cased, with every character outside [a-z0-9_-] dropped.
compose_project() {
  local name="${COMPOSE_PROJECT_NAME:-}"
  if [ -z "$name" ]; then
    if [ -d "$INSTALL_DIR" ]; then
      name=$(basename "$(cd "$INSTALL_DIR" && pwd)")
    else
      name=$(basename "$INSTALL_DIR")
    fi
  fi
  printf '%s' "$name" | tr '[:upper:]' '[:lower:]' | tr -cd 'a-z0-9_-' | sed 's/^[-_]*//'
}

# dotenv_value NAME FILE prints the last value FILE assigns to NAME, or nothing.
dotenv_value() {
  [ -f "$2" ] || return 0
  sed -n "s/^$1=//p" "$2" | tail -n 1
}

# --- Validate install directory ---
case "$INSTALL_DIR" in
  /*|*..*)  error "AIM_DIR must be a relative path without '..': $INSTALL_DIR" ;;
esac

# --- Pre-flight checks ---
for cmd in docker openssl curl; do
  command -v "$cmd" >/dev/null 2>&1 || error "Required command not found: $cmd. Install it and ensure it is on PATH."
done

docker info >/dev/null 2>&1 || error "Docker daemon is not running" \
  "or is unreachable. Start your Docker engine, inspect the selected context with 'docker context ls', and retry 'docker info'. Check any DOCKER_HOST or DOCKER_CONTEXT overrides."
docker compose version >/dev/null 2>&1 || error "Docker Compose is unavailable. Install or enable the Docker Compose plugin and verify with 'docker compose version'."

if [ "$check_only" = yes ]; then
  info "Prerequisite checks passed: Docker engine, Docker Compose, openssl and curl are available."
  exit 0
fi

# --- Setup directory ---
# first_install is yes only in a run that sets up the directory. It is set
# here, so a variable of the caller's environment cannot say so.
first_install=no
if [ -d "$INSTALL_DIR" ] && [ -f "$INSTALL_DIR/docker-compose.quickstart.yml" ]; then
  info "Existing installation found in ./$INSTALL_DIR"
  info "Starting services..."
  cd "$INSTALL_DIR"
  docker compose -f docker-compose.quickstart.yml up -d
else
  # --- Stop before writing anything if an earlier install's database remains ---
  # The postgres image applies POSTGRES_PASSWORD only to an empty data
  # directory, so the .env this run would generate cannot connect to a volume
  # an earlier install initialised. The volume is the user's data: never remove it.
  project=$(compose_project)
  pg_volume="${project}_postgres_data"
  if [ -n "$project" ] && docker volume inspect "$pg_volume" >/dev/null 2>&1; then
    old_volumes="$pg_volume"
    if docker volume inspect "${project}_redis_data" >/dev/null 2>&1; then
      old_volumes="$old_volumes ${project}_redis_data"
    fi
    old_containers=$(for v in $old_volumes; do
      docker ps -a --filter "volume=$v" --format '{{.Names}}' 2>/dev/null || true
    done | sort -u | tr '\n' ' ' | sed 's/ *$//')

    info "Found Docker volume $pg_volume, the database of an earlier AIM install."
    info "It accepts only the POSTGRES_PASSWORD from the .env of the install that created it,"
    info "so the new .env this run would generate cannot connect to it. Nothing has been changed."
    printf '\n'
    printf '  Keep the data:  put the earlier .env and docker-compose.quickstart.yml back in ./%s,\n' "$INSTALL_DIR"
    printf '                  then run this script again.\n'
    printf '\n'
    if [ -n "$old_containers" ]; then
      printf '  Start over:     docker rm -f %s\n' "$old_containers"
      printf '                  docker volume rm %s\n' "$old_volumes"
    else
      printf '  Start over:     docker volume rm %s\n' "$old_volumes"
    fi
    printf '                  then run this script again. This deletes every agent, user and event\n'
    printf '                  in that database.\n'
    printf '\n'
    error "Stopped before setting up ./$INSTALL_DIR."
  fi

  info "Setting up AIM in ./$INSTALL_DIR"
  first_install=yes
  mkdir -p "$INSTALL_DIR"
  cd "$INSTALL_DIR"

  # Download compose file
  curl -sSL "$COMPOSE_URL" -o docker-compose.quickstart.yml

  # Generate secrets into variables (avoids exposing values in process args)
  pg_pass=$(openssl rand -hex 16)
  redis_pass=$(openssl rand -hex 16)
  jwt_secret=$(openssl rand -hex 32)
  kv_key=$(openssl rand -base64 32)
  # ADMIN_PASSWORD seeds the first administrator. The backend refuses a seed
  # password without an upper-case letter, a lower-case letter, a digit and a
  # special character, and a random base64 string can lack any of them, so the
  # Aa1! suffix supplies one of each, as scripts/gen-dev-secrets.sh does.
  admin_pass="$(openssl rand -base64 24 | tr -d '=+/' | cut -c1-28)Aa1!"

  # Write .env from variables (restricted permissions). The host ports and the
  # container-name prefix are recorded with the compose file's defaults, so a
  # later `docker compose` in this directory keeps the ports this run chose.
  (umask 077 && printf 'POSTGRES_PASSWORD=%s\nREDIS_PASSWORD=%s\nJWT_SECRET=%s\nKEYVAULT_MASTER_KEY=%s\nADMIN_EMAIL=admin@opena2a.org\nADMIN_PASSWORD=%s\nAIM_PROJECT=%s\nAIM_POSTGRES_PORT=%s\nAIM_REDIS_PORT=%s\nAIM_BACKEND_PORT=%s\nAIM_FRONTEND_PORT=%s\n' \
    "$pg_pass" "$redis_pass" "$jwt_secret" "$kv_key" "$admin_pass" \
    "${AIM_PROJECT:-aim}" "${AIM_POSTGRES_PORT:-5432}" "${AIM_REDIS_PORT:-6379}" "${AIM_BACKEND_PORT:-8080}" "${AIM_FRONTEND_PORT:-3000}" > .env)
  if [ -n "${COMPOSE_PROJECT_NAME:-}" ]; then
    printf 'COMPOSE_PROJECT_NAME=%s\n' "$COMPOSE_PROJECT_NAME" >> .env
  fi

  info "Generated .env with random secrets"
  info "Pulling images and starting services..."
  docker compose -f docker-compose.quickstart.yml up -d
fi

# --- Host ports: the environment first, then this install's .env, then the defaults ---
backend_port="${AIM_BACKEND_PORT:-$(dotenv_value AIM_BACKEND_PORT .env)}"
backend_port="${backend_port:-8080}"
frontend_port="${AIM_FRONTEND_PORT:-$(dotenv_value AIM_FRONTEND_PORT .env)}"
frontend_port="${frontend_port:-3000}"

# --- Wait for backend health ---
# A first install waits twice: after its first start, and after the start that
# gives the server the demo enrolment rule.
wait_for_backend() {
  local retries=0 max_retries=30
  until curl -sf "http://localhost:$backend_port/health" >/dev/null 2>&1; do
    retries=$((retries + 1))
    if [ "$retries" -ge "$max_retries" ]; then
      printf '\033[1;31m[AIM]\033[0m %s\n' "Backend did not become healthy. Check logs: docker compose -f docker-compose.quickstart.yml logs backend" >&2
      printf '      %s\n' \
        'If the log shows "password authentication failed", the database volume was created' \
        'by an earlier install with a different POSTGRES_PASSWORD. List volumes: docker volume ls' >&2
      exit 1
    fi
    sleep 2
  done
}
info "Waiting for backend to be ready..."
wait_for_backend

# --- The first administrator ---
# The backend runs the ADMIN_PASSWORD seed at each start, before it answers
# /health. A seed it refuses is logged as "Failed to seed administrator from
# ADMIN_PASSWORD: <reason>" and the backend starts anyway, so read the outcome
# from its log. The last seed line there is from the latest start that logged one.
seed_line=$(docker compose -f docker-compose.quickstart.yml logs backend 2>/dev/null \
  | grep -E 'Seeded administrator |ADMIN_PASSWORD not applied|Failed to seed administrator from ADMIN_PASSWORD: ' \
  | tail -n 1) || true
case "$seed_line" in
  *'Failed to seed administrator from ADMIN_PASSWORD: '*)
    printf '\033[1;31m[AIM]\033[0m %s\n' "The backend did not create the administrator from ADMIN_EMAIL and ADMIN_PASSWORD in ./$INSTALL_DIR/.env:" >&2
    printf '        %s\n' "${seed_line#*Failed to seed administrator from ADMIN_PASSWORD: }" >&2
    case "$seed_line" in
      *'ADMIN_PASSWORD was not used to seed '*)
        printf '      %s\n' "Change ADMIN_PASSWORD in ./$INSTALL_DIR/.env so the backend accepts it, then run this script again." >&2 ;;
      *)
        printf '      %s\n' "Correct the cause above, restart the backend with" \
          "  cd $INSTALL_DIR && docker compose -f docker-compose.quickstart.yml restart backend" \
          'and run this script again.' >&2 ;;
    esac
    printf '      %s\n' "Backend log: cd $INSTALL_DIR && docker compose -f docker-compose.quickstart.yml logs backend" >&2
    exit 1 ;;
esac

# --- Enrol one demo agent (a first install only) ---
# The server can verify an agent with no person present: a workload sends a
# token its platform signed to POST /api/v1/workload/enroll, and a stored rule
# accepts it. A first install shows that once, through the real route.
# aim-enroll-demo, inside the backend container, makes a key pair for this
# install alone. Its public key set goes to .env as the rule the server writes
# at its next start; its private key stays in a variable of this script, is
# piped once to the program that signs one token with it, and is then dropped.
# It is never a file, an argument or a line of .env, and it is never printed,
# so after this run nothing can enrol through the rule.
#
# The demo never fails the install. An image from before the program leaves it
# out with one line. Any other step that fails prints one line that begins
# "Demo enrolment did not complete:", and the run goes on to the read-back.
# Only the health wait after the second start can stop the run, as the first
# one can. A run over an existing install enrols nothing and writes nothing.
demo_issuer="https://quickstart-demo.invalid"
demo_tenant_claim="tenant"
demo_tenant_value="quickstart-demo"
demo_line=""

# demo_incomplete WHAT ENV_WRITTEN [FILE]: the one line of a demo enrolment
# that did not complete. FILE holds the program's standard error.
demo_incomplete() {
  local words="" line
  if [ -n "${3:-}" ] && [ -f "$3" ]; then
    words=$(sed '/^[[:space:]]*$/d' "$3" | tail -n 3 | tr '\n' ' ' | sed 's/[[:space:]]*$//') || true
  fi
  line="Demo enrolment did not complete: $1."
  if [ -n "$words" ]; then
    line="$line It said: $words"
  fi
  line="$line Log of the stack: cd $INSTALL_DIR && docker compose -f docker-compose.quickstart.yml logs"
  if [ "$2" = yes ]; then
    line="$line The WORKLOAD_ENROLL lines are in $INSTALL_DIR/.env: to turn the demo rule off, remove them and run cd $INSTALL_DIR && docker compose -f docker-compose.quickstart.yml up -d"
  fi
  printf '\033[1;33m[AIM]\033[0m %s\n' "$line" >&2
}

enrol_demo_agent() {
  local rc=0 demo_err demo_keys demo_jwks demo_private demo_out

  # a. Does this image have the program?
  docker compose -f docker-compose.quickstart.yml exec -T backend sh -c 'test -x ./aim-enroll-demo' </dev/null >/dev/null 2>&1 || rc=$?
  if [ "$rc" -eq 1 ]; then
    info "This backend image has no aim-enroll-demo: the demo enrolment is left out. Pull the current image to see it."
    return 0
  fi
  if [ "$rc" -ne 0 ]; then
    demo_incomplete "the backend container could not be asked for aim-enroll-demo (exit $rc)" no
    return 0
  fi

  # b. A key pair for this install: line 1 is the public key set, the rest is
  #    the private key.
  demo_err=$(t=${TMPDIR:-/tmp}; mktemp "${t%/}/aim-quickstart.XXXXXX") || { demo_incomplete "no temporary file could be made" no; return 0; }
  demo_keys=$(docker compose -f docker-compose.quickstart.yml exec -T backend ./aim-enroll-demo keys </dev/null 2>"$demo_err") || rc=$?
  demo_jwks=${demo_keys%%$'\n'*}
  demo_private=""
  case "$demo_keys" in
    *$'\n'*) demo_private=${demo_keys#*$'\n'} ;;
  esac
  unset demo_keys
  case "$demo_jwks" in
    '{"keys":['*) ;;
    *) demo_jwks="" ;;
  esac
  case "$demo_jwks" in
    *"'"*) demo_jwks="" ;;
  esac
  if [ "$rc" -ne 0 ] || [ -z "$demo_jwks" ] || [ -z "$demo_private" ]; then
    unset demo_private
    demo_incomplete "aim-enroll-demo keys gave no key set and private key (exit $rc)" no "$demo_err"
    rm -f "$demo_err"
    return 0
  fi

  # c. The rule, for the server to write at its next start. The audience is
  #    this install's API address. No capability is granted.
  {
    printf 'WORKLOAD_ENROLL_AUDIENCE=http://localhost:%s\n' "$backend_port"
    printf 'WORKLOAD_ENROLL_RULE_ISSUER=%s\n' "$demo_issuer"
    printf 'WORKLOAD_ENROLL_RULE_TENANT_CLAIM=%s\n' "$demo_tenant_claim"
    printf 'WORKLOAD_ENROLL_RULE_TENANT_VALUE=%s\n' "$demo_tenant_value"
    printf "WORKLOAD_ENROLL_RULE_JWKS='%s'\n" "$demo_jwks"
  } >> .env || rc=$?
  if [ "$rc" -ne 0 ]; then
    unset demo_private
    rm -f "$demo_err"
    demo_incomplete "the rule could not be written to $INSTALL_DIR/.env" yes
    return 0
  fi

  # d. Start again, so the server reads the rule, and wait for it again.
  info "Starting the backend again with the demo enrolment rule..."
  docker compose -f docker-compose.quickstart.yml up -d || rc=$?
  if [ "$rc" -ne 0 ]; then
    unset demo_private
    rm -f "$demo_err"
    demo_incomplete "the second start failed (exit $rc), see its output above" yes
    wait_for_backend
    return 0
  fi
  wait_for_backend

  # e. Enrol: the private key goes to the program on standard input, once.
  demo_out=$(set +o pipefail
    printf '%s\n' "$demo_private" | docker compose -f docker-compose.quickstart.yml exec -T backend ./aim-enroll-demo enrol \
      -audience "http://localhost:$backend_port" -issuer "$demo_issuer" \
      -tenant-claim "$demo_tenant_claim" -tenant-value "$demo_tenant_value" \
      "http://localhost:$issuer_port" 2>"$demo_err") || rc=$?
  unset demo_private
  demo_line=$(printf '%s\n' "$demo_out" | grep -E '^Demo agent enrolled at .*, status [^ ]+\.$' | tail -n 1) || true
  if [ "$rc" -ne 0 ] || [ -z "$demo_line" ]; then
    demo_line=""
    demo_incomplete "aim-enroll-demo enrol did not enrol the demo agent (exit $rc)" yes "$demo_err"
  fi
  rm -f "$demo_err"
}

# The port the server listens on inside the backend container (the container
# side of the backend's port in docker-compose.quickstart.yml).
issuer_port=8080
if [ "$first_install" = yes ]; then
  enrol_demo_agent
fi

# --- Read back what the issuer publishes ---
# aim-issuer-check runs inside the backend container, against the server just
# started, at the port the server listens on there (the container side of the
# backend's port in docker-compose.quickstart.yml). It reads the issuer's
# discovery document (/.well-known/atp) and the signed revocation list the
# document names, and checks the list's signature with the code the server's
# own list client uses. The "Issuer ready" line printed at the end is that
# program's line: it is printed only from this read-back.
info "Reading back the issuer's discovery document and signed revocation list..."
issuer_err=$(t=${TMPDIR:-/tmp}; mktemp "${t%/}/aim-quickstart.XXXXXX")
issuer_rc=0
issuer_out=$(docker compose -f docker-compose.quickstart.yml exec -T backend ./aim-issuer-check "http://localhost:$issuer_port" 2>"$issuer_err") || issuer_rc=$?
issuer_line=$(printf '%s\n' "$issuer_out" | grep -E '^Issuer ready at .* read back and consistent\.$' | tail -n 1) || true
if [ "$issuer_rc" -ne 0 ] || [ -z "$issuer_line" ]; then
  printf '\033[1;31m[AIM]\033[0m %s\n' "The read-back of the issuer's discovery document and signed revocation list failed (exit $issuer_rc):" >&2
  { printf '%s\n' "$issuer_out"; cat "$issuer_err"; } | sed '/^[[:space:]]*$/d' | tail -n 5 | sed 's/^/        /' >&2
  printf '      %s\n' \
    "Run it again: cd $INSTALL_DIR && docker compose -f docker-compose.quickstart.yml exec -T backend ./aim-issuer-check http://localhost:$issuer_port" \
    "Backend log:  cd $INSTALL_DIR && docker compose -f docker-compose.quickstart.yml logs backend" \
    'A backend image from before this check has no aim-issuer-check: pull the current image.' >&2
  rm -f "$issuer_err"
  exit 1
fi
rm -f "$issuer_err"

# --- Done ---
printf '\n'
info "AIM is running!"
printf '\n'
printf '  Dashboard:  \033[1;32mhttp://localhost:%s\033[0m\n' "$frontend_port"
printf '  API:        \033[1;32mhttp://localhost:%s\033[0m\n' "$backend_port"
if [ -n "${admin_pass:-}" ]; then
  printf '  Login:      admin@opena2a.org / %s\n' "$admin_pass"
  printf '              (change this password on first login)\n'
else
  printf '  Login:      credentials from initial setup (see .env)\n'
fi
printf '\n'
printf '  Stop:       cd %s && docker compose -f docker-compose.quickstart.yml stop\n' "$INSTALL_DIR"
printf '  Logs:       cd %s && docker compose -f docker-compose.quickstart.yml logs -f\n' "$INSTALL_DIR"
printf '\n'
if [ -n "$demo_line" ]; then
  info "$demo_line"
  printf '      %s\n' "This agent was enrolled by a demo rule made for this install. The rule's signing key and the agent's key were not kept, so nothing else can enrol through it. To turn it off, remove the WORKLOAD_ENROLL lines from $INSTALL_DIR/.env and start again."
  printf '\n'
fi
info "$issuer_line"
if [ "$backend_port" != "$issuer_port" ]; then
  printf '      %s\n' "(read inside the backend container, where the server listens on port $issuer_port; on this machine it is port $backend_port)"
fi
