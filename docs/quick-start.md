# 🚀 Quick Start Guide - 5 Minutes to Secure Agent

Welcome! This guide will get you from zero to a fully secure AI agent in **just 5 minutes**.

## What You'll Build

By the end of this guide, you'll have:
- ✅ AIM running on your machine
- ✅ Your first agent registered and secured
- ✅ Real-time trust scoring active
- ✅ Complete audit trail capturing actions
- ✅ Security dashboard monitoring your agent

**Time required**: 5 minutes
**Difficulty**: Beginner
**Prerequisites**: Docker running with the Compose plugin, `openssl` and `curl`

---

## Step 1: Run AIM (2 minutes)

```bash
curl -sSLO https://raw.githubusercontent.com/opena2a-org/agent-identity-management/main/scripts/quickstart.sh
# Optional: bash quickstart.sh --check
bash quickstart.sh
```

The script needs Docker running with the Compose plugin, `openssl` and `curl`. It writes the compose file and a `.env` of generated secrets to the `aim` folder it creates where it runs, and brings up `aim-server`, `aim-dashboard`, PostgreSQL and Redis.

The script runs from `main` and starts the `aim-server` and `aim-dashboard` images at their `latest` tags; nothing on this path is pinned or verified, so read [the script](../scripts/quickstart.sh) and [the compose file](../docker-compose.quickstart.yml) first.

**Access Points**:
- 🌐 Dashboard: http://localhost:3000
- 🔌 Backend API: http://localhost:8080

