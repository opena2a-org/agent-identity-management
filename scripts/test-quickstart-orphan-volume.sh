#!/usr/bin/env bash
# test-quickstart-orphan-volume.sh -- quickstart.sh must stop, before writing
# anything, when the database volume of an earlier install is still present.
#
# The postgres image applies POSTGRES_PASSWORD only to an empty data directory.
# A user who deletes the install directory and runs the quickstart again gets a
# freshly generated .env whose password the old, already-initialised volume
# rejects, and the run ends in the health-check timeout with no cause given.
#
# docker and curl are replaced by stubs on PATH, so this runs without a Docker
# daemon or network. The stubs log every invocation; the assertions read that
# log to prove what the script did and did not run.
#
# Refusal cases are paired with controls that MUST proceed: "the script stops"
# alone is also satisfied by a script that always stops.
#
# Usage: ./scripts/test-quickstart-orphan-volume.sh
#        QUICKSTART=/path/to/quickstart.sh ./scripts/test-quickstart-orphan-volume.sh

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
QUICKSTART="${QUICKSTART:-$SCRIPT_DIR/quickstart.sh}"

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

BIN="$WORK/bin"
mkdir -p "$BIN"

# docker stub: volumes in STUB_VOLUMES exist; STUB_CONTAINERS holds
# <volume>:<container> pairs for containers that mount a volume. A compose
# call also logs the quick-start variables it was started with.
cat > "$BIN/docker" <<'STUB'
#!/usr/bin/env bash
printf 'docker %s\n' "$*" >> "$STUB_LOG"
case "${1:-}" in
  info) [ "${STUB_DOCKER_DOWN:-no}" != yes ]; exit $? ;;
  volume)
    [ "${2:-}" = inspect ] || exit 1
    for v in ${STUB_VOLUMES:-}; do [ "$v" = "${3:-}" ] && exit 0; done
    exit 1 ;;
  ps)
    vol=""
    for a in "$@"; do case "$a" in volume=*) vol=${a#volume=} ;; esac; done
    for pair in ${STUB_CONTAINERS:-}; do
      [ "${pair%%:*}" = "$vol" ] && printf '%s\n' "${pair#*:}"
    done
    exit 0 ;;
  compose)
    if [ "${STUB_COMPOSE_MISSING:-no}" = yes ]; then
      echo "docker: unknown command: docker compose" >&2
      exit 1
    fi
    [ "${2:-}" != version ] || exit 0
    printf 'compose started with AIM_PROJECT=%s AIM_BACKEND_PORT=%s AIM_FRONTEND_PORT=%s\n' \
      "${AIM_PROJECT:-}" "${AIM_BACKEND_PORT:-}" "${AIM_FRONTEND_PORT:-}" >> "$STUB_LOG"
    # The issuer read-back: aim-issuer-check's line on stdout and exit 0, its
    # refusal on stderr and exit 1 with STUB_ISSUER=refused, and exit 0 with no
    # line with STUB_ISSUER=silent.
    case " $* " in
      *' exec '*' ./aim-issuer-check '*)
        case "${STUB_ISSUER:-ready}" in
          ready)
            printf 'Issuer ready at http://localhost:8080: 1 key published, revocation list signed, 0 entries, read back and consistent.\n' ;;
          refused)
            printf 'issuer-check: the revocation list at http://localhost:8080/.well-known/atp/revocations was refused: revocation list signature: the list carries no signature\n' >&2
            exit 1 ;;
        esac ;;
      # The demo enrolment of a first install, three calls. STUB_DEMO=absent is
      # an image without aim-enroll-demo: the question exits 1. With
      # STUB_DEMO=nokeys the keys mode fails and prints no key set. Otherwise
      # it prints a placeholder key set on line 1 and two marked lines in place
      # of the private key. The enrol mode reads standard input and logs
      # whether the marked lines arrived there, never the lines themselves;
      # with STUB_DEMO=refused it then fails as a refused enrolment does.
      *' exec '*' sh -c test -x ./aim-enroll-demo '*)
        [ "${STUB_DEMO:-ready}" != absent ] || exit 1 ;;
      *' exec '*' ./aim-enroll-demo keys '*)
        if [ "${STUB_DEMO:-ready}" = nokeys ]; then
          printf 'enroll-demo: no key pair was made\n' >&2
          exit 1
        fi
        printf '{"keys":[{"kty":"EC","crv":"P-256","kid":"FAKE","x":"FAKE","y":"FAKE"}]}\n%s line 1\n%s line 2\n' "$STUB_KEY_MARKER" "$STUB_KEY_MARKER" ;;
      *' exec '*' ./aim-enroll-demo enrol '*)
        given=$(cat)
        if [ "$given" != "$STUB_KEY_MARKER line 1"$'\n'"$STUB_KEY_MARKER line 2" ]; then
          printf 'demo enrol: standard input did not carry the private key\n' >> "$STUB_LOG"
          printf 'enroll-demo: standard input: it holds no PEM private key; pipe the private key that keys printed\n' >&2
          exit 2
        fi
        printf 'demo enrol: standard input carried the private key\n' >> "$STUB_LOG"
        if [ "${STUB_DEMO:-ready}" = refused ]; then
          printf 'enroll-demo: the server at http://localhost:8080 refused the enrolment: it answered 403, reason tenant\n' >&2
          exit 1
        fi
        printf 'Demo agent enrolled at http://localhost:8080: quickstart-demo-agent, did:aip:aim_00000000-0000-4000-8000-000000000001, status verified.\n' ;;
    esac
    exit 0 ;;
