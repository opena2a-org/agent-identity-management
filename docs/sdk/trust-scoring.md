# 📊 Trust Scoring Guide - 9-Factor Trust Algorithm

Understanding and optimizing your agent's trust score.

## What is Trust Score?

**Trust Score** is a number between **0.0** (no trust) and **1.0** (complete trust) that represents how trustworthy your agent is.

**Why it matters**:
- ✅ **Risk Management**: Low trust = higher risk
- ✅ **Compliance**: Required for SOC 2, HIPAA audits
- ✅ **Automation**: High-trust agents can run unsupervised
- ✅ **Security**: Detects compromised agents

**Example Trust Scores**:
- **0.95+**: Excellent - Ready for production
- **0.80-0.94**: Good - Minor improvements needed
- **0.70-0.79**: Fair - Address low-scoring factors
- **Below 0.70**: Poor - Requires immediate attention

---

## The 9 Factors

Your agent's trust score is calculated from 9 weighted factors that sum to 100%:

```python
Trust Score =
    (0.25 × Verification Status) +
    (0.15 × Uptime & Availability) +
    (0.15 × Action Success Rate) +
    (0.15 × Security Alerts) +
    (0.10 × Compliance Score) +
    (0.05 × Age & History) +
    (0.03 × Drift Detection) +
    (0.02 × User Feedback) +
    (0.10 × Execution Isolation)
```

Implemented in `apps/backend/internal/application/trust_calculator.go`.

## Liveness Status

Not every factor is wired to a live signal source in every AIM deployment. A factor with no data (no data recorded, no wired source, or a failed read) is listed in `excludedFactors`. Per AIP-SPEC §6.1, the weighted mean **leaves it out and redistributes its weight proportionally** across the measured factors. The published score is that mean capped at the 9-factor sum in which each listed factor counts at its placeholder value (0.5, or 0.3 for Execution Isolation): when the cap applies, the listed factors count in the published score at those values. The honest matrix:

| # | Factor | Status today | When not live |
|---|---|---|---|
| 1 | Verification Status | **Live**: `verificationEventRepo.GetAgentStatistics` last 30 days; falls back to `agent.Status` proxy when no events exist | Status-based 0.0-1.0 (always measured) |
| 2 | Uptime & Availability | **Live**: derived from the same verification-event success rate, with a recency boost/penalty | Status-based 0.50-0.98 (always measured) |
| 3 | Action Success Rate | **Live**: `verificationEventRepo.GetAgentStatistics` success rate | Status-based 0.70-0.95 (always measured) |
| 4 | Security Alerts | **Live**: `alertRepo.GetUnacknowledgedByResourceID` + `capabilityRepo.GetViolationsByAgentID` (90-day window). Optional NanoMind TME score blends in at 30% influence when wired. | 1.0 (no penalties applied) |
| 5 | Compliance Score | **Conditional**: requires `ComplianceSnapshotRepository` to be wired AND an AIM-framework snapshot to exist for the agent's organization | **Excluded**: left out of the weighted mean (weight redistributed) and counted at 0.5 in the cap; reported in `excludedFactors` |
| 6 | Age & History | **Live**: bucketed from `agent.CreatedAt` (<7d: 0.30, <30d: 0.50, <90d: 0.75, 90+: 1.0) | N/A (always measured) |
| 7 | Drift Detection | **Conditional**: requires `alertRepo`; a wired repo with zero drift alerts scores 1.0 (measured absence of drift) | **Excluded** when `alertRepo` is nil OR the agent-alert query errors |
| 8 | User Feedback | **Conditional**: requires `UserFeedbackRepository` (wired in production `main.go`) AND at least one feedback row (`POST /api/v1/trust-score/agents/:id/feedback`) | **Excluded** when un-wired, on query error, or with zero feedback rows |
| 9 | Execution Isolation | **Conditional**: requires `IsolationAttestationRepository` to be wired; the agent submits a runtime-isolation attestation via the SDK. An unverified report is capped at `0.65`, and any report older than 90 days scores the baseline | 0.3 low baseline when wired but no attestation, or when the attestation is stale (both deliberate scoring choices, both stay in the composite); **excluded** only when the repository is un-wired |

Implications:

- The composite is a weighted mean over **measured** factors only, with an
  anti-gaming ceiling: `score = min( Σ(w×v included)/Σ(w included), Σ(w×v all 9) )`
  where excluded factors enter the second sum at their neutral placeholders.
  An agent with no compliance snapshot is scored on what was actually measured,
  but withholding data can never RAISE a score above what a neutral measurement
  would give (otherwise never submitting a snapshot would outscore a measured
  0.9 compliance). Poor agents get the honest renormalized value; exclusion no
  longer props them up toward 0.5.
