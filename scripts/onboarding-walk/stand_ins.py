#!/usr/bin/env python3
"""What the onboarding walk does in place of a person or a service it may not use.

    python3 scripts/onboarding-walk/stand_ins.py build         build the server from this checkout
    python3 scripts/onboarding-walk/stand_ins.py start         start it on a scratch PostgreSQL
    python3 scripts/onboarding-walk/stand_ins.py stop          stop both
    python3 scripts/onboarding-walk/stand_ins.py sign-in       sign in as the seeded administrator
    python3 scripts/onboarding-walk/stand_ins.py sdk-download  save the dashboard's SDK download in ~/Downloads
    python3 scripts/onboarding-walk/stand_ins.py verify-agent  verify each agent that is pending
    python3 scripts/onboarding-walk/stand_ins.py goal          ask the server whether an agent is registered and bound

walk.py runs these; a page's file under pages/ names them. Each prints one JSON
object as its last line: {"ok", "detail", "gives"}. What a stand-in `gives` is
handed to the stand-ins after it as WALK_<NAME>, never to a command of the page,
and a given password or token never reaches the record: walk.py writes *** there.

`goal` stands in for nobody. It reads the server's own answers: an agent counts
once the server lists it as verified, holds a capability granted to it, and
answers with the enforcement mode and the policies that apply to its calls.
"""

import base64
import glob
import json
import os
import re
import secrets
import shutil
import signal
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.request
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[2]
BACKEND = REPO_ROOT / "apps" / "backend"
STATE = Path(os.environ.get("WALK_STATE", "."))
SERVER = Path(os.environ.get("WALK_BUILD", STATE)) / "aim-server"
ADMIN_EMAIL = "admin@example.com"


class Refused(Exception):
    """The stand-in could not do its step; the message is the reason in the record."""


def call(method, path, body=None, token=None, raw=False):
    """One request to the walk's server: (status, body, headers)."""
    base = os.environ.get("WALK_AIM_URL")
    if not base:
        raise Refused("no server is running for this walk")
    request = urllib.request.Request(base + path, data=None if body is None else json.dumps(body).encode(), method=method)
    if body is not None:
        request.add_header("Content-Type", "application/json")
    if token:
        request.add_header("Authorization", "Bearer " + token)
    try:
        # The server is on this machine: no proxy is asked for it.
        with urllib.request.build_opener(urllib.request.ProxyHandler({})).open(request, timeout=30) as response:
            content = response.read()
            return response.status, content if raw else json.loads(content or b"null"), response.headers
    except urllib.error.HTTPError as err:
        return err.code, None, err.headers
    except urllib.error.URLError as err:
        raise Refused(f"the server does not answer: {err.reason}") from err


def must(what, answer):
    if answer[0] != 200 or not answer[1]:
        raise Refused(f"{what} answered HTTP {answer[0]}")
    return answer[1]


def session():
    token = os.environ.get("WALK_ADMIN_TOKEN")
    if not token:
        raise Refused("no administrator is signed in")
    return token


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def postgres_bin():
    found = shutil.which("initdb")
    if found:
        return Path(found).resolve().parent
    for pattern in ("/opt/homebrew/opt/postgresql*/bin/initdb", "/usr/local/opt/postgresql*/bin/initdb",
                    "/usr/lib/postgresql/*/bin/initdb"):
        for path in sorted(glob.glob(pattern), reverse=True):
            return Path(path).parent
    raise Refused("PostgreSQL's initdb is not installed on this machine")


def build():
    if SERVER.exists():
        return "already built for this command", {}
    if not shutil.which("go"):
        raise Refused("Go is not installed on this machine")
    done = subprocess.run(["go", "build", "-o", str(SERVER), "./cmd/server"], cwd=BACKEND,
                          capture_output=True, text=True)
    if done.returncode:
        raise Refused("the server did not build: " + done.stderr.strip()[-400:])
    return "built apps/backend/cmd/server from this checkout", {}