esac
exit 1
STUB

# curl stub: a download (-o FILE) writes a placeholder; the health probe
# succeeds unless STUB_HEALTH=down, or, with STUB_HEALTH=first-start-only, once
# the stack was started a second time.
cat > "$BIN/curl" <<'STUB'
#!/usr/bin/env bash
printf 'curl %s\n' "$*" >> "$STUB_LOG"
out="" prev=""
for a in "$@"; do [ "$prev" = "-o" ] && out=$a; prev=$a; done
if [ -n "$out" ]; then printf 'services: {}\n' > "$out"; exit 0; fi
if [ "${STUB_HEALTH:-up}" = first-start-only ]; then
  [ "$(grep -c -x -F -- 'docker compose -f docker-compose.quickstart.yml up -d' "$STUB_LOG")" -lt 2 ]
  exit
fi
[ "${STUB_HEALTH:-up}" = up ]
STUB

# sleep stub: keeps the 30-try health loop instant.
printf '#!/usr/bin/env bash\nexit 0\n' > "$BIN/sleep"
chmod +x "$BIN/docker" "$BIN/curl" "$BIN/sleep"

# What the docker stub prints in place of the demo rule's private key. It is
# not a key: the cases below look for it where a private key must never be.
KEY_MARKER="FAKE-PLACEHOLDER-DEMO-SIGNING-KEY"

FAILURES=0
fail() { echo "  FAIL: $*"; FAILURES=$((FAILURES + 1)); }
pass() { echo "  ok:   $*"; }

# run_case NAME [VAR=value ...] -- runs quickstart.sh in a fresh directory
# with a clean environment and an optional SCRIPT_ARG. Sets CASE_DIR, CASE_OUT,
# CASE_LOG and CASE_RC.
run_case() {
  local name="$1"; shift
  CASE_DIR="$WORK/$name"
  CASE_OUT="$WORK/$name.out"
  CASE_LOG="$WORK/$name.log"
  mkdir -p "$CASE_DIR"
  : > "$CASE_LOG"
  if [ -n "${PREPARE:-}" ]; then (cd "$CASE_DIR" && eval "$PREPARE"); fi
  set +e
  (cd "$CASE_DIR" && env -i PATH="$BIN:$PATH" HOME="$WORK" STUB_LOG="$CASE_LOG" STUB_KEY_MARKER="$KEY_MARKER" "$@" \
    bash "$QUICKSTART" ${SCRIPT_ARG:+"$SCRIPT_ARG"} > "$CASE_OUT" 2>&1)
  CASE_RC=$?
  set -e
  echo "-- $name (exit $CASE_RC)"
}

expect_rc()       { if [ "$CASE_RC" -eq "$1" ]; then pass "exits $1"; else fail "exits $CASE_RC, want $1"; fi; }
expect_out()      { if grep -q -F -- "$1" "$CASE_OUT"; then pass "prints: $1"; else fail "output lacks: $1"; fi; }
expect_no_out()   { if grep -q -F -- "$1" "$CASE_OUT"; then fail "output has: $1"; else pass "does not print: $1"; fi; }
expect_ran()      { if grep -q -F -- "$1" "$CASE_LOG"; then pass "ran: $1"; else fail "did not run: $1"; fi; }
expect_not_ran()  { if grep -q -F -- "$1" "$CASE_LOG"; then fail "ran: $1"; else pass "did not run: $1"; fi; }
expect_no_path()  { if [ ! -e "$CASE_DIR/$1" ]; then pass "no $1 created"; else fail "$1 was created"; fi; }
dump()            { [ "$CASE_RC" -eq "$1" ] || sed 's/^/    | /' "$CASE_OUT"; }

echo "== quickstart.sh read-only prerequisite check =="

# Restrict PATH to the prerequisite commands and bash so a missing executable
# cannot be supplied by the host. Log any attempt to generate credentials.
CHECK_BIN="$WORK/check-bin"
mkdir "$CHECK_BIN"
ln -s "$(command -v bash)" "$CHECK_BIN/bash"
ln -s "$BIN/docker" "$CHECK_BIN/docker"
ln -s "$BIN/curl" "$CHECK_BIN/curl"
cat > "$CHECK_BIN/openssl" <<'STUB'
#!/usr/bin/env bash
printf 'openssl %s\n' "$*" >> "$STUB_LOG"
exit 1
STUB
chmod +x "$CHECK_BIN/openssl"

expect_check_read_only() {
  expect_not_ran "curl"
  expect_not_ran "openssl"
  expect_not_ran "docker volume"
  expect_not_ran "docker compose -f"
  expect_no_out "AIM is running!"
}

