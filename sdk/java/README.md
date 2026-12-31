# [AIM Java SDK](https://opena2a.org/agent-identity-management)

Cryptographic identity, capability authorization, and audit trails for Java AI agents. Apache 2.0.

[![License: Apache-2.0](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](../../LICENSE)

Part of [Agent Identity Management (AIM)](../../README.md). Managed hosting at [aim.opena2a.org/get-started](https://aim.opena2a.org/get-started); self-host via the [main README](../../README.md#install-aim-self-hosted).

## Quick start

Add [`org.opena2a:aim-sdk`](#maven) to your build, then register an agent and protect a call:

```java
import org.opena2a.aim.client.AIMClient;

AIMClient agent = AIMClient.secure("my-first-agent");

User user = agent.performAction("db:read", "users_table", () ->
    userRepository.findById(userId)
);
```

`secure()` generates an Ed25519 keypair, registers the agent, and stores credentials at `~/.aim/`. `performAction()` signs every invocation, has the server check it against the capabilities granted to the agent and the organization's security policies, and records the outcome in the audit log. That check is step 1 of the server's 5-step Fine-Grained Authorization engine, which then runs the attribute, context and chain checks of the agent's FGA policy for the capability, or of the default policy when it has none, and hands HIGH and MEDIUM risk calls to the intent check.

For declarative security, use `@SecureAction` with AspectJ:

```java
import org.opena2a.aim.annotations.SecureAction;
import org.opena2a.aim.client.RiskLevel;

public class UserService {
    @SecureAction(capability = "db:read", resource = "users_table")
    public User getUserById(String id) {
        return userRepository.findById(id);
    }

    @SecureAction(capability = "payment:process", resource = "stripe", riskLevel = RiskLevel.HIGH)
    public PaymentResult processPayment(PaymentRequest request) {
        return paymentService.process(request);
    }
}
```

## Installation

### Maven

Add the dependency to your `pom.xml`:

```xml
<dependency>
    <groupId>org.opena2a</groupId>
    <artifactId>aim-sdk</artifactId>
    <version>2.0.0</version>
</dependency>
```

The `sdk-java-v2.0.0` release tag of this repository publishes 2.0.0 to Maven Central, and no earlier version is there. When Maven does not find 2.0.0, that tag is not published yet: build the SDK from source instead. From the repository root, `mvn install` compiles the SDK, runs its tests and places `org.opena2a:aim-sdk:2.0.0` in your local Maven repository:

```bash
cd sdk/java
mvn install
```

### Configure credentials

The SDK reads credentials from environment variables first, then `~/.aim/sdk_credentials.json`.

```bash
export AIM_URL=https://aim.opena2a.org
export AIM_REFRESH_TOKEN=your-refresh-token
```

Or place a credentials file at `~/.aim/sdk_credentials.json` (mode 0600):

```json
{
    "aimUrl": "https://aim.opena2a.org",
    "refreshToken": "your-refresh-token",
    "sdkTokenId": "your-sdk-token-id"
}
```

The SDK signs in with the refresh token. Without one, a client ID and secret (`AIM_CLIENT_ID` and `AIM_CLIENT_SECRET`, or `clientId` and `clientSecret`) are refused with `AuthenticationException` before any request is sent: AIM's token route does not accept them.

To download pre-configured credentials: log in to the AIM dashboard, open Developers → SDK & docs (`/dashboard/sdk`) and click "Download Java SDK". The downloaded `aim-sdk-java-v<version>.zip` unpacks into an `aim-sdk-java` folder; copy its `.aim/sdk_credentials.json` to `~/.aim/sdk_credentials.json`:

```bash
# Extract the newest aim-sdk-java-v*.zip in ~/Downloads (an earlier download can still be there)
cd ~/Downloads
unzip "$(ls -t aim-sdk-java-v*.zip | head -n 1)"
mkdir -p ~/.aim && cp aim-sdk-java/.aim/sdk_credentials.json ~/.aim/sdk_credentials.json
chmod 600 ~/.aim/sdk_credentials.json
```

## API reference

### Registration

```java
// Auto-detected agent type
AIMClient agent = AIMClient.secure("my-agent");

// With declared capabilities and explicit agent type
AIMClient agent = AIMClient.secure(
    "my-agent",
    Arrays.asList("db:read", "api:call", "email:send"),
    AgentType.CUSTOM
);
```

### Verifying capabilities

```java
// Pre-check without executing
VerificationResult result = agent.verifyCapability("db:read", "users_table");
if (result.isVerified()) {
    User user = userRepository.findById(userId);
} else {
    System.err.println("Denied: " + result.getStatus());
}

// Execute with automatic verification
User user = agent.performAction("db:read", "users_table", () ->
    userRepository.findById(userId)
);

// Explicit risk level
PaymentResult payment = agent.performAction(
    "payment:process", "stripe_api", RiskLevel.HIGH,
    () -> paymentService.process(request)
);
```

To state what a call is for, pass a declared purpose as the last argument of the longest `verifyCapability` overload (in the source of this repository, built from `sdk/java`):

```java
VerificationResult result = agent.verifyCapability(
    "db:read", "users_table", RiskLevel.LOW, null, false, 300,
    "Summarise open tickets for the weekly report");
```

The purpose is the agent's own statement, free text of at most 280 characters. AIM does not verify it and makes no decision from it. The server drops it unless the deployment stores declared purposes (`AIM_STORE_DECLARED_PURPOSE=true`). `null`, and every other overload, sends the request the SDK always sent.

### `@SecureAction` annotation (AspectJ)

Wire the aspect once at startup:

```java
import org.opena2a.aim.annotations.SecureActionAspect;

AIMClient agent = AIMClient.secure("my-agent");
SecureActionAspect.setClient(agent);
```

Then annotate methods:

```java
@SecureAction(
    capability = "db:delete",
    resource = "users_table",
    riskLevel = RiskLevel.CRITICAL,
    jitAccess = true,
    jitTimeout = 300
)
public void deleteUser(String userId) {
    userRepository.deleteById(userId);
}
```

For Spring Boot:

```java
@Configuration
@EnableAspectJAutoProxy
public class SecurityConfig {
    @Bean
    public AIMClient aimClient() {
        return AIMClient.secure("my-spring-agent");
    }

    @PostConstruct
    public void configureAspect() {
        SecureActionAspect.setClient(aimClient());
    }
}
```

### Risk levels

| Level | Approval | When to use |
|---|---|---|
| `LOW` | None | Read operations, safe actions |
| `MEDIUM` | None | Write operations, data modification |
| `HIGH` | None unless `jitAccess` | Sensitive operations |
| `CRITICAL` | `jitAccess = true` | Destructive operations |

### JIT access

`jitAccess = true` sends the verification with the just-in-time flag (`"jit_access": true` in its context). In an organization in strict mode, a call AIM would deny becomes an approval request in the AIM dashboard, and the method is held until an administrator decides. A call AIM allows, because the agent is granted the capability, is approved at once and nobody is asked. In an organization in monitoring mode nothing waits for an administrator, and the flag changes nothing. While the request is pending, the method runs only after an administrator approves. A denial throws `ActionDeniedException`. A request still undecided after `jitTimeout` seconds (60 unless the annotation sets it) throws `JITAccessTimeoutException`, a `VerificationException` that holds the verification ID and the timeout; the time is checked between reads of the decision, which are 2 to 10 seconds apart, so the exception can come that much later. When AIM cannot be reached or its answer cannot be read, the call throws `VerificationException`. With no client set by `SecureActionAspect.setClient`, a method with `jitAccess = true` throws `ConfigurationException`. In none of these cases is the method run. An administrator can approve or deny the request on the dashboard's JIT Access Requests page for one hour after it is created; after that the request has expired, the page shows it as expired with no Approve or Deny button, and the agent must ask again. A decision is final.

### MCP server integration

```java
import org.opena2a.aim.integrations.mcp.MCPIntegration;
import org.opena2a.aim.integrations.mcp.MCPServerInfo;

// Register an MCP server
MCPServerInfo server = MCPIntegration.registerServer(
    agent,
    "filesystem-mcp",
    "http://localhost:3000",
    publicKeyBase64,
    Arrays.asList("read_file", "write_file", "list_directory")
);

// Record tool usage for supply-chain analytics
MCPIntegration.recordToolUsage(agent, server.getId(), "read_file");
```

### Request additional capabilities

```java
Map<String, Object> result = agent.requestCapability(
    "db:delete",
    "Need to implement user account deletion feature"
);

String status = (String) result.get("status");
if ("pending".equals(status)) {
    // Awaiting admin approval in the dashboard
}
```

### Builder pattern

For full control over configuration:

```java
AIMClient agent = new AIMClient.Builder()
    .agentName("my-enterprise-agent")
    .aimUrl("https://aim.mycompany.com")
    .refreshToken(System.getenv("AIM_REFRESH_TOKEN"))
    .agentType(AgentType.LANGCHAIN)
    .addCapability("db:read")
    .addCapability("db:write")
    .build();
```

## Exception handling

```java
import org.opena2a.aim.exceptions.*;

try {
    int deleted = agent.performAction("db:delete", "users", () -> deleteAllUsers());
} catch (ActionDeniedException e) {
    // Capability denied — capability + resource available via getters
} catch (VerificationException e) {
    // Signature or trust-score check failed
} catch (AuthenticationException e) {
    // Credentials missing or invalid
} catch (CredentialException e) {
    // Cannot load credentials from disk
} catch (AIMException e) {
    // Any other AIM error
}
```

## Credential management

The SDK loads credentials in this order:

1. Environment variables (`AIM_URL`, `AIM_REFRESH_TOKEN`, `AIM_SDK_TOKEN_ID`)
2. `~/.aim/sdk_credentials.json`
3. `./.aim/credentials.json` (project-local)
4. `./sdk_credentials.json` (current directory)

Programmatic access:

```java
import org.opena2a.aim.credentials.CredentialManager;

Map<String, String> creds = CredentialManager.loadSdkCredentials();
Map<String, String> agentCreds = CredentialManager.loadAgentCredentials("my-agent");
```

Credential files are written with mode 0600. Agent private keys are returned **once** at registration; the SDK saves them to `~/.aim/agents/<id>.json`.

## Dependencies

The version of each library is pinned in [`pom.xml`](pom.xml).

| Library | Purpose |
|---|---|
| OkHttp | HTTP client |
| Jackson | JSON processing |
| BouncyCastle | Ed25519 cryptography |
| AspectJ | AOP for `@SecureAction` |
| SLF4J | Logging |

## Requirements

- Java 17 or higher
- Maven 3.6+ to build the SDK

## Versioning

[Semantic Versioning 2.0.0](https://semver.org/). Current: 2.0.0. Every server route this SDK requests is one the server of platform 2.0.0 registers: two tests of this repository read each request path in the SDK's source and the server's route table, and neither lists an exception for Java. No test runs this SDK against a platform 1.x server.

## Related

- [Python SDK](../python/README.md): same API shape, decorator-based
- [TypeScript SDK](../typescript/README.md): local-or-server mode
- [opena2a CLI](https://github.com/opena2a-org/opena2a): codebase auditing, credential migration, runtime monitoring
- [AIM backend](../../README.md): server, dashboard, deployment

## License

Apache-2.0. See [LICENSE](../../LICENSE).