def start():
    bin_dir, data = postgres_bin(), STATE / "pg"
    db_port, port = free_port(), free_port()
    db_password, admin_password = secrets.token_hex(16), secrets.token_urlsafe(21) + "Aa1!"
    password_file = STATE / "pg-password"
    password_file.touch(mode=0o600)
    password_file.write_text(db_password)
    for argv in (["initdb", "-D", str(data), "-U", "postgres", "-A", "scram-sha-256", "--pwfile", str(password_file)],
                 ["pg_ctl", "-D", str(data), "-w", "-l", str(STATE / "pg.log"),
                  "-o", f"-p {db_port} -c listen_addresses=127.0.0.1 -c unix_socket_directories=''", "start"]):
        # pg_ctl leaves the server running with these handles, so they are files, not pipes.
        with open(STATE / "pg-setup.log", "a") as log:
            if subprocess.run([str(bin_dir / argv[0])] + argv[1:], stdout=log, stderr=log).returncode:
                raise Refused(f"{argv[0]} failed: {(STATE / 'pg-setup.log').read_text().strip()[-400:]}")
    made = subprocess.run([str(bin_dir / "createdb"), "-h", "127.0.0.1", "-p", str(db_port), "-U", "postgres", "identity"],
                          env={**os.environ, "PGPASSWORD": db_password}, capture_output=True, text=True)
    if made.returncode:
        raise Refused("createdb failed: " + made.stderr.strip()[-400:])
    url = f"http://localhost:{port}"
    env = {name: os.environ[name] for name in ("PATH", "HOME", "TMPDIR", "LANG") if name in os.environ}
    env.update({
        "POSTGRES_HOST": "127.0.0.1", "POSTGRES_PORT": str(db_port), "POSTGRES_USER": "postgres",
        "POSTGRES_PASSWORD": db_password, "POSTGRES_DB": "identity", "POSTGRES_SSL_MODE": "disable",
        "REDIS_HOST": "", "APP_PORT": str(port), "ENVIRONMENT": "development",
        "JWT_SECRET": secrets.token_hex(32), "KEYVAULT_MASTER_KEY": base64.b64encode(secrets.token_bytes(32)).decode(),
        "ADMIN_EMAIL": ADMIN_EMAIL, "ADMIN_PASSWORD": admin_password, "AIM_PUBLIC_URL": url,
    })
    with open(STATE / "server.log", "w") as log:
        server = subprocess.Popen([str(SERVER)], cwd=BACKEND, env=env, stdout=log, stderr=log,
                                  stdin=subprocess.DEVNULL, start_new_session=True)
    (STATE / "server.pid").write_text(str(server.pid))
    os.environ["WALK_AIM_URL"] = url
    for _ in range(300):
        if server.poll() is not None:
            raise Refused("the server ended at start: " + (STATE / "server.log").read_text().strip()[-400:])
        try:
            if call("GET", "/health")[0] == 200:
                break
        except Refused:
            pass
        time.sleep(0.1)
    else:
        raise Refused("the server did not answer /health within 30 seconds")
    return ("the server built from this checkout, on a scratch PostgreSQL, with no Redis and no dashboard, "
            "and a seeded administrator",
            {"AIM_URL": url, "ADMIN_EMAIL": ADMIN_EMAIL, "ADMIN_PASSWORD": admin_password})