PREPARE="" SCRIPT_ARG=--check run_case check-ready PATH="$CHECK_BIN"
expect_rc 0
expect_out "Prerequisite checks passed"
if [ "$(cat "$CASE_LOG")" = $'docker info\ndocker compose version' ]; then pass "only probes engine and Compose"; else fail "unexpected check calls"; fi
expect_no_path aim
expect_check_read_only

PREPARE="" SCRIPT_ARG=--check run_case check-daemon-down PATH="$CHECK_BIN" STUB_DOCKER_DOWN=yes
expect_rc 1
expect_out "Docker daemon is not running"
expect_out "docker context ls"
expect_not_ran "docker compose version"
expect_no_path aim
expect_check_read_only

PREPARE="" SCRIPT_ARG=--check run_case check-compose-missing PATH="$CHECK_BIN" STUB_COMPOSE_MISSING=yes
expect_rc 1
expect_out "Docker Compose is unavailable"
expect_out "docker compose version"
expect_no_path aim
expect_check_read_only

for missing in docker openssl curl; do
  missing_bin="$WORK/check-without-$missing"
  mkdir "$missing_bin"
  for required in bash docker openssl curl; do
    [ "$required" = "$missing" ] || ln -s "$CHECK_BIN/$required" "$missing_bin/$required"
  done
  PREPARE="" SCRIPT_ARG=--check run_case "check-missing-$missing" PATH="$missing_bin"
  expect_rc 1
  expect_out "Required command not found: $missing"
  expect_no_path aim
  expect_not_ran "docker info"
  expect_check_read_only
done

PREPARE="mkdir aim && printf 'services: {}\n' > aim/docker-compose.quickstart.yml && printf 'POSTGRES_PASSWORD=earlier\n' > aim/.env" \
  SCRIPT_ARG=--check run_case check-existing PATH="$CHECK_BIN" STUB_VOLUMES=aim_postgres_data
expect_rc 0
expect_out "Prerequisite checks passed"
if [ "$(cat "$CASE_DIR/aim/.env")" = "POSTGRES_PASSWORD=earlier" ]; then pass ".env unchanged"; else fail ".env was rewritten"; fi
if [ "$(cat "$CASE_DIR/aim/docker-compose.quickstart.yml")" = "services: {}" ]; then pass "compose file unchanged"; else fail "compose file was rewritten"; fi
expect_check_read_only

PREPARE="" SCRIPT_ARG=--unknown run_case invalid-option PATH="$CHECK_BIN"
expect_rc 1
expect_out "Usage: bash quickstart.sh [--check]"
expect_no_path aim
expect_not_ran "docker info"
expect_check_read_only

echo "== quickstart.sh and a database volume left by an earlier install =="

# A reachable engine can still lack the Compose plugin.
PREPARE="" run_case missing-compose STUB_COMPOSE_MISSING=yes
expect_rc 1
expect_out "Docker Compose is unavailable"
expect_out "docker compose version"
expect_ran "docker info"
expect_ran "docker compose version"
if [ "$(head -n 2 "$CASE_LOG")" = $'docker info\ndocker compose version' ]; then pass "checks Compose immediately after the engine"; else fail "Compose check did not immediately follow the engine check"; fi
expect_not_ran "docker volume inspect"
expect_no_path aim
expect_not_ran "curl"
expect_not_ran "docker compose -f"

# An existing installation also needs Compose, and its files must stay intact.
PREPARE="mkdir aim && printf 'services: {}\n' > aim/docker-compose.quickstart.yml && printf 'POSTGRES_PASSWORD=earlier\n' > aim/.env" \
  run_case existing-missing-compose STUB_COMPOSE_MISSING=yes
expect_rc 1
expect_out "docker compose version"
expect_not_ran "docker compose -f"
expect_not_ran "curl"
if [ "$(cat "$CASE_DIR/aim/.env")" = "POSTGRES_PASSWORD=earlier" ]; then pass ".env unchanged"; else fail ".env was rewritten"; fi
if [ "$(cat "$CASE_DIR/aim/docker-compose.quickstart.yml")" = "services: {}" ]; then pass "compose file unchanged"; else fail "compose file was rewritten"; fi

# The daemon check still takes precedence over the Compose check.
PREPARE="" run_case daemon-down STUB_DOCKER_DOWN=yes
expect_rc 1
expect_out "Docker daemon is not running"
expect_not_ran "docker compose version"
expect_no_path aim
expect_not_ran "curl"

# 1. Install directory deleted, both volumes remain.
PREPARE="" run_case deleted-dir STUB_VOLUMES="aim_postgres_data aim_redis_data"
expect_rc 1
expect_no_path aim
expect_not_ran "docker compose -f"
expect_not_ran "curl"
expect_not_ran "docker volume rm"
expect_out "aim_postgres_data"
expect_out "put the earlier .env and docker-compose.quickstart.yml back in ./aim"
expect_out "docker volume rm aim_postgres_data aim_redis_data"
expect_out "deletes every agent, user and event"
expect_no_out "docker rm -f"