- Example: for an agent verified today whose verifications so far all succeeded,
  with no compliance snapshot, no user feedback and no isolation attestation, the mean of the seven measured factors is 0.881
  and the 9-factor sum with compliance and user feedback at 0.5 is 0.835.
  The published score is 0.835: the two listed factors count in it at 0.5.
- Fresh calculations report the excluded factor names in the `excludedFactors` field of the trust-score, calculate, and breakdown responses; the per-factor values for excluded factors are display placeholders, not measurements. With exclusions present, the breakdown's Σ contributions can exceed `overall` (contributions use the placeholder values).
- An agent with no verification events in the last 30 days has no data for Verification Status, Uptime or Success Rate. Its factors with data then carry under half of the weight, and AIP-SPEC §6.1 (algorithm version 2) calls it **unscored**. `POST /api/v1/trust-score/calculate/:id` and `POST /api/v1/agents/:id/trust-score/recalculate` answer such an agent with `"score": null`, `"scoreStatus": "unscored"` and `"unscoredReason": "insufficient_data"`, and a measured agent with its score and `"scoreStatus": "measured"`; both carry `"algorithmVersion": 2` and `includedWeight`, the weight of the factors with data (0-1). The three factors are listed in `excludedFactors` as `verification`, `uptime` and `success_rate`. `GET /api/v1/trust-score/agents/:id` and `GET /api/v1/agents/:id/trust-score` answer an unscored agent with `"score": null` and the breakdown with `"overall": null`, beside the same fields, whether the server calculates the score for the response or reads the stored one: the stored row holds none of the version-2 fields, and a row whose excluded factors leave under half of the weight is read as unscored. A stored row of a measured agent is answered with its number and without `algorithmVersion`, `scoreStatus` and `includedWeight`. The agent record's `trustScore`, trust score history, the trust score webhook and credential issuance do not carry the state yet: for an unscored agent they hold a number, and it is the number the agent held before the unscored state existed: Verification Status, Uptime and Success Rate count in it at their status-based baselines (1.0, 0.98 and 0.95 for a verified agent), composed with the other factors and capped as every score is. A new verified agent with no verifications, compliance snapshot, feedback or isolation attestation holds 0.82 and a new pending one 0.59. Capability minimum trust scores, trust score policies and credential issuance read that number, so reporting an agent as unscored changes no authorization outcome: a new verified agent stays above the 0.7 a critical-risk capability requires.
- Exclusions caused by an un-wired repository or a failed query are logged as warnings (they indicate a deployment defect: production `main.go` wires all repositories); exclusions from genuinely absent data (no snapshot yet, no feedback yet) are silent, normal lifecycle states. Excluded compliance/feedback also withhold their confidence contribution.
- Reaching the higher trust bands (>0.85) requires either real signal in the conditional factors OR strong showings across the live ones.
- If a trust score looks generous against intuition, check `excludedFactors` first: the score may be riding on fewer measured factors than the breakdown suggests.

### Factor 1: Verification Status (25% weight)

**What it measures**: Percentage of actions successfully verified with Ed25519 signatures

**Calculation**:
```python
verification_status = verified_actions / total_actions
```

**Example**:
- Total actions: 1000
- Verified actions: 1000
- **Score**: 1.0 (100%)

**How to improve**:
- ✅ Always use `agent.verify_capability()` or `@agent.perform_action` decorator
- ✅ Ensure Ed25519 private key is valid
- ✅ Fix authentication errors immediately

**Code Example**:
```python
from aim_sdk import secure

agent = secure("my-agent")

# ✅ GOOD - Capability is automatically verified
@agent.perform_action(capability="data:read", risk_level="low")
def get_data(id: int):
    return {"data": f"Data for {id}"}

# ❌ BAD - Capability not verified (reduces score)
def get_data_unverified(id: int):
    return {"data": f"Data for {id}"}
```

---

### Factor 2: Uptime & Availability (15% weight)

**What it measures**: How often your agent is responsive to verification requests

**Calculation**:
```python
uptime = successful_health_checks / total_health_checks
```

**Example**:
- Health checks: 100
- Successful: 98
- Failed: 2 (network issues)
- **Score**: 0.98 (98%)

**How to improve**:
- ✅ Deploy on reliable infrastructure (Azure, AWS)
- ✅ Implement health check endpoint
- ✅ Monitor with Prometheus/Grafana
- ✅ Set up auto-restart on failure

**Code Example**:
```python
from aim_sdk import secure
from flask import Flask

agent = secure("my-agent")
app = Flask(__name__)

@app.route("/health")
def health():
    """Health check endpoint for monitoring"""
    return {
        "status": "healthy",
        "agent_id": agent.agent_id,
        "trust_score": agent.get_trust_score()["score"]
    }

# Uptime monitoring pings /health every minute
# High uptime → high trust score
```