Image tags, building from source, observability and the first administrator on other setups: [Deployment](./DEPLOYMENT.md#install-from-this-repository). Production on Azure, GCP or AWS: [infrastructure/DEPLOYMENT.md](../infrastructure/DEPLOYMENT.md).

### Prerequisite check

After downloading and inspecting the script, run `bash quickstart.sh --check`. The same prerequisite checks run during installation. Check mode verifies the required commands, connectivity to the selected Docker engine, and availability of the Docker Compose plugin, then exits. It returns zero when all checks pass and a nonzero status with a diagnostic when a check fails. It creates no installation directory, downloads no images or files, generates no credentials, and starts no containers.

If the engine is unreachable, start your Docker runtime and inspect its selected context with `docker context ls`. Check any `DOCKER_HOST` or `DOCKER_CONTEXT` environment overrides before retrying. If Compose is unavailable, install or enable the Compose plugin for your Docker CLI and retry the check. A standalone `docker-compose` command alone is insufficient.

### macOS example with Rancher Desktop

1. Install [Rancher Desktop](https://rancherdesktop.io/) and open it. In Preferences, select Moby (dockerd) as the container engine. Kubernetes is optional for AIM's Compose stack. You can disable it if you have no Kubernetes workloads. Wait for the engine to finish starting.
2. Open a terminal with Rancher Desktop's CLI tools on `PATH`. For Rancher Desktop 1.x, add its CLI directory to the current shell if necessary.

   ```bash
   export PATH="$HOME/.rd/bin:$PATH"
   ```

3. Download and inspect the quickstart script as shown above. Run `bash quickstart.sh --check` using your selected Docker context. If Rancher Desktop is your intended runtime, select its `rancher-desktop` context (or set `DOCKER_CONTEXT=rancher-desktop` for the check and subsequent install). The script respects your existing context and host overrides. Once the check passes, run `bash quickstart.sh`.

Docker Desktop on macOS or Docker Engine with the Compose plugin on Linux also works with the same prerequisite check. See the [Rancher Desktop documentation](https://docs.rancherdesktop.io/) for runtime setup.

---

## Step 2: Sign In (30 seconds)

The login prints at the end of the script's first run: the email `admin@opena2a.org` and a generated password, with a note to change the password on first login. A later run over the same install prints `credentials from initial setup (see .env)` in its place; that `.env` is the one in the `aim` folder.

1. **Open** the dashboard at http://localhost:3000
2. **Sign in** with the login the script printed

---

## Step 3: Install the AIM SDK (15 seconds)

Self-hosted, such as the AIM you started in Step 1: install the SDK download in your dashboard, with the steps in [Sign in from your dashboard](#sign-in-from-your-dashboard).

On AIM Cloud, install the SDK from PyPI, where it is published as `aim-sdk`, and sign in:

```bash
pip install "aim-sdk[rich]"
aim-sdk login
```

The `[rich]` extra is optional and formats what the SDK prints; plain `pip install aim-sdk` works. aim-sdk 2.0.3 and earlier saves its credentials in files under `~/.aim/`. aim-sdk 3.0.0 and later uses the system key store where it can ([where each keeps them](#notes-on-the-root-readmes-quick-start)). `aim-sdk --version` prints which you have.

The SDK in this repository signs in with a code: `aim-sdk login --url http://localhost:8080` prints it, and you approve it on your dashboard's `/device` page. Releases from aim-sdk 3.0.0 on sign in the same way. Releases before it, such as aim-sdk 2.0.3, have no device sign-in: with 2.0.3, `aim-sdk login --url http://localhost:8080` prints `Opening browser for authentication...` and an `http://localhost:8080/auth/login?response_type=code&...` address, then waits, and the API at that address registers no `/auth/login` route. [#789](https://github.com/opena2a-org/agent-identity-management/issues/789) tracks publishing this repository's SDK to PyPI.

### Sign in from your dashboard

The dashboard's SDK download is a ZIP of the SDK from the `sdk/python` tree its server image was built with, and it carries your sign-in, so you skip `aim-sdk login`:

1. **Sign in** to the dashboard (`http://localhost:3000` on a quickstart stack)
2. **Open** Developers, then SDK & docs (`/dashboard/sdk`)
3. **Click** "Download Python SDK"
4. **Unzip** the archive and copy its sign-in to `~/.aim/`:

```bash
cd ~/projects  # or any folder outside the repository clone
# The newest aim-sdk-python-v*.zip in ~/Downloads (an earlier download can still be there)
unzip "$(ls -t ~/Downloads/aim-sdk-python-v*.zip | head -n 1)"
mkdir -p ~/.aim && cp aim-sdk-python/.aim/sdk_credentials.json ~/.aim/sdk_credentials.json
chmod 600 ~/.aim/sdk_credentials.json
```

The sign-in is `aim-sdk-python/.aim/sdk_credentials.json` inside the archive. `~/.aim/sdk_credentials.json` is the first file the SDK reads its sign-in from, so `secure()` signs in with it and registers the agent.

5. **Install** the SDK from the folder you unzipped; with the editable install, it also finds the archive's sign-in from any directory:

```bash
cd ~/projects  # the folder you unzipped the archive in
cd aim-sdk-python
pip install -e ".[rich]"
```

**Verify Installation**:
```bash
python -c "from aim_sdk import secure; print('✅ AIM SDK installed!')"
```

Later sign-ins, with the SDK from that folder:

```bash
aim-sdk login --url http://localhost:8080
```

---

## Step 4: Secure Your Agent (3 lines of code!)

### 4.1 Register the Agent with a Capability

Start a Python session (`python`) and register the agent with the capability it holds:

```python
from aim_sdk import secure

# LINE 1: Register your agent with the capability it holds
agent = secure("weather-agent", capabilities=["weather:read"])
```

`secure()` signs in with the file you copied in Step 3, generates an Ed25519 keypair and registers the agent. It keeps the keypair and the sign-in in the system key store, or in files under `~/.aim/` where no key store can be used, and prints which in a line that starts `Key store:`. An SDK that prints no such line, such as aim-sdk 2.0.3, keeps both in files under `~/.aim/`.

### 4.2 Verify the Agent

The agent starts `pending` until an administrator verifies it under Agents in the dashboard, unless the server verified it at registration ([See it work](#see-it-work) says what a pending agent's call does in each mode).

1. **Open** Agents in the dashboard, then `weather-agent`
2. If its status is pending, **Click** "Verify agent"

### 4.3 Make the Call

Once the agent is verified, protect a function with that capability and call it, in the same session:

```python
import requests

# LINE 2: Add @agent.perform_action to verify every call
@agent.perform_action(capability="weather:read", risk_level="low")
def get_weather(city: str):
    """Fetch weather data for a city"""
    # LINE 3: Your normal code - AIM verifies BEFORE this runs
    response = requests.get(
        f"https://api.openweathermap.org/data/2.5/weather",
        params={
            "q": city,
            "appid": "your-openweather-api-key",  # Get free key: https://openweathermap.org/api
            "units": "imperial"
        }
    )
    return response.json()

# This action is verified BEFORE execution
# Logged to audit trail AUTOMATICALLY
weather = get_weather("San Francisco")

print(f"🌤️  Weather in San Francisco:")
print(f"   Temperature: {weather['main']['temp']}°F")
print(f"   Conditions: {weather['weather'][0]['description']}")
print(f"   Humidity: {weather['main']['humidity']}%")
```

### 4.4 Expected Output

The example's own `print` calls print the weather:

```
🌤️  Weather in San Francisco:
   Temperature: 62.5°F
   Conditions: clear sky
   Humidity: 65%
```

---

## Step 5: See It Work (Instant Feedback!)

### 5.1 Check Your Dashboard

Open the AIM dashboard (http://localhost:3000) and navigate to "Agents" → "weather-agent"

**You'll see**:

**Agent Status Card**:
```
✅ ACTIVE
Trust Score: 0.835 (Good)
Last Verified: 3 seconds ago
Total Actions: 1
```

**Recent Activity**:
```
✅ get_weather("San Francisco")  |  3 seconds ago  |  SUCCESS
   Response time: 245ms
   Resource: api.openweathermap.org
```

**Trust Score Breakdown**:
```
✅ Verification Status:     100% (1.00)  [25%]
✅ Uptime & Availability:   100% (1.00)  [15%]
✅ Action Success Rate:     100% (1.00)  [15%]
✅ Security Alerts:           0  (1.00)  [15%]
➖ Compliance Score:    No snapshot (excluded)  [10%]
✅ Age & History:           New  (0.30)  [ 5%]
✅ Drift Detection:         None (1.00)  [ 3%]
➖ User Feedback:          None  (excluded)  [ 2%]
⚠️  Execution Isolation:  Not attested (0.30)  [10%]

Overall Trust Score: 0.835 / 1.00
```

The breakdown is for an agent verified today whose verifications so far all succeeded, with no
compliance snapshot for its organization, no user feedback and no isolation attestation. Compliance
and user feedback have no data, so they are left out and their weight is spread over the other seven
factors (0.881); the published score is capped at the sum with each of the two counted at 0.50
(0.835), so that missing data never raises a score. A new agent that is still pending starts at 0.5925.
See the [Trust Scoring Guide](./sdk/trust-scoring.md) for each factor.

**Audit Trail**:
```
📝 2025-10-21 14:32:15 UTC  |  Agent registered
📝 2025-10-21 14:35:42 UTC  |  Action verified: get_weather
```

### 5.2 Security Alerts (None! 🎉)

```
No security alerts. Your agent is behaving normally.
```

### 5.3 Compliance Reports

```
✅ SOC 2 Compliance:  100%
✅ HIPAA Compliance:  100%
✅ GDPR Compliance:   100%

Export Report: [CSV] [PDF] [JSON]
```

---

## 🎉 Congratulations!

You've just secured your first AI agent in **5 minutes**!

### What Just Happened?

Behind those **3 lines of code**, AIM prevents your agent from going rogue:

1. ✅ **Line 1** (`secure("weather-agent", capabilities=["weather:read"])`) - Cryptographic identity created
2. ✅ **Line 2** (`@agent.perform_action`) - **Verification BEFORE execution**: AIM checks the call against the capabilities the agent was granted
3. ✅ **Line 3** (your code) - Runs when AIM allows the call

What AIM allows depends on your organization's enforcement mode. A new organization starts in monitoring mode: a call
for a capability the agent was not granted runs and is recorded. AIM refuses that call only in strict mode, which an administrator
turns on per organization: Global Enforcement Mode on `/dashboard/admin/security-policies`, or
`PUT /api/v1/admin/enforcement-settings` with `{"enforcementMode": "strict"}`. Strict mode also refuses every action
of an agent that is not verified, and does not verify an agent when it registers.

**Every time `get_weather()` is called**, AIM automatically:

- 🛡️ **Verifies** the action BEFORE it executes, and in strict mode refuses one the agent was not granted
- 📝 **Logs** to the audit trail (who, what, when, why)
- 🚨 **Monitors** for anomalies (unusual patterns trigger alerts)
- 🔐 **Signs** the verification request with the agent's Ed25519 key

The 9-factor trust score is calculated at registration and recalculated when a manager verifies, suspends or reactivates the agent, grants or revokes a capability, or calls `POST /api/v1/agents/:id/trust-score/recalculate`, and every hour by default by the trust re-evaluation job (`TRUST_REEVALUATION_INTERVAL`). What a verification request does to it: [Trust-gated capabilities](./server-features.md#trust-gated-capabilities).

**Without `@agent.perform_action`?** Your agent can do ANYTHING without oversight. ❌
**With `@agent.perform_action`?** Every action verified, logged, monitored. ✅

This is **the difference between a rogue agent and a trusted agent**.

---

## 🚀 Next Steps

### 1. Explore More Examples

- [Weather Agent Example](./examples/weather-agent.md) - Complete tutorial (what you just built!)
- [Flight Tracker Agent](./examples/flight-tracker.md) - Real-time flight tracking
- [Database Agent](./examples/database-agent.md) - Advanced security for DB access

### 2. Integrate with Your Framework

- [CrewAI Integration](./integrations/crewai.md) - Secure multi-agent teams
- [LangChain Integration](./integrations/langchain.md) - Secure agent frameworks
- [MCP Servers](./integrations/mcp.md) - Model Context Protocol

### 3. Learn the SDK

- [Python SDK Guide](./sdk/python.md) - Complete SDK reference
- [Authentication](./sdk/authentication.md) - Ed25519 deep dive
- [Auto-Detection](./sdk/auto-detection.md) - MCP auto-discovery
- [Trust Scoring](./sdk/trust-scoring.md) - How trust works

### 4. Deploy to Production

- [Cloud Deployment](../infrastructure/deployment/README.md) - Azure, Google Cloud and AWS
- [Kubernetes](./DEPLOYMENT.md#-kubernetes-deployment) - Steps for manifests you write (the repository ships none)
- [Security Best Practices](./guides/SECURITY.md) - Harden your deployment

---

## 🎓 Understanding Decorators (The Secret Sauce)

###  What's a Decorator?

**Think of it like airport security**: Your function is a passenger, and `@agent.perform_action` is the security checkpoint.

```
┌─────────────────────────────────────────────────────────────────────┐
│                   WITHOUT @agent.perform_action                     │
├─────────────────────────────────────────────────────────────────────┤
│                                                                     │
│  User Request  →  Agent  →  External API  →  Done                  │
│                     ▲                                               │
│                     │                                               │
│                 NO CHECKS                                           │
│                 NO LOGS                                             │
│                 NO ALERTS                                           │
│                                                                     │
│  ❌ Agent can call ANY API                                          │
│  ❌ Agent can exfiltrate data                                       │
│  ❌ No audit trail                                                  │
│  ❌ No anomaly detection                                            │
│  ❌ Attacker has free reign                                         │
└─────────────────────────────────────────────────────────────────────┘

┌─────────────────────────────────────────────────────────────────────┐
│                    WITH @agent.perform_action                       │
├─────────────────────────────────────────────────────────────────────┤
│                                                                     │
│  User Request  →  Agent  →  🛡️  AIM VERIFICATION  →  External API  │
│                              │                                      │
│                              ├──> ✅ Cryptographic signature         │
│                              ├──> ✅ Trust score check               │
│                              ├──> ✅ Anomaly detection               │
│                              ├──> ✅ Rate limiting                   │
│                              ├──> ✅ Audit logging                   │
│                              │                                      │
│                              └──> ⛔ BLOCK if suspicious             │
│                                                                     │
│  ✅ Every action verified BEFORE execution                          │
│  ✅ Complete audit trail (who, what, when, why)                     │
│  ✅ Anomaly detection catches attacks                               │
│  ✅ Trust score drops trigger alerts                                │
│  ✅ Admin notified immediately                                      │
└─────────────────────────────────────────────────────────────────────┘
```

```python
# WITHOUT decorator = No security checkpoint
def get_weather(city):
    return call_api(city)  # ❌ Anyone can board the plane

# WITH decorator = Security checkpoint BEFORE boarding
@agent.perform_action(risk_level="low")
def get_weather(city):
    return call_api(city)  # ✅ Verified passenger only
```

### How Does It Work?

```python
from aim_sdk import secure

agent = secure("my-agent")

# The @ symbol means "wrap this function with verification"
@agent.perform_action(risk_level="low")
def send_email(to, subject, body):
    # AIM does this AUTOMATICALLY:
    # 1. Verify: "Is this agent allowed to send email?"
    # 2. Log: "Agent 'my-agent' wants to send email to {to}"
    # 3. Check: "Any suspicious patterns?"
    # 4. Execute: Only if all checks pass
    # 5. Record: "Email sent successfully at {timestamp}"
    email_service.send(to, subject, body)
```

### Why This Prevents Rogue Agents

**Scenario: Agent Gets Compromised**

```python
# WITHOUT decorator - Attacker can do anything:
def delete_database():
    db.drop_all_tables()  # ❌ No verification, no audit trail, no alerts

# WITH decorator - Attacker is caught:
@agent.perform_action(risk_level="critical")
def delete_database():
    # AIM catches this:
    # 🚨 Alert: "Critical action attempted"
    # 🚨 Alert: "No recent history of this action"
    # 🚨 Alert: "Trust score: 0.95 → 0.12 (SUSPICIOUS!)"
    # 🚨 Action BLOCKED automatically
    # 📧 Admin notified immediately
    db.drop_all_tables()  # ← Never executes
```

### Risk Levels Explained

```python
# LOW RISK - Read operations, safe actions
@agent.perform_action(risk_level="low")
def get_weather(city):
    return weather_api.get(city)

# MEDIUM RISK - Writes, data modification
@agent.perform_action(risk_level="medium")
def update_user_profile(user_id, data):
    return db.update(user_id, data)

# HIGH RISK - Sensitive operations
@agent.perform_action(risk_level="high")
def transfer_money(from_account, to_account, amount):
    return bank_api.transfer(from_account, to_account, amount)

# CRITICAL RISK - Destructive operations (requires human approval)
@agent.require_approval(risk_level="critical")
def delete_all_users():
    # Execution PAUSES here
    # Admin gets notification: "Agent wants to delete all users - Approve?"
    # Agent waits for human decision
    # Only proceeds if approved
    return db.delete_all("users")
```

### The Golden Rule

**If your agent calls an API, database, or external service → Use a decorator!**

```python
# ✅ GOOD - All actions verified
@agent.perform_action(risk_level="low")
def search_products(query):
    return api.search(query)

@agent.perform_action(risk_level="medium")
def add_to_cart(product_id):
    return cart.add(product_id)

@agent.require_approval(risk_level="high")
def place_order(cart_id, payment_method):
    return orders.create(cart_id, payment_method)

# ❌ BAD - No verification = Agent can run wild
def charge_credit_card(amount):
    return stripe.charge(amount)  # Disaster waiting to happen!
```

---

## 💡 Pro Tips

### Tip 1: Zero Configuration is the Default

**Downloaded SDK = Ready to Go**:
```python
# ✅ RECOMMENDED - Zero config (OAuth credentials embedded in SDK)
agent = secure("my-agent")

# 🔧 ADVANCED - Manual mode with an agent API key (issued for an existing agent
# in your organization; aim_url is required)
agent = secure("my-agent", aim_url="http://localhost:8080", api_key="aim_live_...")
```

### Tip 2: Declare Capabilities with Decorators

**Capabilities are detected from decorators and config files**:
```python
agent = secure("my-agent")

# ✅ Declare capabilities using decorators (recommended)
@agent.perform_action(capability="db:read")
def read_database():
    pass

# ✅ Or use a config file: ~/.aim/capabilities.json
# { "capabilities": ["db:read", "db:write"] }

# ✅ MCP servers are auto-detected from ~/.claude/claude_desktop_config.json
```

### Tip 3: Use Decorators for Actions

**Explicit verification for critical actions**:
```python
from aim_sdk import secure

agent = secure("database-agent")

@agent.perform_action("delete_user", risk_level="high")
def delete_user(user_id: int):
    """Delete user from database - requires approval"""
    # This action requires admin approval before execution
    database.delete(user_id)
```

### Tip 4: Monitor Your Dashboard Daily

- Check trust scores
- Review security alerts
- Audit recent actions
- Export compliance reports

---

## 🆘 Troubleshooting

### Issue: "Connection refused" to AIM backend

**Solution**:
```bash
# Check if backend is running
docker ps | grep aim-backend

# The compose file is in the folder the script made in Step 1: aim, or the AIM_DIR you set
cd "${AIM_DIR:-aim}"

# If not running, restart:
docker compose -f docker-compose.quickstart.yml restart backend

# Check logs:
docker compose -f docker-compose.quickstart.yml logs backend
```

### Issue: "Agent not found"

**Solution**:
```python
# Verify agent name matches dashboard exactly
agent = secure("weather-agent")  # ✅ Correct (lowercase, hyphen)
agent = secure("Weather Agent")  # ❌ Wrong (spaces, capitals)
```

### Issue: Trust score is low

**Reason**: New agents start with lower trust scores

**Solution**:
- Wait for agent to build history (trust improves over time)
- Ensure all actions succeed (failures lower trust)
- Avoid security alerts (fix any detected issues)

---

## 📞 Need Help?

- 💬 **Discord**: https://discord.gg/opena2a
- 📧 **Email**: info@opena2a.org
- 🐛 **GitHub Issues**: https://github.com/opena2a-org/agent-identity-management/issues
- 📚 **Documentation**: https://opena2a.org

---

## ✅ Quick Start Checklist

- [ ] AIM running (`bash quickstart.sh`)
- [ ] Admin login works
- [ ] SDK downloaded from dashboard
- [ ] Agent verified in dashboard
- [ ] Sample call made (`get_weather`)
- [ ] Dashboard shows agent status
- [ ] Trust score visible
- [ ] Audit trail capturing actions
- [ ] No security alerts

**All checked?** 🎉 **You're ready to build secure AI agents!**

---

## See it work

The two calls in the root README's Quick start, one allowed `db:read` and one refused `db:write`, are the whole model: every decorated call is checked against the agent's grant and logged; in strict mode a capability the agent was not granted is refused before the function body executes, with the reason. Nothing in your code changes between the two, only the grant.

Verify the agent before its first call: on a strict-mode organization, calls refused while pending are recorded against the agent's trust score, and a denied call after that can suspend it (measured 2026-09-23; an agent verified first is not affected). On a new organization, which starts in monitoring mode, a pending agent's call runs and AIM raises an `Unverified Agent Action (Monitoring Mode)` alert for it; on a strict-mode organization every call is refused with `Agent not verified - all actions denied` until the agent is verified.

Check the mode before the refused call: the Global Enforcement Mode badge under Security, then Policies, reads STRICT, and `GET /api/v1/admin/enforcement-settings` with an administrator's token returns `"enforcementMode": "strict"`.

The agent's audit log in the dashboard records each decision: the denied `db:write` appears with `denialReason` set to the same text the SDK printed, the capability, the risk level and the time (that row was read back through the API on the measured run of 2026-09-22). Open `http://localhost:3000` (self-hosted) or the AIM Cloud dashboard, then Agents, then your agent, then its activity. To permit `db:write`, grant it to the agent there.

Want to see the same boundary stop a real attack? The [Demos](DOCUMENTATION_INDEX.md#demos) end with an intentionally vulnerable agent run with and without AIM.

### Notes on the root README's Quick start

The first request after sign-in presents the refresh token `aim-sdk login` saved. A server with Redis records it as revoked, answers with a new one, and the SDK prints a line: `Token rotated successfully. Old refresh token revoked (new id: 461d130d...)`. Without Redis the server logs `Token revocation disabled (no Redis configured)` at startup, and one whose Redis could not be reached logs `Token revocation disabled (Redis unavailable)`; in both cases the server answers with the token it was given and the SDK prints no such line.

`aim-sdk login` uses the OAuth 2.0 device grant (RFC 8628): the CLI prints a code and you approve it on your dashboard's `/device` page. `secure()` generates an Ed25519 keypair and registers the agent with the AIM backend.

The root README tells releases apart by this device sign-in and names no version. aim-sdk 3.0.0 is the first release with it, and aim-sdk 2.0.3 is the last release before it. With 2.0.3, `aim-sdk login` prints no code ([what it prints](#step-3-install-the-aim-sdk-15-seconds)). `aim-sdk --version` prints which release you have.

aim-sdk 3.0.0 and later, like the SDK built from this repository, keeps the sign-in and each agent's keypair in the operating system's key store (the Keychain on macOS, the Secret Service on Linux, the Credential Manager on Windows). `~/.aim/sdk_credentials.json` and `~/.aim/agents/<name>.json` then hold references and no token or key, and a sign-in or key an earlier run left in those files is moved when it is first read. Where no key store can be used, as in a container, or with `AIM_KEY_STORE=file`, those files hold the token and the key, readable by their owner only. The SDK prints which it uses in one line on stderr that starts `Key store:`, and `aim-sdk status` prints it too. aim-sdk 2.0.3 and earlier has no system key store and always uses the files. More: [Credential storage](../sdk/python/README.md#credential-storage).

The SDK built from this repository printed `[OK]` above, as aim-sdk 3.0.0 does, where aim-sdk 2.0.3 prints `✓`. Without the `rich` extra (`pip install aim-sdk`), the same fields print in a panel.

The decorator files a capability request for `db:write`, the server refuses the call, and the agent's audit log records the denial with the same reason. The refusal the root README shows is the one aim-sdk 2.0.3 printed. aim-sdk 2.0.3 also prints `✓ Registered db:write (medium)` after the first line; aim-sdk 3.0.0 and the SDK built from this repository do not.

A stack started from the quickstart defaults has no security policy configured, so there the reason names AIM's built-in `default_policy` where the output above reads 'Capability Violation Detection'. An `ActionDeniedError` is a `PermissionError`, so an existing `except PermissionError` handler catches it.

New to AIM? The [SDK quickstart tutorial](https://opena2a.org/docs/tutorials/sdk-quickstart) walks through this end to end. The same one-line shape works in [Java](../sdk/java/README.md). TypeScript has no `secure()` call: `@opena2a/aim-core` checks a capability against a local policy with no server, and the server client `@opena2a/aim-sdk` registers an agent and verifies each action with separate calls ([TypeScript](../sdk/typescript/README.md#local-mode-with-opena2aaim-core)).

---

<div align="center">

**Next**: [Weather Agent Example →](./examples/weather-agent.md)

[🏠 Back to Home](../README.md) • [📚 All Guides](./DOCUMENTATION_INDEX.md) • [💬 Get Help](https://discord.gg/opena2a)

</div>