# 2. Control: no earlier volume, so a first run proceeds.
PREPARE="" run_case fresh STUB_VOLUMES=""
expect_rc 0; dump 0
expect_ran "docker compose version"
expect_ran "docker volume inspect aim_postgres_data"
expect_ran "docker compose -f docker-compose.quickstart.yml up -d"
if [ -f "$CASE_DIR/aim/.env" ]; then pass ".env written"; else fail ".env not written"; fi

# 3. Control: an existing install owns its volume and must start as before.
PREPARE="mkdir aim && printf 'services: {}\n' > aim/docker-compose.quickstart.yml" \
  run_case existing STUB_VOLUMES="aim_postgres_data aim_redis_data"
expect_rc 0; dump 0
expect_not_ran "docker volume inspect"
expect_ran "docker compose -f docker-compose.quickstart.yml up -d"

# 4. Compose file deleted, earlier .env kept: the .env must not be overwritten.
PREPARE="mkdir aim && printf 'POSTGRES_PASSWORD=earlier\n' > aim/.env" \
  run_case compose-file-deleted STUB_VOLUMES="aim_postgres_data"
expect_rc 1
if [ "$(cat "$CASE_DIR/aim/.env")" = "POSTGRES_PASSWORD=earlier" ]; then pass ".env unchanged"; else fail ".env was rewritten"; fi
expect_no_path aim/docker-compose.quickstart.yml
expect_not_ran "docker compose -f"

# 5. The probed name follows Compose's default project name for AIM_DIR.
PREPARE="" run_case custom-dir AIM_DIR="Lab/My.AIM" STUB_VOLUMES="myaim_postgres_data"
expect_rc 1
expect_out "myaim_postgres_data"
expect_no_path Lab
PREPARE="" run_case custom-dir-control AIM_DIR="Lab/My.AIM" STUB_VOLUMES="aim_postgres_data"
expect_rc 0; dump 0
expect_ran "docker volume inspect myaim_postgres_data"

# 6. COMPOSE_PROJECT_NAME, when set, names the project instead.
PREPARE="" run_case project-env COMPOSE_PROJECT_NAME="stack" STUB_VOLUMES="stack_postgres_data"
expect_rc 1
expect_out "stack_postgres_data"

# 7. Only the database volume remains, and an earlier container still mounts it:
#    the start-over commands name exactly what exists, container first.
PREPARE="" run_case container-attached STUB_VOLUMES="aim_postgres_data" STUB_CONTAINERS="aim_postgres_data:aim-postgres"
expect_rc 1
expect_out "docker rm -f aim-postgres"
expect_out "docker volume rm aim_postgres_data"
expect_no_out "aim_redis_data"
expect_not_ran "docker rm"

# 8. The health timeout names the inspect step for a volume the probe missed.
PREPARE="" run_case health-timeout STUB_VOLUMES="" STUB_HEALTH="down"
expect_rc 1
expect_out "Backend did not become healthy"
expect_out "docker volume ls"

echo
echo "== quickstart.sh host ports and container-name prefix from the environment =="

# 9. A first run takes the host ports and AIM_PROJECT from the environment:
#    the health probe and the printed URLs use them, and .env records them so a
#    later `docker compose` in the directory keeps the same ports.
PREPARE="" run_case ports-env STUB_VOLUMES="" AIM_BACKEND_PORT=18080 AIM_FRONTEND_PORT=13000 AIM_POSTGRES_PORT=15432 AIM_REDIS_PORT=16379 AIM_PROJECT=lab
expect_rc 0; dump 0
expect_ran "curl -sf http://localhost:18080/health"
expect_not_ran "curl -sf http://localhost:8080/health"
expect_out "http://localhost:13000"
expect_out "http://localhost:18080"
for line in AIM_PROJECT=lab AIM_POSTGRES_PORT=15432 AIM_REDIS_PORT=16379 AIM_BACKEND_PORT=18080 AIM_FRONTEND_PORT=13000; do
  if grep -q -x -F -- "$line" "$CASE_DIR/aim/.env"; then pass ".env records $line"; else fail ".env lacks $line"; fi
done
if grep -q '^COMPOSE_PROJECT_NAME=' "$CASE_DIR/aim/.env"; then fail ".env records a COMPOSE_PROJECT_NAME that was not set"; else pass ".env records no COMPOSE_PROJECT_NAME"; fi

# 10. Control: with nothing set, a first run records the defaults and probes 8080.
PREPARE="" run_case ports-default STUB_VOLUMES=""
expect_rc 0; dump 0
expect_ran "curl -sf http://localhost:8080/health"
expect_out "http://localhost:3000"
for line in AIM_PROJECT=aim AIM_POSTGRES_PORT=5432 AIM_REDIS_PORT=6379 AIM_BACKEND_PORT=8080 AIM_FRONTEND_PORT=3000; do
  if grep -q -x -F -- "$line" "$CASE_DIR/aim/.env"; then pass ".env records $line"; else fail ".env lacks $line"; fi