---

### Factor 3: Action Success Rate (15% weight)

**What it measures**: Percentage of actions that complete successfully

**Calculation**:
```python
success_rate = successful_actions / total_actions
```

**Example**:
- Total actions: 500
- Successful: 485
- Failed: 15
- **Score**: 0.97 (97%)

**How to improve**:
- ✅ Implement error handling in agent code
- ✅ Validate inputs before processing
- ✅ Use retries for transient failures
- ✅ Monitor and fix recurring errors

**Code Example**:
```python
from aim_sdk import secure
import requests

agent = secure("weather-agent")

@agent.perform_action(capability="weather:fetch", risk_level="low")
def get_weather(city: str) -> dict:
    """
    Get weather with error handling
    Prevents failed capabilities from lowering trust score
    """
    try:
        response = requests.get(
            "https://api.openweathermap.org/data/2.5/weather",
            params={"q": city, "appid": os.getenv("OPENWEATHER_API_KEY")},
            timeout=5  # Prevent hanging
        )
        response.raise_for_status()
        return response.json()

    except requests.exceptions.Timeout:
        # Handle timeout gracefully
        return {"error": "Timeout", "city": city}

    except requests.exceptions.HTTPError as e:
        # Handle HTTP errors
        return {"error": str(e), "city": city}

# Graceful error handling → high success rate → high trust score
```

---

### Factor 4: Security Alerts (15% weight)

**What it measures**: Cumulative security impact from violations and alerts

**Calculation** (Cumulative Impact Model):
```python
score = 1.0

# Each violation reduces score based on severity
for violation in violations_last_90_days:
    if violation.severity == "CRITICAL":
        impact = 0.25
    elif violation.severity == "HIGH":
        impact = 0.10
    elif violation.severity == "MEDIUM":
        impact = 0.05
    elif violation.severity == "LOW":
        impact = 0.02

    # Blocked violations have 50% impact (system prevented the attack)
    if violation.was_blocked:
        impact *= 0.5

    score -= impact

security_score = max(0.0, score)
```

**Example** (4 HIGH blocked + 4 HIGH allowed + 4 MEDIUM allowed):
- 4 blocked HIGH: 4 × 0.10 × 0.5 = -0.20
- 4 allowed HIGH: 4 × 0.10 = -0.40
- 4 allowed MEDIUM: 4 × 0.05 = -0.20
- **Score**: 1.0 - 0.80 = **0.20 (20%)**

**Violation Impact Table**:
| Severity | Base Impact | Blocked Impact | Notes |
|----------|-------------|----------------|-------|
| **Critical** | -0.25 | -0.125 | Compromised keys, data breach |
| **High** | -0.10 | -0.05 | Unauthorized actions, capability violations |
| **Medium** | -0.05 | -0.025 | Rate limits, suspicious parameters |
| **Low** | -0.02 | -0.01 | Minor anomalies, warnings |

**Key Features**:
- **Cumulative**: More violations = lower score (unlike threshold-based)
- **90-day window**: Old violations age out after 90 days
- **Block credit**: Blocked attacks get 50% reduced penalty (system worked!)

**How to improve**:
- ✅ Rotate keys regularly (every 90 days)
- ✅ Monitor for unusual activity
- ✅ Implement rate limiting
- ✅ Use least-privilege access
- ✅ Respond to alerts immediately

**Code Example**:
```python
from aim_sdk import secure

agent = secure("database-agent")

# Monitor for security alerts
def check_security_alerts():
    """Flag the agent when alerts are lowering its trust score"""
    result = agent.get_trust_score()

    if result["factors"]["securityAlerts"] < 0.75:
        print(f"🚨 Security alerts factor is {result['factors']['securityAlerts']:.2f}")
        # Review the alerts in the dashboard and acknowledge or resolve each one

# Run daily
check_security_alerts()
```

The SDK has no method that lists alerts. The dashboard shows them, and
`GET /api/v1/agents/{id}/alerts` returns them.

---

### Factor 5: Compliance Score (10% weight)

**What it measures**: Adherence to compliance policies (SOC 2, HIPAA, GDPR)

**Calculation**:
```python
compliance_score = compliant_actions / total_actions_requiring_compliance
```

**Example**:
- Actions requiring compliance logging: 200
- Properly logged: 200
- Missing logs: 0
- **Score**: 1.0 (100%)

**Compliance Requirements**:
| Standard | Requirements | AIM Support |
|----------|--------------|-------------|
| **SOC 2** | Audit trail, access controls | ✅ Automatic |
| **HIPAA** | PHI access logging, encryption | ✅ Automatic |
| **GDPR** | Data access logging, right to be forgotten | ✅ Automatic |

