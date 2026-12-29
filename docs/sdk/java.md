# Java SDK Guide - Complete Reference

The complete guide to the AIM Java SDK.

## Installation

### Download Pre-Configured SDK

The AIM SDK comes with your embedded credentials - zero configuration required.

**Steps to Download**:
1. **Login** to AIM Dashboard (http://localhost:3000)
   - Email: `admin@opena2a.org`
   - Password: captured from `aim-bootstrap --default` stdout on first deploy (pre-B2 stacks: `AIM2025!Secure`)
2. **Navigate** to Developers → SDK & docs (`/dashboard/sdk`)
3. **Click** "Download Java SDK" button
4. **Extract** the downloaded `aim-sdk-java-v<version>.zip` to your project directory; it unpacks into an `aim-sdk-java` folder

### Build the SDK and add the dependency

Add the dependency to your `pom.xml`:

```xml
<dependency>
    <groupId>org.opena2a</groupId>
    <artifactId>aim-sdk</artifactId>
    <version>2.0.0</version>
</dependency>
```

The `sdk-java-v2.0.0` release tag of the repository publishes 2.0.0 to Maven Central, and no earlier version is there. When Maven does not find 2.0.0, that tag is not published yet: build the SDK from source instead, in the extracted SDK directory or in `sdk/java` of a clone of the repository. `mvn install` compiles the SDK, runs its tests and places `org.opena2a:aim-sdk:2.0.0` in your local Maven repository:

```bash
mvn install
```

### Requirements

- Java 17+
- Maven 3.6+ to build the SDK

### Dependencies

The SDK includes the libraries below. The version of each is pinned in [`sdk/java/pom.xml`](../../sdk/java/pom.xml).

- **OkHttp** - HTTP client
- **Jackson** - JSON processing
- **BouncyCastle** - Ed25519 cryptography
- **AspectJ** - AOP for annotations
- **SLF4J** - Logging

---

## Quick Start (30 Seconds)

```java
import org.opena2a.aim.client.AIMClient;

// ONE LINE - Secure your agent!
AIMClient agent = AIMClient.secure("my-agent");

// That's it! Your agent is now secure.
```

---

## Core Functions

### `secure()` - The Main Entry Point

Register and secure an agent with one line.

```java
// Minimal - just the name
AIMClient agent = AIMClient.secure("my-agent");

// With capabilities
AIMClient agent = AIMClient.secure(
    "my-agent",
    Arrays.asList("db:read", "api:call")
);

// With agent type
AIMClient agent = AIMClient.secure(
    "my-agent",
    Arrays.asList("db:read", "api:call"),
    AgentType.LANGCHAIN
);

// With MCP servers
AIMClient agent = AIMClient.secure(
    "my-agent",
    Arrays.asList("db:read", "api:call"),
    AgentType.LANGCHAIN,
    Arrays.asList("filesystem", "github")  // talksTo
);

// Full configuration with tags and metadata
AIMClient agent = AIMClient.secure(
    "my-agent",                              // agentName
    Arrays.asList("db:read", "api:call"),    // capabilities
    AgentType.LANGCHAIN,                     // agentType
    Arrays.asList("filesystem"),             // talksTo
    "Customer support AI agent",             // description
    Arrays.asList("production", "gpt-4"),    // tags
    Map.of("model", "gpt-4", "team", "support")  // metadata
);
```

**Parameters**:

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `agentName` | String | Yes | Unique agent identifier |
| `capabilities` | List<String> | No | Capabilities to grant |
| `agentType` | AgentType | No | Agent type enum |
| `talksTo` | List<String> | No | MCP servers the agent uses |
| `description` | String | No | Human-readable description |
| `tags` | List<String> | No | Tags for categorization, applied when AIM creates the agent |
| `metadata` | Map<String, Object> | No | Custom key-value metadata |

---

## Supported Agent Types

```java
import org.opena2a.aim.client.AgentType;

// Available types
AgentType.LANGCHAIN        // "langchain"
AgentType.CREWAI           // "crewai"
AgentType.AUTOGEN          // "autogen"
AgentType.OPENAI           // "gpt"
AgentType.ANTHROPIC        // "claude"
AgentType.CUSTOM           // "custom"
AgentType.DEMO             // "demo"
AgentType.GEMINI           // "gemini"
AgentType.LLAMA            // "llama"
AgentType.MISTRAL          // "mistral"
AgentType.COHERE           // "cohere"
AgentType.LLAMAINDEX       // "llamaindex"
AgentType.LANGGRAPH        // "langgraph"
AgentType.HAYSTACK         // "haystack"
AgentType.SEMANTIC_KERNEL  // "semantic_kernel"
AgentType.COPILOT          // "copilot"
AgentType.ASSISTANT        // "assistant"
AgentType.CHATBOT          // "chatbot"
AgentType.AUTOGPT          // "autogpt"
AgentType.BABYAGI          // "babyagi"
AgentType.AI_AGENT         // "ai_agent"
AgentType.UNKNOWN          // "ai_agent"
```

These are the agent types the server accepts at registration. `AgentType.fromString` returns
`AgentType.UNKNOWN` for a value none of the others has; `UNKNOWN` is sent as `ai_agent`, the
value of `AgentType.AI_AGENT`.

---

## AIMClient Methods

### Agent Properties

```java
// Access agent information
String agentId = agent.getAgentId();
String agentName = agent.getAgentName();
String aimUrl = agent.getAimUrl();
```

### Verify Capability

Verify a capability before executing an action.

```java
import org.opena2a.aim.client.VerificationResult;
import org.opena2a.aim.client.RiskLevel;

// Basic verification
VerificationResult result = agent.verifyCapability("db:read", "users_table");

if (result.isVerified()) {
    // Safe to proceed
    User user = userRepository.findById(userId);
} else {
    System.err.println("Access denied: " + result.getStatus());
}

// With risk level
VerificationResult result = agent.verifyCapability(
    "payment:process",
    "stripe_api",
    RiskLevel.HIGH,
    Map.of("amount", 1000)
);
```

### Perform Action (Recommended)

Execute an action once AIM verifies the capability. The client sends the verification request and nothing after the action runs.

```java
// Basic usage with lambda
User user = agent.performAction("db:read", "users_table", () -> {
    return userRepository.findById(userId);
});

// With risk level
PaymentResult payment = agent.performAction(
    "payment:process",
    "stripe_api",
    RiskLevel.HIGH,
    () -> paymentService.process(request)
);
```

### Get Agent Details

```java
Map<String, Object> details = agent.getAgentDetails();

System.out.println("Agent ID: " + details.get("id"));
System.out.println("Trust Score: " + details.get("trustScore"));
System.out.println("Status: " + details.get("status"));
System.out.println("Capabilities: " + details.get("capabilities"));
```

### Request Capability

Request a new capability (requires admin approval).

```java
Map<String, Object> result = agent.requestCapability(
    "db:delete",
    "Need to implement user account deletion feature"
);

String status = (String) result.get("status");
if ("pending".equals(status)) {
    System.out.println("Request submitted - awaiting admin approval");
}
```

### Register Capability

Explicitly declare a capability.

```java
agent.registerCapability(
    "api:weather",
    "Fetch weather data from external API",
    "low"
);
```

---

## Risk Levels

```java
import org.opena2a.aim.client.RiskLevel;

RiskLevel.LOW       // Read operations, public data
RiskLevel.MEDIUM    // Write operations, data modification
RiskLevel.HIGH      // Sensitive operations
RiskLevel.CRITICAL  // Destructive operations, requires approval
```

---

## AspectJ Annotations

For declarative security, use the `@SecureAction` annotation with AspectJ.

### Basic Usage

```java
import org.opena2a.aim.annotations.SecureAction;
import org.opena2a.aim.client.RiskLevel;

public class UserService {

    @SecureAction(capability = "db:read", resource = "users_table")
    public User getUserById(String id) {
        return userRepository.findById(id);
    }

    @SecureAction(
        capability = "payment:process",
        resource = "stripe",
        riskLevel = RiskLevel.HIGH
    )
    public PaymentResult processPayment(PaymentRequest request) {
        return paymentService.process(request);
    }

    @SecureAction(
        capability = "db:delete",
        resource = "users_table",
        riskLevel = RiskLevel.CRITICAL,
        jitAccess = true,
        jitTimeout = 300
    )
    public void deleteUser(String userId) {
        // Requires admin approval before execution
        userRepository.deleteById(userId);
    }
}
```

### Spring Boot Configuration

```java
import org.opena2a.aim.annotations.SecureActionAspect;
import org.opena2a.aim.client.AIMClient;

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

---

## MCP Server Integration

### Add MCP Server to Agent

Add an MCP server to the agent's list of servers it talks to. The method does not create an MCP server: the agent's list shows the server once one with that ID or name is registered in the organization. AIM accepts the call from a signed-in user with the member role or higher, so the client needs the SDK sign-in from the dashboard's SDK download.

```java
Map<String, Object> result = agent.registerMcp(
    "filesystem-mcp",  // MCP server ID or name
    "auto_sdk",        // detection method: manual, auto_sdk, auto_config or cli
    85.0               // detection confidence, 0-100
);

System.out.println(result.get("message"));
System.out.println("Added: " + result.get("added_servers"));
System.out.println("Talks to " + result.get("total_count") + " servers: " + result.get("talksTo"));
```

`agent.registerMcp("filesystem-mcp")` sends detection method `manual` and confidence 100.

### List MCP Servers

```java
List<Map<String, Object>> servers = agent.listMcpServers(20);

for (Map<String, Object> server : servers) {
    System.out.println(server.get("name") + ": " + server.get("status"));
}
```

### Attest MCP Server

```java
Map<String, Object> attestation = agent.attestMcp(
    serverId,
    "http://localhost:3001",
    "filesystem-mcp",
    Arrays.asList("read_file", "write_file"),
    45.0  // confidence threshold
);

System.out.println("Attestation ID: " + attestation.get("id"));
System.out.println("Confidence: " + attestation.get("confidenceScore"));
```

### Record Tool Usage

```java
agent.useMcpTool(
    serverId,
    "read_file",
    "http://localhost:3001",
    "filesystem-mcp"
);
```

---

## Builder Pattern

For more control, use the builder pattern:

```java
AIMClient agent = new AIMClient.Builder()
    .agentName("my-enterprise-agent")
    .aimUrl("https://aim.yourcompany.com")
    .refreshToken(System.getenv("AIM_REFRESH_TOKEN"))
    .agentType(AgentType.LANGCHAIN)
    .addCapability("db:read")
    .addCapability("db:write")
    .addCapability("api:call")
    .tags(Arrays.asList("production", "team-a"))
    .metadata(Map.of("owner", "john@example.com"))
    .build();
```

---

## Credential Management

### Credential Lookup Order

Credentials are loaded in this order:

1. **Environment Variables** (highest priority)
   - `AIM_URL`
   - `AIM_REFRESH_TOKEN`
   - `AIM_SDK_TOKEN_ID`
   - `AIM_CLIENT_ID` / `AIM_CLIENT_SECRET` (legacy: read, but AIM's token route does not accept them, so without a refresh token the client throws `AuthenticationException` at sign-in, before sending anything)

2. **Home Directory** - `~/.aim/sdk_credentials.json`

3. **Local Directory** - `.aim/sdk_credentials.json`

4. **Classpath** - Bundled in JAR

### Programmatic Credential Management

```java
import org.opena2a.aim.credentials.CredentialManager;

// Load SDK credentials
Map<String, String> creds = CredentialManager.loadSdkCredentials();

// Save SDK credentials
Map<String, String> newCreds = Map.of(
    "aimUrl", "https://aim.mycompany.com",
    "refreshToken", "your-refresh-token",
    "sdkTokenId", "your-token-id"
);
CredentialManager.saveSdkCredentials(newCreds, Path.of("~/.aim/sdk_credentials.json"));

// Agent-specific credentials
Map<String, String> agentCreds = CredentialManager.loadAgentCredentials("my-agent");
CredentialManager.saveAgentCredentials("my-agent", agentCreds);
```

---

## Exception Handling

### Exception Hierarchy

```java
import org.opena2a.aim.exceptions.*;

// Base exception
AIMException

// Specific exceptions
ActionDeniedException     // 403 - Capability not allowed
AuthenticationException   // 401 - Auth failed
VerificationException     // Verification failed
CredentialException       // Credential issues
ConfigurationException    // Configuration issues
```

### Example Error Handling

```java
try {
    int deleted = agent.performAction("db:delete", "users", () -> deleteAllUsers());
} catch (ActionDeniedException e) {
    System.err.println("Action denied: " + e.getCapability() + " on " + e.getResource());
} catch (VerificationException e) {
    System.err.println("Verification failed: " + e.getMessage());
} catch (AuthenticationException e) {
    System.err.println("Authentication failed: " + e.getMessage());
} catch (CredentialException e) {
    System.err.println("Credential error: " + e.getMessage());
} catch (AIMException e) {
    System.err.println("AIM error: " + e.getMessage());
}
```

---

## Complete Example

```java
import org.opena2a.aim.client.*;
import org.opena2a.aim.annotations.SecureAction;
import java.util.*;

public class WeatherAgent {

    private final AIMClient agent;

    public WeatherAgent() {
        // Register agent with AIM
        this.agent = AIMClient.secure(
            "weather-agent",
            Arrays.asList("api:weather", "api:forecast"),
            AgentType.CUSTOM,
            null,
            "Weather information agent",
            Arrays.asList("production", "public-api"),
            Map.of("service", "openweathermap")
        );
    }

    public Map<String, Object> getWeather(String city) {
        return agent.performAction("api:weather", "openweathermap", RiskLevel.LOW, () -> {
            // Call weather API
            return Map.of(
                "city", city,
                "temperature", 72,
                "condition", "Sunny"
            );
        });
    }

    public static void main(String[] args) {
        WeatherAgent weatherAgent = new WeatherAgent();

        Map<String, Object> weather = weatherAgent.getWeather("San Francisco");
        System.out.println("Weather: " + weather);

        // Check trust score
        Map<String, Object> details = weatherAgent.agent.getAgentDetails();
        System.out.println("Trust Score: " + details.get("trustScore"));
    }
}
```

---

## Enterprise Security Features

The Java SDK includes enterprise-grade security infrastructure for SOC/SIEM integration, risk analysis, and supply chain compliance.

### SecurityLogger - SOC/SIEM Integration

SecurityLogger writes JSON lines, one event per line. In a test (`SecurityLoggerHecFormatTest`), a receiver written from Splunk HTTP Event Collector's published event format accepted each line, sent unchanged, as an event's `event` field. A line names its time in `timestamp`, an ISO-8601 UTC string, and HEC's `time` field takes epoch seconds, so a sender that sets `time` converts it. ELK and Datadog were not tested.

```java
import org.opena2a.aim.security.SecurityLogger;
import org.opena2a.aim.security.EventTypes;

SecurityLogger logger = SecurityLogger.getInstance();
String sessionId = logger.startSession();

// Set agent context for all subsequent logs
logger.setAgentContext(
    agent.getAgentId().toString(),
    agent.getAgentName(),
    "user-123",
    "org-456"
);

// Log authentication events
logger.logAuthentication(
    EventTypes.Authn.TOKEN_REFRESH,
    true,
    "Token refreshed successfully",
    Map.of("tokenId", "abc123")
);

// Log authorization events
logger.logAuthorizationEvent(
    EventTypes.Authz.CAPABILITY_GRANTED,
    "db:read",
    "users_table",
    true,
    Map.of("riskLevel", "LOW")
);

// Log agent lifecycle events
logger.logAgentEvent(
    EventTypes.Agent.AGENT_REGISTERED,
    agent.getAgentName(),
    "Agent registered successfully",
    Map.of("agentType", "LANGCHAIN"),
    true
);

// Log MCP events
logger.logMcpEvent(
    EventTypes.Mcp.MCP_SERVER_CONNECTED,
    "filesystem-mcp",
    "MCP server connected",
    Map.of("tools", 5),
    true
);

logger.clearAgentContext();
```

### RiskDetector - Pattern-Based Risk Analysis

Automatic risk level detection based on capability patterns.

```java
import org.opena2a.aim.security.RiskDetector;
import org.opena2a.aim.security.RiskLevel;

RiskDetector detector = RiskDetector.getInstance();

// Detect risk for a single capability
RiskLevel level = detector.detectRisk("admin:delete");
// Returns: CRITICAL

// Risk patterns:
// api:*, file:read          → LOW
// db:read, db:write         → MEDIUM
// db:delete, payment:*      → HIGH
// admin:*, system:*         → CRITICAL

// Detect aggregate risk for multiple capabilities
List<String> capabilities = Arrays.asList("api:call", "db:read", "payment:process");
RiskLevel aggregate = detector.detectAggregateRisk(capabilities);
// Returns: HIGH (highest of all)

// Check if approval is required
if (level.requiresApproval()) {
    // Trigger JIT access workflow
}
```

### AttestationCache - MCP Drift Detection

Cache MCP attestations and detect capability drift (supply chain changes).

```java
import org.opena2a.aim.mcp.AttestationCache;
import org.opena2a.aim.integrations.mcp.discovery.MCPDiscoveryResult;
import org.opena2a.aim.integrations.mcp.discovery.MCPTool;

AttestationCache cache = AttestationCache.getInstance();

// Store initial attestation
List<MCPTool> tools = Arrays.asList(
    new MCPTool("read_file", "Read file contents", null),
    new MCPTool("write_file", "Write to file", null)
);

MCPDiscoveryResult discovery = MCPDiscoveryResult.builder()
    .serverName("filesystem-mcp")
    .tools(tools)
    .connectionLatencyMs(50)
    .build();

cache.store("filesystem-mcp", discovery, "attestation-123");

// Later, check for drift
List<MCPTool> currentTools = Arrays.asList(
    new MCPTool("read_file", "Read file contents", null),
    new MCPTool("write_file", "Write to file", null),
    new MCPTool("delete_file", "DELETE FILES!", null)  // New suspicious tool!
);

MCPDiscoveryResult currentDiscovery = MCPDiscoveryResult.builder()
    .serverName("filesystem-mcp")
    .tools(currentTools)
    .build();

AttestationCache.DriftReport drift = cache.detectDrift("filesystem-mcp", currentDiscovery);

if (drift.hasDrift()) {
    System.out.println("ALERT: MCP capability drift detected!");
    // New tool added - possible supply chain attack
}
```

### SupplyChainReporter - ABOM Generation

Generate Agent Bill of Materials (ABOM) for compliance audits.

```java
import org.opena2a.aim.security.SupplyChainReporter;

SupplyChainReporter reporter = SupplyChainReporter.getInstance();

// Record MCP servers
reporter.recordMcpServer("filesystem-mcp", "npx @mcp/filesystem", discovery);
reporter.recordMcpServer("github-mcp", "npx @mcp/github", githubDiscovery);

// Generate SBOM
SupplyChainReporter.SBOM sbom = reporter.generateSBOM(agent.getAgentName());

System.out.println("SBOM Format: " + sbom.format);           // CycloneDX
System.out.println("Components: " + sbom.componentCount);    // MCP servers
System.out.println("Generated: " + sbom.generatedAt);

// Export for compliance
for (SupplyChainReporter.SBOMComponent component : sbom.components) {
    System.out.println("- " + component.name + " v" + component.version);
    System.out.println("  PURL: " + component.purl);
}
```

### LangChain4j Integration

Wrap LangChain4j tools with AIM security verification.

```java
import org.opena2a.aim.integration.langchain4j.AIMToolExecutor;
import org.opena2a.aim.integration.langchain4j.AIMAgentCallback;

// Create tool executor with security wrapper
AIMToolExecutor executor = new AIMToolExecutor(agent);

// Register tools with required capabilities
executor.register("search_web", "Search the web",
    input -> webSearch(input), "api:call");

executor.register("read_database", "Query database",
    input -> queryDatabase(input), "db:read");

executor.register("admin_override", "Admin operations",
    input -> adminOp(input), "admin:override");

// Configure risk-based blocking
executor.setBlockHighRisk(true);
executor.setApprovalThreshold(org.opena2a.aim.security.RiskLevel.HIGH);

// Execute with automatic verification
try {
    Object result = executor.execute("search_web", "AI safety");
    // Success - capability verified
} catch (AIMToolExecutor.ToolBlockedException e) {
    System.out.println("Tool blocked: " + e.getRiskLevel() + " exceeds threshold");
}

// Get execution metrics
Map<String, Map<String, Object>> metrics = executor.getAllMetrics();
// {"search_web": {"successCount": 5, "blockedCount": 0, ...}}

// Agent callback for ReAct pattern
AIMAgentCallback callback = new AIMAgentCallback(agent);
String executionId = callback.onAgentStart("my-agent", "User query");
callback.onAgentThought(executionId, "I need to search for information");
callback.onAgentAction(executionId, "search_web", "AI safety");
callback.onAgentObservation(executionId, "Found 10 results");
callback.onAgentFinish(executionId, "Here are the results...");
```

### Spring AI Integration

Use AIM with Spring AI applications.

```java
import org.opena2a.aim.integration.spring.AIMFunctionCallingAdvisor;
import org.opena2a.aim.integration.spring.AIMSpringAIConfig;

@Configuration
public class SpringAIConfig {

    @Bean
    public AIMClient aimClient() {
        return AIMClient.secure("spring-ai-agent");
    }

    @Bean
    public AIMFunctionCallingAdvisor aimAdvisor(AIMClient client) {
        return new AIMFunctionCallingAdvisor(client);
    }
}

// Use in your service
@Service
public class AIService {

    @Autowired
    private AIMFunctionCallingAdvisor advisor;

    public String processWithSecurity(String input) {
        // Advisor automatically verifies capabilities before function calls
        return chatClient.prompt(input)
            .advisors(advisor)
            .call()
            .content();
    }
}
```

---

## Troubleshooting

### Issue: "Authentication failed"

**Error**: `AuthenticationException: Invalid credentials`

**Solution**:
1. Check SDK credentials in `~/.aim/sdk_credentials.json`
2. Re-download SDK from dashboard
3. Verify AIM backend is running

### Issue: "Connection refused"

**Error**: `AIMException: Connection refused`

**Solution**:
1. Check AIM backend: `curl http://localhost:8080/health`
2. Verify `AIM_URL` environment variable
3. Check firewall settings

### Issue: "ActionDeniedException"

**Error**: `ActionDeniedException: Capability 'db:delete' not allowed`

**Solution**:
1. Register the capability: `agent.registerCapability("db:delete", "...")`
2. Check enforcement mode (MONITORING vs STRICT)
3. Request capability approval from admin

---

## Next Steps

- **[Python SDK Guide →](./python.md)** - Python SDK reference
- **[Authentication Guide →](./authentication.md)** - Ed25519 cryptography
- **[Trust Scoring Guide →](./trust-scoring.md)** - 9-factor trust algorithm

---

<div align="center">

[Back to Home](../../README.md) | [SDK Documentation](./index.md) | [Get Help](https://discord.gg/opena2a)

</div>