done

# 11. A COMPOSE_PROJECT_NAME given to a first run is recorded, so later compose
#     commands in the directory address the same project.
PREPARE="" run_case project-recorded STUB_VOLUMES="" COMPOSE_PROJECT_NAME=stack
expect_rc 0; dump 0
if grep -q -x -F -- "COMPOSE_PROJECT_NAME=stack" "$CASE_DIR/aim/.env"; then pass ".env records COMPOSE_PROJECT_NAME=stack"; else fail ".env lacks COMPOSE_PROJECT_NAME=stack"; fi

# 12. An existing install is probed at the port its .env recorded, and the
#     environment still wins over .env, as it does for Compose itself.
PREPARE="mkdir aim && printf 'services: {}\n' > aim/docker-compose.quickstart.yml && printf 'AIM_BACKEND_PORT=18081\nAIM_FRONTEND_PORT=13001\n' > aim/.env" \
  run_case existing-dotenv-port STUB_VOLUMES=""
expect_rc 0; dump 0
expect_ran "curl -sf http://localhost:18081/health"
expect_out "http://localhost:13001"
PREPARE="mkdir aim && printf 'services: {}\n' > aim/docker-compose.quickstart.yml && printf 'AIM_BACKEND_PORT=18081\n' > aim/.env" \
  run_case existing-env-over-dotenv STUB_VOLUMES="" AIM_BACKEND_PORT=18082
expect_rc 0; dump 0
expect_ran "curl -sf http://localhost:18082/health"
expect_not_ran "curl -sf http://localhost:18081/health"

# 13. A run over an existing install starts Compose with the variables given
#     for that run and writes nothing: the install's .env is byte for byte what
#     it was, so the values hold for that run only. Control: the first run of
#     case 9 wrote the same variables to the .env it created.
EARLIER_ENV='POSTGRES_PASSWORD=earlier\nAIM_PROJECT=aim\nAIM_BACKEND_PORT=18081\nAIM_FRONTEND_PORT=13001\n'
PREPARE="mkdir aim && printf 'services: {}\n' > aim/docker-compose.quickstart.yml && printf '$EARLIER_ENV' > aim/.env && cp aim/.env ../existing-env-not-recorded.before" \
  run_case existing-env-not-recorded STUB_VOLUMES="" AIM_BACKEND_PORT=18082 AIM_FRONTEND_PORT=13002 AIM_PROJECT=lab
expect_rc 0; dump 0
expect_ran "docker compose -f docker-compose.quickstart.yml up -d"
expect_ran "compose started with AIM_PROJECT=lab AIM_BACKEND_PORT=18082 AIM_FRONTEND_PORT=13002"
expect_ran "curl -sf http://localhost:18082/health"
expect_out "http://localhost:13002"
if cmp -s "$CASE_DIR/aim/.env" "$WORK/existing-env-not-recorded.before"; then pass ".env unchanged"; else fail ".env was rewritten"; fi
if grep -q -F -- "18082" "$CASE_DIR/aim/.env"; then fail ".env records the port given for this run"; else pass ".env does not record the port given for this run"; fi

echo
echo "== quickstart.sh ends by reading back what the issuer publishes =="

# 14. The last line is aim-issuer-check's own, from the read-back run inside
#     the backend container.
PREPARE="" run_case issuer-ready STUB_VOLUMES=""
expect_rc 0; dump 0
expect_ran "docker compose -f docker-compose.quickstart.yml exec -T backend ./aim-issuer-check http://localhost:8080"
expect_out "Issuer ready at http://localhost:8080: 1 key published, revocation list signed, 0 entries, read back and consistent."
if tail -n 1 "$CASE_OUT" | grep -q -F -- "read back and consistent."; then pass "the issuer line is the last line"; else fail "the issuer line is not the last line"; fi

# 15. A read-back that is refused stops the run: the output says what failed
#     and has no "Issuer ready" line.
PREPARE="" run_case issuer-refused STUB_VOLUMES="" STUB_ISSUER=refused
expect_rc 1
expect_out "The read-back of the issuer's discovery document and signed revocation list failed (exit 1):"
expect_out "issuer-check: the revocation list at http://localhost:8080/.well-known/atp/revocations was refused"
expect_no_out "Issuer ready at"
expect_no_out "AIM is running!"

# 16. So does a read-back that exits 0 without the line: the line is printed
#     only when the program printed it.
PREPARE="" run_case issuer-silent STUB_VOLUMES="" STUB_ISSUER=silent
expect_rc 1
expect_out "The read-back of the issuer's discovery document and signed revocation list failed (exit 0):"
expect_no_out "Issuer ready at"

# 17. With another host port, the line is still the program's own, and a note
#     says where it was read.
PREPARE="" run_case issuer-other-port STUB_VOLUMES="" AIM_BACKEND_PORT=18080
expect_rc 0; dump 0
expect_out "Issuer ready at http://localhost:8080:"
expect_out "on this machine it is port 18080"

echo
echo "== quickstart.sh enrols one demo agent on a first install =="

