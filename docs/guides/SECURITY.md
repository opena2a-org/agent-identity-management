# 🔒 AIM Security Features & Best Practices

## Overview

AIM implements **complete security** for AI agent identity management with multiple layers of protection against credential theft, unauthorized access, and token compromise.

## Enforcement Modes

AIM supports two enforcement modes that control how security policies are applied across your organization.

### Global Enforcement Mode

Configure at **Settings → Security Policies → Global Enforcement Mode**:

| Mode | Behavior | Use Case |
|------|----------|----------|
| **MONITORING** | Log & alert only, never block | Development, testing, gradual rollout |
| **STRICT** | Enforce policies, block violations | Production environments |

### How Enforcement Mode Affects Policies

```
┌─────────────────────────────────────────────────────────────┐
│                    Action Requested                          │
└─────────────────────────────────────────────────────────────┘
                              │
                              ▼
┌─────────────────────────────────────────────────────────────┐
│              Evaluate Security Policies                      │
│  (Capability Violation, Trust Score, Data Exfiltration...)  │
└─────────────────────────────────────────────────────────────┘
                              │
                              ▼
                  ┌───────────────────┐
                  │ Policy says BLOCK │
                  └───────────────────┘
                              │
          ┌───────────────────┴───────────────────┐
          │                                       │
          ▼                                       ▼
┌─────────────────────┐              ┌─────────────────────┐
│  MONITORING Mode    │              │    STRICT Mode      │
│  ─────────────────  │              │  ─────────────────  │
│  ✅ Allow action    │              │  ❌ Block action    │
│  ✅ Create alert    │              │  ✅ Create alert    │
│  ✅ Log violation   │              │  ✅ Log violation   │
└─────────────────────┘              └─────────────────────┘
```

**Key Principle**: In MONITORING mode, individual policy blocking decisions are **overridden** to allow all actions while still generating alerts for visibility.

### Policy Hierarchy

1. **Agent Verification**: Always enforced (cryptographic identity required)
2. **Global Enforcement Mode**: Determines if policies can block actions
3. **Individual Security Policies**: Evaluated and logged, blocking based on mode

### Example: Capability Violation Detection

```python
# Agent has capability: "db:read"
# Agent attempts: "db:write" (not registered)

# With STRICT mode:
# → Policy evaluates: "Capability violation detected"
# → Action: BLOCKED
# → Alert: Created with severity "high"

# With MONITORING mode:
# → Policy evaluates: "Capability violation detected"
# → Action: ALLOWED (override)
# → Alert: Created with severity "high"
# → Log: "Action allowed by MONITORING mode - logged for review"
```

### Auto-Registration of Capabilities

When using the Python SDK with `@agent.perform_action()`, capabilities are **auto-registered** on first use:

```python
@agent.perform_action(capability="db:write", auto_register=True)  # Default
def write_data():
    pass
```

This means:
- **First call**: Capability auto-registered, action proceeds
- **Subsequent calls**: Capability already exists, normal verification

To disable auto-registration:
```python
@agent.perform_action(capability="db:write", auto_register=False)
def write_data():
    pass
```

### Recommended Workflow

1. **Development**: Use MONITORING mode
   - All actions allowed
   - Collect baseline data on agent behavior
   - Identify capability patterns

2. **Pre-Production**: Review alerts
   - Analyze violation patterns
   - Register missing capabilities
   - Tune policy thresholds

3. **Production**: Switch to STRICT mode
   - Policies enforced
   - Unauthorized actions blocked
   - Alerts for investigation

---

## Priority 1 Security Features (Implemented)

### 1. **Credential Storage**

A source build of the Python SDK keeps the SDK token and each agent's private
key in the operating system's key store where there is one, and in files where
there is none. It prints which one it uses, and `aim-sdk key-store` reports it.
The published 2.0.3 and the TypeScript and Java SDKs use files only.

**In the system key store** (macOS Keychain, Windows Credential Manager, the
Secret Service or KWallet on Linux):
- A copy of `~/.aim/` holds no key and no token. The records are named after the
  folder's path, so a copy elsewhere on the same machine finds none either.
- Files that an earlier version left are moved in on first use. Each file is
  removed only after its record was read back from the key store. A backup made
  before that still holds the key: register a new agent if one may have leaked.
- It does not protect against a program that runs as the same user and that the
  system lets read the entry. No key is bound to hardware.
- Agents saved by the TypeScript SDK in the same home directory are moved too,
  and the TypeScript and Java SDKs then no longer find the SDK token there. Set
  `AIM_KEY_STORE=file` before the first use to share the files with them.