**How to improve**:
- ✅ Enable compliance logging (on by default)
- ✅ Export compliance reports monthly
- ✅ Classify data properly (PII, PHI, etc.)
- ✅ Implement data retention policies

**Compliance reports**: the SDK does not export them. An organization admin
exports one from the dashboard, or with `GET /api/v1/compliance/export` and an
admin's access token.

---

### Factor 6: Age & History (5% weight)

**What it measures**: How long the agent has been operating successfully

**Calculation**:
```python
days_active = (now - agent_created_at).days

if days_active < 7:
    age_score = 0.30
elif days_active < 30:
    age_score = 0.50
elif days_active < 90:
    age_score = 0.75
else:
    age_score = 1.0
```

**Example**:
- Agent age: 5 days
- **Score**: 0.30 (new agent)

**How it improves over time**:
| Age | Score |
|-----|-------|
| < 7 days | 0.30 |
| 7-30 days | 0.50 |
| 30-90 days | 0.75 |
| 90+ days | 1.00 |

**How to improve**:
- ⏰ **Wait**: Score automatically improves as agent ages
- ✅ Maintain high uptime and success rate
- ✅ Avoid security alerts
- ✅ Run agent continuously

**Note**: New agents start with lower trust scores. This is intentional - trust must be earned over time.

---

### Factor 7: Drift Detection (3% weight)

**What it measures**: Changes in agent behavior patterns

**Calculation**:
```python
if behavioral_change_detected:
    drift_score = 0.0
else:
    drift_score = 1.0
```

**What AIM monitors**:
- Action frequency patterns
- Parameter distributions
- Response times
- Error rates
- New action types

**Example**:
- Normal: 100 API calls/hour
- Suddenly: 10,000 API calls/hour
- **Alert**: Behavioral drift detected
- **Score**: 0.0 (until investigated)

**How to improve**:
- ✅ Gradual changes (not sudden spikes)
- ✅ Document expected behavior changes
- ✅ Acknowledge drift alerts in dashboard
- ✅ Investigate anomalies promptly

**Code Example**:
```python
from aim_sdk import secure

agent = secure("api-agent")

# Monitor for drift
def monitor_behavioral_drift():
    """Check for unexpected behavior changes"""
    result = agent.get_trust_score()

    if result["factors"]["driftDetection"] < 1.0:
        print(f"⚠️  Drift detection factor is {result['factors']['driftDetection']:.2f}")
        # Review the drift alert in the dashboard; acknowledge it there if the
        # change was expected

# Run daily
monitor_behavioral_drift()
```

The SDK has no method to list or acknowledge drift events; both are dashboard
actions.

---

### Factor 8: User Feedback (2% weight)

**What it measures**: Explicit feedback from users about agent performance

**Calculation**:
```python
positive_feedback = thumbs_up_count
negative_feedback = thumbs_down_count

if negative_feedback > 5:
    feedback_score = 0.0
elif negative_feedback > 2:
    feedback_score = 0.50
elif positive_feedback > 10:
    feedback_score = 1.0
else:
    feedback_score = 0.75
```

**Example**:
- Positive feedback: 25
- Negative feedback: 1
- **Score**: 1.0 (100%)

**How to collect feedback**: feedback is a user's rating, so it is submitted
with a user's access token, not with the agent's credentials. The SDK has no
method that records a rating; call the REST route from the application that
signs your users in:

```python
import requests

def submit_user_feedback(aim_url: str, user_token: str, agent_id: str, rating: int, comment: str):
    """Record a 1-5 rating of the agent from a signed-in AIM user"""
    response = requests.post(
        f"{aim_url}/api/v1/trust-score/agents/{agent_id}/feedback",
        headers={"Authorization": f"Bearer {user_token}"},
        json={"rating": rating, "comment": comment},
        timeout=10,
    )
    response.raise_for_status()

# In your chatbot UI
# "Was this helpful? 👍 👎"
# If 👍: submit_user_feedback(aim_url, user_token, agent.agent_id, 5, "Very helpful!")
# If 👎: submit_user_feedback(aim_url, user_token, agent.agent_id, 1, "Incorrect information")
```

**How to read feedback**: `get_user_feedback()` returns the counts this factor
is calculated from (`total`, `positiveCount`, `negativeCount`), the
`neutralCount` and the average rating (`None` when the agent has no ratings).
It calls `GET /api/v1/agents/{id}/feedback`, which returns no rating's comment
and not the user who left it.

```python
summary = agent.get_user_feedback()
print(f"{summary['positiveCount']} positive, {summary['negativeCount']} negative "
      f"of {summary['total']} ratings")
```