UP="docker compose -f docker-compose.quickstart.yml up -d"
DEMO_ASK="docker compose -f docker-compose.quickstart.yml exec -T backend sh -c test -x ./aim-enroll-demo"
DEMO_KEYS="docker compose -f docker-compose.quickstart.yml exec -T backend ./aim-enroll-demo keys"
DEMO_ENROL="docker compose -f docker-compose.quickstart.yml exec -T backend ./aim-enroll-demo enrol"
DEMO_LINE="Demo agent enrolled at http://localhost:8080: quickstart-demo-agent, did:aip:aim_00000000-0000-4000-8000-000000000001, status verified."
DEMO_RULE="This agent was enrolled by a demo rule made for this install. The rule's signing key and the agent's key were not kept, so nothing else can enrol through it. To turn it off, remove the WORKLOAD_ENROLL lines from aim/.env and start again."
DEMO_INCOMPLETE="Demo enrolment did not complete:"
STUB_JWKS='{"keys":[{"kty":"EC","crv":"P-256","kid":"FAKE","x":"FAKE","y":"FAKE"}]}'

expect_starts()   { local n; n=$(grep -c -x -F -- "$UP" "$CASE_LOG") || true; if [ "$n" -eq "$1" ]; then pass "started the stack $1 time(s)"; else fail "started the stack $n time(s), want $1"; fi; }
expect_last_is_issuer() { if tail -n 1 "$CASE_OUT" | grep -q -F -- "read back and consistent."; then pass "the issuer line is the last line"; else fail "the issuer line is not the last line"; fi; }
# log_line TEXT prints the number of the first line of the stub log that holds TEXT, or 0.
log_line()        { local n; n=$(grep -n -F -- "$1" "$CASE_LOG" | head -n 1 | cut -d: -f1) || true; printf '%s' "${n:-0}"; }
expect_order()    { local a b; a=$(log_line "$1"); b=$(log_line "$2"); if [ "$a" -gt 0 ] && [ "$b" -gt "$a" ]; then pass "ran in order: $3"; else fail "not in order ($a, $b): $3"; fi; }
# expect_demo_env PORT: .env ends with the five lines of the demo rule, in
# order, names no other enrolment variable, and kept its permissions.
expect_demo_env() {
  local want got
  want=$(printf "WORKLOAD_ENROLL_AUDIENCE=http://localhost:%s\nWORKLOAD_ENROLL_RULE_ISSUER=https://quickstart-demo.invalid\nWORKLOAD_ENROLL_RULE_TENANT_CLAIM=tenant\nWORKLOAD_ENROLL_RULE_TENANT_VALUE=quickstart-demo\nWORKLOAD_ENROLL_RULE_JWKS='%s'" "$1" "$STUB_JWKS")
  got=$(tail -n 5 "$CASE_DIR/aim/.env")
  if [ "$got" = "$want" ]; then pass ".env ends with the five lines of the demo rule, audience on port $1"; else fail ".env does not end with the five lines of the demo rule"; fi
  if [ "$(grep -c 'WORKLOAD_ENROLL' "$CASE_DIR/aim/.env")" -eq 5 ]; then pass ".env names five enrolment variables and no capabilities"; else fail ".env does not name exactly five enrolment variables"; fi
  if [ "$(grep -c '^POSTGRES_PASSWORD=' "$CASE_DIR/aim/.env")" -eq 1 ]; then pass ".env keeps the lines it had"; else fail ".env lost the lines it had"; fi
}
expect_no_demo_env() { if grep -q 'WORKLOAD_ENROLL' "$CASE_DIR/aim/.env"; then fail ".env names an enrolment variable"; else pass ".env names no enrolment variable"; fi; }
# expect_no_marker: the stand-in for the private key is in no file under the
# case's folder (the install folder is in it), in no line the stubs logged
# (every argument is logged) and not in the output.
expect_no_marker() {
  if grep -r -q -F -- "$KEY_MARKER" "$CASE_DIR"; then fail "the private key is in a file of the install folder"; else pass "the private key is in no file of the install folder"; fi
  if grep -q -F -- "$KEY_MARKER" "$CASE_LOG"; then fail "the private key is in an argument"; else pass "the private key is in no argument"; fi
  if grep -q -F -- "$KEY_MARKER" "$CASE_OUT"; then fail "the private key is in the output"; else pass "the private key is not in the output"; fi
}
# expect_sound_first_install: the run ends as a first install ends without the demo.
expect_sound_first_install() {
  expect_rc 0
  expect_out "AIM is running!"
  expect_out "Login:      admin@opena2a.org / "
  expect_ran "docker compose -f docker-compose.quickstart.yml exec -T backend ./aim-issuer-check http://localhost:8080"
  expect_last_is_issuer
}

# show_demo prints the case's whole output and the lines the demo appended to
# .env, the key set cut short, when SHOW_DEMO=1. The generated login is left out.
show_demo() {
  [ "${SHOW_DEMO:-}" = 1 ] || return 0
  sed -e 's|\(Login:      admin@opena2a.org / \).*|\1<generated>|' -e 's/^/    | /' "$CASE_OUT"
  sed -n '/^WORKLOAD_ENROLL/p' "$CASE_DIR/aim/.env" | sed -e "s/^\(WORKLOAD_ENROLL_RULE_JWKS='.\{40\}\).*/\1.../" -e 's/^/    .env | /'
}