- `AIM_KEY_STORE=system` refuses to run on files. There is no command that
  writes records from the key store back to files.

**In files**: SDK credentials are stored as JSON at `~/.aim/sdk_credentials.json`, and each
registered agent's credentials at `~/.aim/agents/<agent-name>.json`. Each file is
readable only by the owner (`0600`), and the SDK creates `~/.aim/` and `~/.aim/agents/`
as `0700`. When it writes to either folder and finds group or other permissions on it,
it removes those, keeps the owner's, and prints a line naming the folder with its old
and new modes. There is **no** encrypted shadow file.
An earlier `~/.aim/credentials.encrypted` scheme was removed; the SDK migrates
away from any leftover encrypted file.

```python
from aim_sdk import register_agent

# The key is saved in the system key store, or in ~/.aim/agents/my-agent.json (0600).
agent = register_agent(name="my-agent")
```

**Protections**:
- The system key store where there is one; otherwise file permissions `0600` (owner read/write only)
- Short-lived access token; the refresh token is **revocable server-side**
  (dashboard → Developers → Credentials → SDK tokens) and stored server-side only as a SHA-256 hash
- Full revocation and audit trail per token

> **Files are not encrypted at rest.** Without a system key store, credentials are
> plaintext on disk, protected by file permissions. On a single-user machine an encryption key would have lived in the
> same OS keyring beside the file, adding little protection against a process
> running as the user. Whether to re-introduce encryption-at-rest is tracked in
> [#271](https://github.com/opena2a-org/agent-identity-management/issues/271).
> If `~/.aim/` may be backed up or synced, exclude it.

### 2. **Token Expiry Reduction: 365 Days → 90 Days**

**Problem**: Long-lived tokens increase exposure window
**Solution**: Reduced refresh token expiry from 1 year to 90 days

**Before**:
- Refresh token valid for 365 days
- If stolen, attacker has 1 year of access

**After**:
- Refresh token valid for 90 days
- Exposure window reduced by 75%

### 3. **SHA-256 Token Hashing**

**Problem**: Storing plaintext tokens allows direct theft
**Solution**: Store only SHA-256 hashes in database

```go
// Backend never stores plaintext tokens
hasher := sha256.New()
hasher.Write([]byte(refreshToken))
tokenHash := hex.EncodeToString(hasher.Sum(nil))

// Store hash, not token
sdkToken.TokenHash = tokenHash
```

**Security Benefits**:
- ✅ Database compromise doesn't expose tokens
- ✅ Fast lookup for validation
- ✅ Tokens cannot be reconstructed from database

### 4. **Token Rotation on Refresh**

**Problem**: Same token used repeatedly increases risk
**Solution**: Issue new refresh token on every refresh

```http
POST /api/v1/auth/refresh
Content-Type: application/json

{"refreshToken": "old-refresh-abc123"}
```

The response carries a new refresh token, and `rotated` is `true` when the
presented token was retired. `expiresIn` is the access token's lifetime in
seconds: 7200 (2 hours) by default, set by `JWT_ACCESS_TTL` on the server.

```json
{
  "accessToken": "new-access-xyz",
  "refreshToken": "new-refresh-def456",
  "tokenType": "Bearer",
  "expiresIn": 7200,
  "rotated": true
}
```

**Security Benefits**:
- ✅ Old refresh token invalidated after use
- ✅ Stolen old tokens become useless
- ✅ SDK automatically saves new token
- ✅ Transparent to developer

### 5. **Token Revocation System**

**Problem**: No way to invalidate compromised tokens
**Solution**: Complete revocation workflow with dashboard UI

**Revoke Specific Token**:
```http
POST /api/v1/users/me/sdk-tokens/{token-id}/revoke
Authorization: Bearer {access-token}

{
  "reason": "Laptop stolen"
}
```

**Revoke All Tokens** (security breach):
```http
POST /api/v1/users/me/sdk-tokens/revoke-all
Authorization: Bearer {access-token}

{
  "reason": "Security incident - revoking all access"
}
```

**List Active Tokens**:
```http
GET /api/v1/users/me/sdk-tokens
Authorization: Bearer {access-token}
```

**Security Benefits**:
- ✅ Immediate revocation (real-time check)
- ✅ Audit trail (who revoked, when, why)
- ✅ Dashboard UI for non-technical users
- ✅ Bulk revocation for security incidents

### 6. **Token Tracking & Audit Trail**

**Problem**: No visibility into token usage
**Solution**: Complete audit trail with metadata

**Tracked Information**:
- Token ID (JTI claim from JWT)
- SHA-256 hash of token
- User ID and organization ID
- IP address (creation and last use)
- User agent
- Last used timestamp
- Usage count
- Revocation status and reason

**Database Schema**:
```sql
CREATE TABLE sdk_tokens (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL,
    organization_id UUID NOT NULL,
    token_hash TEXT NOT NULL UNIQUE,
    token_id TEXT NOT NULL UNIQUE,
    device_name TEXT,
    ip_address TEXT,
    user_agent TEXT,
    last_used_at TIMESTAMPTZ,
    last_ip_address TEXT,
    usage_count INTEGER DEFAULT 0,
    created_at TIMESTAMPTZ DEFAULT NOW(),
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    revoke_reason TEXT
);
```

**Security Benefits**:
- ✅ Know which tokens are active
- ✅ Detect suspicious patterns (multiple IPs, unusual usage)
- ✅ Compliance reporting (who has access)
- ✅ Forensics after security incident

## Security Comparison: Before vs After

| Feature | Before | After | Improvement |
|---------|--------|-------|-------------|
| **Credential Storage** | Plaintext, default perms | Plaintext, owner-only (`0600`), server-side revocation | ✅ Restricted perms + revocation |
| **Token Expiry** | 365 days | 90 days | ✅ 75% reduction |
| **Token Storage** | N/A | SHA-256 hash only | ✅ New protection |
| **Token Rotation** | No | Yes (every refresh) | ✅ New protection |
| **Revocation** | Not possible | Full system | ✅ New capability |
| **Audit Trail** | None | Complete tracking | ✅ New capability |
| **Risk Level** | MEDIUM-HIGH | LOW | ✅ Significant improvement |

## Best Practices for Developers

### 1. **Never Commit Credentials to Git**

❌ **WRONG**:
```bash
git add .aim/sdk_credentials.json
git commit -m "add config"  # NEVER DO THIS!
```

✅ **CORRECT**:
```bash
# Add to .gitignore
echo ".aim/" >> .gitignore
echo "*.json" >> .gitignore
```

### 2. **Protect the Credential File**

Credentials are stored plaintext at `~/.aim/sdk_credentials.json`, so the file
permissions are the protection. Verify they are owner-only:
```bash
ls -l ~/.aim/sdk_credentials.json
# -rw-------  ← 0600, owner read/write only. Good.
```
If a credential is ever exposed, revoke it server-side (dashboard → Developers → Credentials → SDK tokens)
and re-authenticate with `aim-sdk login`.

### 3. **Rotate Tokens Regularly**

Tokens auto-rotate on refresh, but you can also:

```python
from aim_sdk.oauth import OAuthTokenManager

# Force token refresh
manager = OAuthTokenManager()
new_token = manager.get_access_token()  # Auto-refreshes if needed
```

### 4. **Revoke Tokens When Done**

```python
from aim_sdk.oauth import OAuthTokenManager

# When decommissioning agent or changing machines
manager = OAuthTokenManager()
manager.revoke_token()  # Deletes local credentials + revokes server-side
```

### 5. **Monitor Token Usage**

Check the SDK tokens list (Developers → Credentials → SDK tokens) regularly:
- https://your-aim-instance.com/dashboard/credentials#sdk-tokens
- Review active tokens
- Revoke unknown tokens
- Check for suspicious IPs

### 6. **Use Separate Tokens Per Environment**

❌ **WRONG**: Same SDK download for dev, staging, prod
✅ **CORRECT**: Download SDK separately for each environment

```bash
# Development
aim-cli download --env dev

# Staging
aim-cli download --env staging

# Production
aim-cli download --env prod
```

### 7. **Set Restrictive File Permissions**

```bash
# Ensure credentials are only readable by owner (the SDK already sets 0600)
chmod 600 ~/.aim/sdk_credentials.json
chmod 600 ~/.aim/agents/*.json
```

## Security Incident Response

### Suspected Token Compromise

**Step 1: Immediate Revocation**
```bash
# Via dashboard UI
1. Go to Developers → Credentials → SDK tokens (/dashboard/credentials#sdk-tokens)
2. Click "Revoke all"
3. Enter a reason, such as "Security incident", and confirm
```

**Step 2: Download Fresh SDK**
```bash
1. Sign in to the dashboard again
2. Download new SDK
3. Update all agents with new credentials
```

**Step 3: Audit Trail Review**
```sql
-- Check revoked tokens
SELECT * FROM sdk_tokens
WHERE revoked_at IS NOT NULL
ORDER BY revoked_at DESC;

-- Check usage before revocation
SELECT * FROM sdk_tokens
WHERE user_id = 'your-user-id'
AND last_used_at > NOW() - INTERVAL '24 hours';
```

### Lost/Stolen Device

**Immediate Actions**:
1. Revoke all tokens from another device
2. Change password
3. Review audit logs for suspicious activity
4. Download fresh SDK on new device

### Accidental Git Commit

**Immediate Actions**:
```bash
# 1. Revoke token immediately via dashboard
# 2. Remove from Git history
git filter-branch --tree-filter 'rm -f .aim/sdk_credentials.json' HEAD
git push --force

# 3. Rotate token
# Download fresh SDK
```

## Planned Security Enhancements (Priority 2)

### 1. **Rate Limiting**
- 100 requests per minute per token
- Prevents brute force attacks
- Status: Implementation ready

### 2. **IP Whitelisting**
- Restrict tokens to specific IPs
- Optional per-token setting
- Status: Database schema ready

### 3. **Anomaly Detection**
- Multiple IPs in short time
- New geographic location
- Unusual request patterns
- Status: Data collection ready

### 4. **Dashboard UI for Token Management**
- Visual token list with metadata
- One-click revocation
- Usage graphs and alerts
- Status: Backend endpoints ready

### 5. **Device Fingerprinting**
- Bind token to specific device
- Detect token reuse on different machines
- Status: Database field ready

## Compliance & Auditing

### SOC 2 Compliance

AIM token security supports SOC 2 requirements:

- **Access Control (CC6.1)**: Token-based authentication with revocation
- **Logical Access (CC6.2)**: Unique tokens per user, tracking
- **Change Management (CC8.1)**: Audit trail of token creation/revocation
- **Monitoring (CC7.2)**: Token usage tracking, anomaly detection ready

### GDPR Compliance

- **Right to Access**: Users can list their tokens via API/dashboard
- **Right to Delete**: Token revocation = access removal
- **Data Minimization**: Only essential metadata stored
- **Security (Art. 32)**: Encryption, hashing, audit trails

### HIPAA Compliance

- **Access Control (§164.312(a)(1))**: Unique tokens with expiry
- **Audit Controls (§164.312(b))**: Complete audit trail
- **Integrity (§164.312(c)(1))**: SHA-256 hashing prevents tampering
- **Transmission Security (§164.312(e)(1))**: HTTPS required

## Security Checklist

### For Developers

- [ ] Know that `~/.aim/sdk_credentials.json` and `~/.aim/agents/<agent-name>.json` are plaintext JSON protected by file permissions only (there is no `.encrypted` file)
- [ ] Check file permissions (0o600)
- [ ] Add .aim/ to .gitignore
- [ ] Never commit credentials
- [ ] Use separate tokens per environment
- [ ] Revoke tokens when decommissioning

### For Administrators

- [ ] Enable HTTPS for AIM instance
- [ ] Set up token expiry alerts
- [ ] Monitor token usage dashboards
- [ ] Review audit logs weekly
- [ ] Test revocation workflow
- [ ] Document security incident response
- [ ] Train users on security best practices

### For Security Teams

- [ ] Penetration test token endpoints
- [ ] Audit database encryption at rest
- [ ] Review access control policies
- [ ] Test token rotation mechanisms
- [ ] Verify audit trail completeness
- [ ] Plan incident response procedures
- [ ] Schedule security training

## Reporting Security Issues

**DO NOT** create public GitHub issues for security vulnerabilities.

**Contact**: info@opena2a.org

Response times, the coordinated-disclosure timeline, supported versions, and what we do
and do not offer for a report are all in the repository's single security policy:
[SECURITY.md](../../SECURITY.md). This page does not set its own terms.

## Additional Resources

- [OWASP JWT Security Cheat Sheet](https://cheatsheetseries.owasp.org/cheatsheets/JSON_Web_Token_for_Java_Cheat_Sheet.html)
- [NIST Digital Identity Guidelines](https://pages.nist.gov/800-63-3/)
- [OAuth 2.0 Security Best Practices](https://datatracker.ietf.org/doc/html/draft-ietf-oauth-security-topics)

---

**Last Updated**: October 8, 2025
**Version**: 1.0.0
**Security Level**: Complete