---

### Factor 9: Execution Isolation (10% weight)

**What it measures**: The runtime isolation posture the agent self-attests via the SDK: sandbox type, network isolation, filesystem isolation, and process isolation. Higher isolation bounds the blast radius if the agent is compromised.

**Calculation**: Computed in `calculateExecutionIsolation` from the agent's most recent isolation attestation. With no attestation present (the default), the score is `0.3`, deliberately low so that not reporting isolation costs trust, incentivizing operators to attest.

Two gates sit between the stored attestation and the score. Both are applied on **read**: the stored row always keeps the honest posture score, because the table records what the agent claimed and the scorer decides what the claim is worth.

| Gate | Rule |
| --- | --- |
| **Unverified ceiling** | An attestation that no independent source has corroborated scores `min(posture, 0.65)`. |
| **90-day expiry** | An attestation whose `reported_at` is more than 90 days old scores the `0.3` baseline, verified or not. |

**The `0.65` ceiling is derived, not chosen.** It is exactly `ScoreIsolation(docker, namespace, readonly, seccomp)`, the commodity-container tier: `0.20 + 0.15 + 0.20 + 0.10`. An unverified claim is worth no more than the posture it is cheapest to claim; anything above that tier (a VM, a TEE, an airgap) is a statement about infrastructure AIM cannot see, so it has to be earned rather than asserted. Because the ceiling is computed from the posture enum rather than written down, retuning those weights moves the ceiling with the tier it names; a test pins today's value so the move is a deliberate edit.

In practice this means **an agent reporting `firecracker + airgap + readonly + full` scores the same `0.65` as an agent reporting an ordinary hardened container**. Lying about the posture buys nothing. Reporting *honestly and badly* still costs you what it should: the ceiling is a `min()`, so an agent that truthfully reports no isolation keeps its `0.0` and is not lifted anywhere.

**The 90-day expiry is uniform.** A posture describes a running deployment, and deployments move; a claim made once and never renewed describes a machine that may no longer exist. Exempting verified rows would let a single verification prop the factor up indefinitely, which is the failure the expiry exists to close. Expiry is scored as the `0.3` baseline, **not** as a missing-data exclusion. A stale attestation is data we have chosen not to credit, and redistributing the factor's weight would hand the agent back exactly what it lost by letting the attestation rot. Re-attesting restores the score immediately.

**Verification has no write path yet.** `isolation_attestations` carries `verified` / `verified_by` / `verified_at`, and today every row is `verified = false`: the ingest path hard-sets it, the `INSERT` writes the literal `FALSE`, and no endpoint can set it. So the `0.65` ceiling is the effective maximum for this factor for every agent, and will be until an independent verification source ships. `verified` is bound to the **row**, not the agent: a re-attestation supersedes its predecessor and starts unverified, so verification never carries forward across a redeploy. When a source does arrive, TEE attestation and orchestrator/host metadata may set it; an **HMA static scan may not** (it reads the declared surface, not the running one, so it would launder a second self-report into a verification), and the **SDK never** (it is the self-report under check).

**Closed 2026-08-30: the SDK path is the contract.** The SDK `attestIsolation` method (`AIMClient.ts:729`, `client.py:2427`, `AIMClient.java:1698`) POSTs to `/api/v1/sdk-api/agents/<id>/isolation-attestation`. The backend previously registered only `/api/v1/sdk-api/agents/:id/isolation`, so every SDK call 404'd, the `isolation_attestations` table stayed near-empty, and most agents read the `0.3` baseline regardless of posture. Per the recorded architecture decision of 2026-08-29 the SDK path is canonical and is now registered on the same handler; `/api/v1/sdk-api/agents/:id/isolation` remains as a deprecated alias. **Rows only start landing for agents running an SDK build that reaches a backend carrying this fix**. Scores for agents talking to an older deployment stay at the baseline. Background and the external-attestation source hierarchy are in [docs/specs/execution-isolation-v1.md](../specs/execution-isolation-v1.md).

**Why external attestation is still the goal**: an agent claiming "I'm in a hardened container" proves nothing on its own: a compromised agent would claim the same thing. The ceiling bounds what the unproven claim can earn; it does not turn the claim into a measurement. The signal must ultimately come from outside the agent (orchestrator security context or TEE attestation). The SDK collects the attestation; downstream verification is what makes the score load-bearing.

**How to improve**:
- ✅ Run the agent inside a sandbox (container, VM, or TEE)
- ✅ Drop unneeded Linux capabilities; pin a seccomp profile
- ✅ Use read-only rootfs + tmpfs scratch where possible
- ✅ Apply an egress allowlist limited to declared MCP destinations
- ✅ Receive credentials through a short-TTL broker rather than long-lived env vars
- ✅ Submit the isolation attestation through the SDK so the factor stops reading the `0.3` default
- ✅ Re-submit it at least every 90 days (a posture that expires drops you back to `0.3`)
- ⛔ Do not inflate the posture: everything above the commodity-container tier is capped at `0.65` until it can be verified, so an exaggerated claim scores the same as an accurate one and misleads your own operators