# 18. (f) A first install asks for the program, makes the keys, appends the
#     rule to .env, starts again, waits again and enrols, between the read of
#     the administrator seed and the issuer read-back. The closing block
#     prints the program's line and says it is a demo; the issuer line stays last.
PREPARE="" run_case demo-first-install STUB_VOLUMES=""
expect_sound_first_install
show_demo
expect_demo_env 8080
expect_starts 2
expect_ran "$DEMO_ASK"
expect_ran "$DEMO_KEYS"
expect_ran "$DEMO_ENROL -audience http://localhost:8080 -issuer https://quickstart-demo.invalid -tenant-claim tenant -tenant-value quickstart-demo http://localhost:8080"
expect_ran "demo enrol: standard input carried the private key"
expect_order "logs backend" "$DEMO_ASK" "the administrator seed is read before the demo"
expect_order "$DEMO_KEYS" "$DEMO_ENROL" "the keys are made before the enrolment"
expect_order "$DEMO_ENROL" "./aim-issuer-check" "the enrolment comes before the issuer read-back"
if [ "$(grep -c -F -- 'curl -sf http://localhost:8080/health' "$CASE_LOG")" -eq 2 ]; then pass "waited for health twice"; else fail "did not wait for health twice"; fi
expect_out "$DEMO_LINE"
expect_out "$DEMO_RULE"
expect_no_out "$DEMO_INCOMPLETE"
if [ "$(grep -n -F -- "$DEMO_LINE" "$CASE_OUT" | cut -d: -f1)" -gt "$(grep -n -F -- "AIM is running!" "$CASE_OUT" | cut -d: -f1)" ]; then pass "the demo line is in the closing block"; else fail "the demo line is not in the closing block"; fi
expect_no_marker

#     The audience follows AIM_BACKEND_PORT; the program is still reached
#     inside the container, on the port the server listens on there.
PREPARE="" run_case demo-first-install-port STUB_VOLUMES="" AIM_BACKEND_PORT=18080
expect_rc 0; dump 0
expect_demo_env 18080
expect_ran "$DEMO_ENROL -audience http://localhost:18080 -issuer https://quickstart-demo.invalid -tenant-claim tenant -tenant-value quickstart-demo http://localhost:8080"
expect_out "$DEMO_LINE"

# 19. (g) A run over an existing install enrols nothing and writes nothing.
PREPARE="mkdir aim && printf 'services: {}\n' > aim/docker-compose.quickstart.yml && printf 'POSTGRES_PASSWORD=earlier\nAIM_PROJECT=aim\n' > aim/.env && cp aim/.env ../demo-existing.before" \
  run_case demo-existing STUB_VOLUMES=""
expect_rc 0; dump 0
expect_not_ran "aim-enroll-demo"
expect_starts 1
if cmp -s "$CASE_DIR/aim/.env" "$WORK/demo-existing.before"; then pass ".env unchanged"; else fail ".env was rewritten"; fi
expect_no_out "Demo agent enrolled"
expect_no_out "demo rule"
expect_no_out "$DEMO_INCOMPLETE"
expect_last_is_issuer

#     Nor does one whose caller's environment holds the variable a first
#     install keeps its generated password in.
PREPARE="mkdir aim && printf 'services: {}\n' > aim/docker-compose.quickstart.yml && printf 'POSTGRES_PASSWORD=earlier\nAIM_PROJECT=aim\n' > aim/.env && cp aim/.env ../demo-existing-environment.before" \
  run_case demo-existing-environment STUB_VOLUMES="" admin_pass=FAKEfromTheEnvironment
expect_rc 0; dump 0
expect_not_ran "aim-enroll-demo"
expect_starts 1
if cmp -s "$CASE_DIR/aim/.env" "$WORK/demo-existing-environment.before"; then pass ".env unchanged"; else fail ".env was rewritten"; fi
expect_no_out "Demo agent enrolled"
expect_last_is_issuer

# 20. (h) An image without the program: one line, nothing written, one start.
PREPARE="" run_case demo-image-without-program STUB_VOLUMES="" STUB_DEMO=absent
expect_sound_first_install
show_demo
expect_out "This backend image has no aim-enroll-demo: the demo enrolment is left out. Pull the current image to see it."
expect_ran "$DEMO_ASK"
expect_not_ran "$DEMO_KEYS"
expect_not_ran "$DEMO_ENROL"
expect_no_demo_env
expect_starts 1
expect_no_out "Demo agent enrolled"
expect_no_out "demo rule"
expect_no_out "$DEMO_INCOMPLETE"