def stop():
    """Ends only what `start` began: the process it recorded and the database in its own folder."""
    pid_file = STATE / "server.pid"
    if pid_file.exists():
        try:
            os.kill(int(pid_file.read_text()), signal.SIGTERM)
        except ProcessLookupError:
            pass
    if (STATE / "pg" / "postmaster.pid").exists():
        subprocess.run([str(postgres_bin() / "pg_ctl"), "-D", str(STATE / "pg"), "-m", "immediate", "stop"],
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    return "stopped", {}


def sign_in():
    email, password = os.environ.get("WALK_ADMIN_EMAIL"), os.environ.get("WALK_ADMIN_PASSWORD")
    if not email or not password:
        raise Refused("no step before this one gave an administrator's sign-in")
    signed_in = must("the administrator's sign-in",
                     call("POST", "/api/v1/auth/login/local", {"email": email, "password": password}))
    token, gives, changed = signed_in.get("accessToken"), {}, ""
    if (signed_in.get("user") or {}).get("forcePasswordChange"):
        chosen = secrets.token_urlsafe(21) + "Aa1!"
        answer = must("the first password change", call("POST", "/api/v1/public/change-password", {
            "email": email, "oldPassword": password, "newPassword": chosen}))
        token, gives["ADMIN_PASSWORD"], changed = answer.get("accessToken"), chosen, ", chose the new password it asks for"
        # The server refuses a sign-in made in the second of a password change or before it, and that
        # takes in an SDK download made in that second. A person is not that fast; a program is.
        time.sleep(1.1)
    if not token:
        raise Refused("the administrator's sign-in gave no session")
    gives["ADMIN_TOKEN"] = token
    return f"signed in through the API as the seeded administrator{changed}", gives


def sdk_download():
    content, headers = (lambda a: (must("the SDK download", a), a[2]))(
        call("GET", "/api/v1/sdk/download?sdk=python", token=session(), raw=True))
    named = re.search(r'filename="?([^";]+)', headers.get("Content-Disposition") or "")
    if not named:
        raise Refused("the SDK download names no file")
    downloads = Path(os.environ["HOME"]) / "Downloads"
    downloads.mkdir(exist_ok=True)
    name = Path(named.group(1)).name
    (downloads / name).write_bytes(content)
    return f"saved ~/Downloads/{name} from the API the page calls", {}


def agents():
    answer = must("the agent list", call("GET", "/api/v1/agents", token=session()))
    return answer if isinstance(answer, list) else answer.get("agents") or []


def verify_agent():
    pending = [a for a in agents() if a.get("status") == "pending"]
    if not pending:
        return "no agent is pending: the server verified it at registration", {}
    for agent in pending:
        must("verifying the agent", call("POST", f"/api/v1/agents/{agent['id']}/verify", {}, session()))
    return "verified through the API: " + ", ".join(a["name"] for a in pending), {}


def goal():
    if not os.environ.get("WALK_AIM_URL") or not os.environ.get("WALK_ADMIN_TOKEN"):
        raise Refused("no administrator is signed in to a server yet")
    token, seen = os.environ["WALK_ADMIN_TOKEN"], []
    for agent in agents():
        held = call("GET", f"/api/v1/agents/{agent['id']}/capabilities", token=token)[1] or []
        held = held if isinstance(held, list) else held.get("capabilities") or []
        names = sorted(c.get("capabilityType") or "?" for c in held if not c.get("revokedAt"))
        seen.append(f"{agent['name']} is {agent.get('status')} and holds {', '.join(names) or 'no capability'}")
        if agent.get("status") != "verified" or not names:
            continue
        mode = must("the enforcement settings", call("GET", "/api/v1/admin/enforcement-settings", token=token))
        status, policies, _ = call("GET", "/api/v1/admin/security-policies", token=token)
        if status != 200:
            raise Refused(f"the security policies answered HTTP {status}")
        enabled = [p["name"] for p in policies or [] if p.get("isEnabled")]
        return (f"{seen[-1]}; enforcement mode {mode.get('enforcementMode')}; security policies in force: "
                f"{', '.join(enabled) or 'none configured, so the built-in default applies'}"), {}
    raise Refused("; ".join(seen) or "the server lists no agent")


ACTIONS = {"build": build, "start": start, "stop": stop, "sign-in": sign_in, "sdk-download": sdk_download,
           "verify-agent": verify_agent, "goal": goal}


def main():
    if len(sys.argv) != 2 or sys.argv[1] not in ACTIONS:
        sys.exit(__doc__)
    try:
        detail, gives = ACTIONS[sys.argv[1]]()
        print(json.dumps({"ok": True, "detail": detail, "gives": gives}))
    except Refused as err:
        print(json.dumps({"ok": False, "detail": str(err), "gives": {}}))


if __name__ == "__main__":
    main()