This factor was added as Factor 9 in the 9-factor revision; the 8-factor version of this document predated it. Issue #137 tracks the design of the full external-attestation scoring path that makes this factor's signal trustworthy end to end.

---

## Viewing Trust Score

### Simple Trust Score

```python
from aim_sdk import secure

agent = secure("my-agent")

# Get overall trust score
result = agent.get_trust_score()
if result["score"] is None:
    # Unscored: the factors with data carry under half of the weight
    print(f"Trust Score: unscored ({result['unscoredReason']})")
else:
    print(f"Trust Score: {result['score']:.2f}")  # 0.95
```

`score` is `None` for an unscored agent, such as one with no verification events
in the last 30 days: check for it before you format the score or compare it with
a threshold, as the examples on this page do. The answer then carries
`scoreStatus` (`"unscored"`), `unscoredReason`, `algorithmVersion` and
`includedWeight`.

`get_trust_score()` reads `GET /api/v1/agents/{id}/trust-score`. It returns
`agentId`, `agentName`, `score`, `factors`, `calculatedAt` and, when one or more
factors had no data, `excludedFactors`, which names them (see [Liveness Status](#liveness-status)). Pass another agent's ID to read
an agent in your organization: `agent.get_trust_score("uuid-of-other-agent")`.

### Detailed Breakdown

```python
from aim_sdk import secure

agent = secure("my-agent")

result = agent.get_trust_score()

if result["score"] is None:
    print("Overall Trust Score: unscored")
else:
    print(f"Overall Trust Score: {result['score']:.2f}")
print("\nFactor Breakdown:")
for factor, score in result['factors'].items():
    print(f"  {factor}: {score:.2f}")
```

**Output**:
```
Overall Trust Score: 0.94

Factor Breakdown:
  verificationStatus: 0.98
  uptime: 1.00
  successRate: 0.98
  securityAlerts: 1.00
  compliance: 1.00
  age: 0.75
  driftDetection: 1.00
  userFeedback: 1.00
  executionIsolation: 0.65
```

The output is for a verified agent 30 to 90 days old, 98% of whose verifications in the last 30
days succeeded, the latest within a day, with an AIM compliance snapshot of 100 for its
organization, more than ten positive ratings and an unverified isolation attestation (held to 0.65).

---

## Improving Trust Score

### Step 1: Identify Low-Scoring Factors

```python
from aim_sdk import secure

agent = secure("my-agent")

# Get breakdown
result = agent.get_trust_score()

# Find low-scoring factors
low_factors = {
    factor: score
    for factor, score in result['factors'].items()
    if score < 0.75
}

if low_factors:
    print("⚠️  Low-scoring factors:")
    for factor, score in low_factors.items():
        print(f"  - {factor}: {score:.2f}")
else:
    print("✅ All factors above 0.75!")
```

### Step 2: Address Each Factor

```python
from aim_sdk import secure

agent = secure("my-agent")

def improve_trust_score():
    """Systematic trust score improvement"""
    factors = agent.get_trust_score()['factors']

    # Factor 1: Verification Status
    if factors['verificationStatus'] < 0.95:
        print("❌ Low verification status")
        print("   → Add @agent.perform_action decorators to all functions")

    # Factor 2: Uptime
    if factors['uptime'] < 0.95:
        print("❌ Low uptime")
        print("   → Deploy on more reliable infrastructure")
        print("   → Implement auto-restart on failure")

    # Factor 3: Success Rate
    if factors['successRate'] < 0.95:
        print("❌ Low success rate")
        print("   → Review recent failed actions in the agent's audit log (dashboard)")

    # Factor 4: Security Alerts
    if factors['securityAlerts'] < 1.0:
        print("❌ Security alerts detected")
        print("   → Review the agent's alerts in the dashboard and resolve them")

    # Factor 5: Compliance
    if factors['compliance'] < 1.0:
        print("❌ Compliance issues detected")
        print("   → Ensure all sensitive actions are logged")

    # Factor 6: Age
    if factors['age'] < 0.75:
        print("⏰ New agent")
        print("   → Trust score will improve over time")

    # Factor 7: Drift Detection
    if factors['driftDetection'] < 1.0:
        print("❌ Behavioral drift detected")
        print("   → Check the Drift Score card on the agent detail page (Trust tab)")
        print("   → Real-time per-event telemetry is on the agent.drift_score OTel gauge (Grafana)")
        print("   → Acknowledge expected changes")

    # Factor 8: User Feedback
    if factors['userFeedback'] < 0.75:
        print("❌ Negative user feedback")
        print("   → Review user complaints")
        print("   → Improve agent responses")

    # Factor 9: Execution Isolation
    if factors['executionIsolation'] < 0.5:
        print("❌ Low execution isolation")
        print("   → Attest the agent's sandbox with agent.attest_isolation()")

# Run weekly
improve_trust_score()
```

---

## Trust Score Thresholds

### Per-Capability Trust Enforcement (Server)

On the AIM server, each capability definition has a `minTrustScore` field. When the SDK verifies an action (`POST /api/v1/sdk-api/verifications`, also `POST /api/v1/agents/:id/verify-capability`) and the capability is among the agent's grants, the server compares the agent's trust score with the minimum of the definition of the action requested. In an organization in strict enforcement mode, an agent below the minimum is denied the action even though the capability is granted. In monitoring mode the action is allowed, as it is for every other check.

Thresholds by risk level:

| Risk Level | Min Trust Score |
|------------|----------------|
| low        | 0.0 (no gate)  |
| medium     | 0.3            |
| high       | 0.5            |
| critical   | 0.7            |

The definition used is the organization's own for that capability, else the core one; a capability with no definition has no minimum. `GET /api/v1/capabilities` lists the definitions with their minimums. The server registers no API route that changes a minimum.

### Delegation Trust Attenuation

When agents delegate to other agents, trust decays through the chain. Each delegation hop multiplies the effective trust by an attenuation factor (default: 0.8). The chain becomes invalid if trust drops below a minimum floor (default: 0.3).

Example: Agent A (trust 1.0) delegates to Agent B, which delegates to Agent C:
- Agent A: 1.0
- Agent B: 1.0 x 0.8 = 0.8
- Agent C: 0.8 x 0.8 = 0.64

The AIM server stores a `trustAttenuationFactor` and a `minDelegatedTrustScore` for each delegation and applies both when it verifies a chain of its delegations with `POST /api/v1/a2a/delegations/verify`: the trust starts at the root delegator's trust score, every delegation multiplies it by its own factor, and a later delegation cannot lower the floor an earlier one set. The TypeScript SDK's `verifyDelegationChain()` applies the factor and the floor its caller passes in its options, `trustAttenuation` and `minDelegatedTrust`, and not values carried on a delegation, which its signature does not cover. A chain whose delegations carry either value fails unless the caller passes the matching option. See Delegation Trust Attenuation in [the A2A guide](../guides/A2A.md).

### Production Readiness

```python
from aim_sdk import secure

agent = secure("production-agent")

def check_production_readiness():
    """Verify agent is ready for production"""
    score = agent.get_trust_score()["score"]

    if score is None:
        print("❌ NOT READY - Unscored: no verifications recorded in the last 30 days")
        return False

    if score >= 0.95:
        print("✅ PRODUCTION READY - Excellent trust score")
        return True
    elif score >= 0.80:
        print("⚠️  CAUTION - Good trust score, minor improvements recommended")
        return True
    elif score >= 0.70:
        print("❌ NOT READY - Fair trust score, address issues before production")
        return False
    else:
        print("❌ NOT READY - Poor trust score, requires immediate attention")
        return False

# Check before deployment
if check_production_readiness():
    deploy_to_production()
else:
    print("Fix trust score issues first")
```

### Automated Actions by Trust Score

```python
from aim_sdk import secure

agent = secure("my-agent")

@agent.perform_action(capability="sensitive:execute", risk_level="high")
def sensitive_action(data):
    """Sensitive capability with trust score check"""
    score = agent.get_trust_score()["score"]

    if score is None:
        # Unscored - no verifications on record yet: require approval
        return await_approval(data)

    if score >= 0.90:
        # High trust - execute immediately
        return execute_action(data)
    elif score >= 0.75:
        # Medium trust - require approval
        return await_approval(data)
    else:
        # Low trust - block execution
        raise PermissionError("Trust score too low for this action")
```

---

## Monitoring Trust Score Over Time

### Track Historical Trends

```python
from aim_sdk import secure
import matplotlib.pyplot as plt

agent = secure("my-agent")

# Get the last 30 recorded trust score changes (newest first)
history = agent.get_trust_score_history(limit=30)["history"]

# Plot trend, oldest first
entries = list(reversed(history))
dates = [h['timestamp'] for h in entries]
scores = [h['trustScore'] for h in entries]

plt.plot(dates, scores)
plt.xlabel("Date")
plt.ylabel("Trust Score")
plt.title("Trust Score Trend (Last 30 Changes)")
plt.ylim(0, 1)
plt.axhline(y=0.95, color='g', linestyle='--', label='Excellent (0.95)')
plt.axhline(y=0.80, color='y', linestyle='--', label='Good (0.80)')
plt.axhline(y=0.70, color='r', linestyle='--', label='Fair (0.70)')
plt.legend()
plt.show()
```

### Set Up Alerts

```python
from aim_sdk import secure

agent = secure("my-agent")

def monitor_trust_score():
    """Alert when trust score drops"""
    score = agent.get_trust_score()["score"]

    if score is None:
        # Unscored: no verifications recorded in the last 30 days
        send_warning_alert("⚠️  Agent is unscored: no recent verifications")
    elif score < 0.70:
        send_critical_alert(f"🚨 Trust score critically low: {score}")
    elif score < 0.80:
        send_warning_alert(f"⚠️  Trust score below threshold: {score}")

# Run every hour
schedule.every().hour.do(monitor_trust_score)
```

---

## Examples

### Complete Trust Score Monitoring

```python
from aim_sdk import secure
from datetime import datetime
import json

agent = secure("production-agent")

def comprehensive_trust_check():
    """Complete trust score analysis"""
    print("=" * 60)
    print(f"Trust Score Report - {datetime.now()}")
    print("=" * 60)

    # Get detailed breakdown
    result = agent.get_trust_score()

    # Overall score
    overall = result['score']
    if overall is None:
        print("\n📊 Overall Trust Score: unscored")
    else:
        print(f"\n📊 Overall Trust Score: {overall:.3f}")

    if overall is None:
        status = "⚪ UNSCORED"
    elif overall >= 0.95:
        status = "✅ EXCELLENT"
    elif overall >= 0.80:
        status = "✅ GOOD"
    elif overall >= 0.70:
        status = "⚠️  FAIR"
    else:
        status = "❌ POOR"

    print(f"   Status: {status}")

    # Factor breakdown
    print("\n📋 Factor Breakdown:")
    print("-" * 60)

    factors = result['factors']
    for factor, score in factors.items():
        weight = {
            'verificationStatus': 0.25,
            'uptime': 0.15,
            'successRate': 0.15,
            'securityAlerts': 0.15,
            'compliance': 0.10,
            'age': 0.05,
            'driftDetection': 0.03,
            'userFeedback': 0.02,
            'executionIsolation': 0.10
        }[factor]

        contribution = score * weight

        # Status emoji
        if score >= 0.95:
            emoji = "✅"
        elif score >= 0.75:
            emoji = "⚠️ "
        else:
            emoji = "❌"

        print(f"{emoji} {factor:25} {score:5.2f}  (Weight: {weight:5.2%}, Contrib: {contribution:.3f})")

    # Recommendations
    print("\n💡 Recommendations:")
    print("-" * 60)

    if factors['verificationStatus'] < 0.95:
        print("  • Add verification to all actions")

    if factors['successRate'] < 0.95:
        print("  • Improve error handling")

    if factors['securityAlerts'] < 1.0:
        print("  • Resolve active security alerts")

    if factors['age'] < 0.75:
        print("  • Continue running agent (trust improves with age)")

    if all(v >= 0.95 for v in factors.values()):
        print("  ✅ All factors excellent! No improvements needed.")

    print("\n" + "=" * 60)

# Run daily report
comprehensive_trust_check()
```

---

## Best Practices

### 1. Monitor Trust Score Daily

```python
# ✅ GOOD - Check trust score every day
def daily_trust_check():
    score = agent.get_trust_score()["score"]
    if score is None:
        send_alert("Trust score: unscored (no recent verifications)")
    elif score < 0.80:
        send_alert(f"Trust score: {score:.2f}")

schedule.every().day.at("09:00").do(daily_trust_check)
```

### 2. Fix Low Factors Immediately

```python
# ✅ GOOD - Respond to low factors promptly
result = agent.get_trust_score()

for factor, score in result['factors'].items():
    if score < 0.70:
        investigate_and_fix_immediately(factor, score)
```

### 3. Track Trends Over Time

```python
# ✅ GOOD - Monitor trends, not just current score
history = agent.get_trust_score_history(limit=7)["history"]

# Check if trending down
if is_trending_down(history):
    investigate_cause()
```

---

## Next Steps

- **[Python SDK Guide →](./python.md)** - Complete SDK reference
- **[Authentication Guide →](./authentication.md)** - Ed25519 cryptography
- **[Auto-Detection Guide →](./auto-detection.md)** - MCP server discovery

---

<div align="center">

[🏠 Back to Home](../../README.md) • [📚 SDK Documentation](./index.md) • [💬 Get Help](https://discord.gg/opena2a)

</div>