# 21. (i) keys gives no key set: one line says so with the program's words and
#     the log command, nothing is written, and the install ends sound.
PREPARE="" run_case demo-no-keys STUB_VOLUMES="" STUB_DEMO=nokeys
expect_sound_first_install
expect_out "$DEMO_INCOMPLETE aim-enroll-demo keys gave no key set and private key (exit 1)."
expect_out "enroll-demo: no key pair was made"
expect_out "Log of the stack: cd aim && docker compose -f docker-compose.quickstart.yml logs"
if [ "$(grep -c -F -- "$DEMO_INCOMPLETE" "$CASE_OUT")" -eq 1 ]; then pass "one line says the demo did not complete"; else fail "not exactly one line says the demo did not complete"; fi
expect_no_out "The WORKLOAD_ENROLL lines are in"
expect_no_demo_env
expect_starts 1
expect_not_ran "$DEMO_ENROL"
expect_no_out "Demo agent enrolled"
expect_no_out "demo rule made for this install"
expect_no_marker

#     (i) the server refuses the enrolment: the line carries the program's
#     reason and says that the rule's lines are in .env and how to remove them.
PREPARE="" run_case demo-refused STUB_VOLUMES="" STUB_DEMO=refused
expect_sound_first_install
expect_out "$DEMO_INCOMPLETE aim-enroll-demo enrol did not enrol the demo agent (exit 1)."
expect_out "refused the enrolment: it answered 403, reason tenant"
expect_out "Log of the stack: cd aim && docker compose -f docker-compose.quickstart.yml logs"
expect_out "The WORKLOAD_ENROLL lines are in aim/.env: to turn the demo rule off, remove them and run cd aim && docker compose -f docker-compose.quickstart.yml up -d"
if [ "$(grep -c -F -- "$DEMO_INCOMPLETE" "$CASE_OUT")" -eq 1 ]; then pass "one line says the demo did not complete"; else fail "not exactly one line says the demo did not complete"; fi
expect_demo_env 8080
expect_starts 2
expect_ran "demo enrol: standard input carried the private key"
expect_no_out "Demo agent enrolled"
expect_no_out "demo rule made for this install"
expect_no_marker

#     A health wait that fails after the second start stops the run, as the
#     first one does.
PREPARE="" run_case demo-health-after-second-start STUB_VOLUMES="" STUB_HEALTH=first-start-only
expect_rc 1
expect_out "Backend did not become healthy"
expect_starts 2
expect_not_ran "$DEMO_ENROL"
expect_no_out "AIM is running!"
expect_no_marker

# 22. (k) Static. The quick start compose file passes the six variables with
#     no default, each as `- NAME=${NAME:-}`; the development compose file and
#     the environment templates name none; the script holds no key.
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
echo "-- static"
compose_lines=$(grep 'WORKLOAD_ENROLL' "$REPO_ROOT/docker-compose.quickstart.yml" || true)
want_lines=$(for name in WORKLOAD_ENROLL_AUDIENCE WORKLOAD_ENROLL_RULE_ISSUER WORKLOAD_ENROLL_RULE_TENANT_CLAIM WORKLOAD_ENROLL_RULE_TENANT_VALUE WORKLOAD_ENROLL_RULE_JWKS WORKLOAD_ENROLL_RULE_CAPABILITIES; do
  printf '      - %s=${%s:-}\n' "$name" "$name"
done)
if [ "$compose_lines" = "$want_lines" ]; then pass "the quick start compose file passes the six variables, each as - NAME=\${NAME:-}"; else fail "the WORKLOAD_ENROLL lines of the quick start compose file are not the six of the form - NAME=\${NAME:-}"; fi
if grep -B1 -F -- '- WORKLOAD_ENROLL_AUDIENCE=' "$REPO_ROOT/docker-compose.quickstart.yml" | head -n 1 | grep -q -F -- '- ADMIN_PASSWORD='; then pass "the six lines follow the backend's last environment line"; else fail "the six lines do not follow the backend's ADMIN_PASSWORD line"; fi
for file in docker-compose.yml .env.example .env.quickstart apps/backend/.env.example; do
  if [ ! -f "$REPO_ROOT/$file" ]; then fail "$file is not there to be read"
  elif grep -q 'WORKLOAD_ENROLL' "$REPO_ROOT/$file"; then fail "$file names an enrolment variable"
  else pass "$file names no enrolment variable"; fi
done
if grep -q -E '"(kty|crv|kid|x|y|d)"|PRIVATE KEY|BEGIN |[A-Za-z0-9_-]{40,}' "$QUICKSTART"; then fail "quickstart.sh holds a key or a run of 40 key characters"; else pass "quickstart.sh holds no key"; fi
if grep -q 'WORKLOAD_ENROLL_RULE_CAPABILITIES' "$QUICKSTART"; then fail "quickstart.sh writes a capabilities line"; else pass "quickstart.sh writes no capabilities line"; fi

echo
if (( FAILURES > 0 )); then
  echo "FAILED: $FAILURES assertion(s)."
  exit 1
fi
echo "PASSED: quickstart.sh stops before writing over an earlier install's database,"
echo "        takes its host ports and container-name prefix from the environment,"
echo "        and enrols one demo agent on a first install by a rule whose key it does not keep."
