package org.opena2a.aim.client;

import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ArrayNode;
import com.fasterxml.jackson.databind.node.ObjectNode;
import com.fasterxml.jackson.datatype.jsr310.JavaTimeModule;
import okhttp3.*;
import org.bouncycastle.crypto.params.Ed25519PrivateKeyParameters;
import org.bouncycastle.crypto.params.Ed25519PublicKeyParameters;
import org.bouncycastle.crypto.signers.Ed25519Signer;
import org.opena2a.aim.credentials.CredentialManager;
import org.opena2a.aim.crypto.pqc.*;
import org.opena2a.aim.exceptions.*;
import org.opena2a.aim.isolation.*;
import org.opena2a.aim.exceptions.ConfigurationException;
import org.opena2a.aim.integrations.mcp.discovery.MCPDiscoveryResult;
import org.opena2a.aim.integrations.mcp.discovery.MCPDiscoveryService;
import org.opena2a.aim.json.SdkObjectMappers;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

import java.io.IOException;
import java.net.URLEncoder;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.time.Instant;
import java.util.*;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.locks.ReentrantLock;
import java.util.function.Supplier;

/**
 * AIM Client for Java - Secure your AI agents with cryptographic identity verification.
 *
 * <p>Quick Start:</p>
 * <pre>{@code
 * // One-line registration
 * AIMClient agent = AIMClient.secure("my-agent");
 *
 * // Verify actions before execution
 * VerificationResult result = agent.verifyCapability("db:read", "users_table");
 * if (result.isVerified()) {
 *     // Perform the action
 * }
 * }</pre>
 */
@SuppressWarnings("unchecked")
public class AIMClient implements AutoCloseable {

    private static final Logger logger = LoggerFactory.getLogger(AIMClient.class);
    private static final MediaType JSON = MediaType.get("application/json; charset=utf-8");
    private static final String VERIFICATIONS_PATH = "/api/v1/sdk-api/verifications/";

    // logCapabilityResult, logSuccess and logFailure posted to
    // POST /api/v1/sdk-api/verifications/{id}/result, which the server refuses
    // for every caller. They send nothing now and log this warning on each call.
    private static final String RESULT_REPORT_WITHDRAWN =
            "{}() is deprecated and sends nothing: AIM refuses every request to the result route it posted to";

    // The server's token route (POST /api/v1/oauth/token) accepts only the
    // jwt-bearer grant, so no client ID and secret can sign in.
    private static final String CLIENT_SECRET_SIGN_IN_UNAVAILABLE =
            "AIM does not sign in with a client ID and secret: its token route accepts only a signed "
            + "client assertion. Sign in with a refresh token: download the SDK credentials from the AIM "
            + "dashboard (Settings, SDK Downloads), or set AIM_REFRESH_TOKEN";

    /**
     * The outcomes the capability registration route answers with. "already_exists"
     * is a capability the agent already holds; "pending" awaits admin approval.
     */
    private static final List<String> CAPABILITY_REGISTRATION_OUTCOMES =
            Collections.unmodifiableList(Arrays.asList("granted", "already_exists", "pending"));

    // Retry configuration for enterprise reliability
    private static final int MAX_RETRIES = 3;
    private static final int INITIAL_BACKOFF_MS = 1000;
    private static final int MAX_BACKOFF_MS = 10000;
    /** Seconds before an access token's exp at which the client refreshes it. */
    private static final long TOKEN_REFRESH_MARGIN_SECONDS = 60;

    private volatile String agentId;  // Can be updated after registration
    private final String agentName;
    private final String aimUrl;
    private final AgentType agentType;
    private final List<String> capabilities;
    private final List<String> talksTo; // MCP servers this agent communicates with
    private final Map<String, String> mcpCommands; // MCP server name to command mapping for discovery
    private final List<String> tags; // Agent tags for categorization
    private final String description;
    private final Map<String, Object> metadata;
    private final OkHttpClient httpClient;
    private final OkHttpClient authClient; // Separate client for auth endpoints (no authenticator)
    private final ObjectMapper objectMapper;

    // Thread-safe token management
    private volatile String accessToken;
    private volatile Instant tokenExpiry;
    private final ReentrantLock tokenLock = new ReentrantLock();
    private final AtomicBoolean isRefreshing = new AtomicBoolean(false);

    private byte[] privateKey;
    private byte[] publicKey;

    // OAuth credentials (from SDK download)
    private String clientId;
    private String clientSecret;
    private String organizationId;

    // SDK OAuth credentials (refresh token flow)
    private volatile String refreshToken;
    private String sdkTokenId;
    private Map<String, String> credentials;

    // The SDK credentials file the credentials are saved to, shared with other processes
    private final java.nio.file.Path sdkCredentialsPath = CredentialManager.getSdkCredentialsPath();

    // The refresh token the server last refused in this process. A refused token stays
    // refused, so it is not presented again.
    private String refusedRefreshToken;

    private AIMClient(Builder builder) {
        this.agentName = builder.agentName;
        this.aimUrl = builder.aimUrl;
        this.agentType = builder.agentType;
        this.capabilities = builder.capabilities;
        this.talksTo = builder.talksTo;
        this.mcpCommands = builder.mcpCommands != null ? builder.mcpCommands : new HashMap<>();
        this.tags = builder.tags;
        this.description = builder.description;
        this.metadata = builder.metadata;
        this.agentId = builder.agentId;
        this.clientId = builder.clientId;
        this.clientSecret = builder.clientSecret;
        this.organizationId = builder.organizationId;
        this.refreshToken = builder.refreshToken;
        this.sdkTokenId = builder.sdkTokenId;
        this.credentials = builder.credentials;

        this.objectMapper = SdkObjectMappers.create();
        this.objectMapper.registerModule(new JavaTimeModule());

        // Build auth client for token refresh (no authenticator to avoid infinite loops)
        this.authClient = new OkHttpClient.Builder()
                .proxy(java.net.Proxy.NO_PROXY)
                .connectTimeout(30, TimeUnit.SECONDS)
                .readTimeout(30, TimeUnit.SECONDS)
                .writeTimeout(30, TimeUnit.SECONDS)
                .build();

        // Build HTTP client with automatic retry and auth refresh
        // Use NO_PROXY to bypass any system proxies for localhost/internal addresses
        this.httpClient = new OkHttpClient.Builder()
                .proxy(java.net.Proxy.NO_PROXY)
                .connectTimeout(30, TimeUnit.SECONDS)
                .readTimeout(30, TimeUnit.SECONDS)
                .writeTimeout(30, TimeUnit.SECONDS)
                .addInterceptor(this::addAuthHeader)
                .addInterceptor(this::retryInterceptor)
                .authenticator(this::handleAuthChallenge)
                .build();
    }

    /**
     * Interceptor to add auth header to all requests.
     */
    private Response addAuthHeader(Interceptor.Chain chain) throws IOException {
        Request original = chain.request();

        // Skip auth header for auth endpoints
        String path = original.url().encodedPath();
        if (path.contains("/auth/refresh") || path.contains("/auth/sdk/recover")) {
            return chain.proceed(original);
        }

        // Proactively refresh token before it expires
        ensureValidToken();

        Request.Builder builder = original.newBuilder();
        if (accessToken != null) {
            builder.header("Authorization", "Bearer " + accessToken);
        }
        if (sdkTokenId != null) {
            builder.header("X-SDK-Token", sdkTokenId);
        }

        return chain.proceed(builder.build());
    }

    /**
     * Interceptor for retry with exponential backoff.
     */
    private Response retryInterceptor(Interceptor.Chain chain) throws IOException {
        Request request = chain.request();
        Response response = null;
        IOException lastException = null;

        for (int attempt = 0; attempt <= MAX_RETRIES; attempt++) {
            try {
                if (response != null) {
                    response.close();
                }
                response = chain.proceed(request);

                // Success or client error (don't retry 4xx except 401/408/429)
                int code = response.code();
                if (code < 500 && code != 408 && code != 429) {
                    return response;
                }

                // Server error or retryable - wait and retry
                if (attempt < MAX_RETRIES) {
                    response.close();
                    int backoff = Math.min(INITIAL_BACKOFF_MS * (1 << attempt), MAX_BACKOFF_MS);
                    logger.debug("Request failed with {}, retrying in {}ms (attempt {}/{})",
                            code, backoff, attempt + 1, MAX_RETRIES);
                    Thread.sleep(backoff);
                }

            } catch (IOException e) {
                lastException = e;
                if (attempt < MAX_RETRIES) {
                    int backoff = Math.min(INITIAL_BACKOFF_MS * (1 << attempt), MAX_BACKOFF_MS);
                    logger.debug("Request failed with {}, retrying in {}ms (attempt {}/{})",
                            e.getClass().getSimpleName(), backoff, attempt + 1, MAX_RETRIES);
                    try {
                        Thread.sleep(backoff);
                    } catch (InterruptedException ie) {
                        Thread.currentThread().interrupt();
                        throw new IOException("Interrupted during retry", ie);
                    }
                }
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                throw new IOException("Interrupted during retry", e);
            }
        }

        if (response != null) {
            return response;
        }
        throw lastException != null ? lastException : new IOException("Request failed after retries");
    }

    /**
     * Handle 401 by refreshing token and retrying.
     */
    private Request handleAuthChallenge(Route route, Response response) {
        // Only retry on 401
        if (response.code() != 401) {
            return null;
        }

        // Prevent infinite loops
        if (response.request().header("X-Retry-Auth") != null) {
            logger.warn("Auth retry already attempted, not retrying again");
            return null;
        }

        logger.info("Received 401, refreshing authentication...");

        try {
            // Refresh token (synchronized to prevent concurrent refreshes)
            refreshAuthToken();

            // Retry request with new token
            return response.request().newBuilder()
                    .header("Authorization", "Bearer " + accessToken)
                    .header("X-Retry-Auth", "true")
                    .build();

        } catch (Exception e) {
            logger.error("Failed to refresh authentication: {}", e.getMessage());
            return null;
        }
    }

    /**
     * Refresh authentication token with synchronization.
     */
    private void refreshAuthToken() {
        tokenLock.lock();
        try {
            // Double-check if another thread already refreshed
            if (accessToken != null && tokenExpiry != null && Instant.now().isBefore(tokenExpiry)) {
                logger.debug("Token already refreshed by another thread");
                return;
            }

            logger.debug("Refreshing authentication token...");
            authenticate();

        } finally {
            tokenLock.unlock();
        }
    }

    /**
     * Ensure we have a valid token, refreshing proactively if needed.
     */
    private void ensureValidToken() {
        // Quick check without lock
        if (accessToken != null && tokenExpiry != null && Instant.now().isBefore(tokenExpiry)) {
            return;
        }

        // Need to refresh - use synchronized refresh
        refreshAuthToken();
    }

    /**
     * One-line secure registration - the recommended way to use AIM.
     *
     * @param agentName Name for your agent
     * @return Configured AIMClient ready for use
     */
    public static AIMClient secure(String agentName) {
        return secure(agentName, null, null);
    }

    /**
     * Secure registration with capabilities.
     *
     * @param agentName    Name for your agent
     * @param capabilities List of capabilities to register
     * @return Configured AIMClient ready for use
     */
    public static AIMClient secure(String agentName, List<String> capabilities) {
        return secure(agentName, capabilities, null);
    }

    /**
     * Secure registration with capabilities and agent type.
     *
     * @param agentName    Name for your agent
     * @param capabilities List of capabilities to register
     * @param agentType    Type of agent (auto-detected if null)
     * @return Configured AIMClient ready for use
     */
    public static AIMClient secure(String agentName, List<String> capabilities, AgentType agentType) {
        return secure(agentName, capabilities, agentType, null);
    }

    /**
     * Secure registration with capabilities, agent type, and MCP server connections.
     *
     * @param agentName    Name for your agent
     * @param capabilities List of capabilities to register
     * @param agentType    Type of agent (auto-detected if null)
     * @param talksTo      List of MCP servers this agent communicates with
     * @return Configured AIMClient ready for use
     */
    public static AIMClient secure(String agentName, List<String> capabilities, AgentType agentType, List<String> talksTo) {
        return secure(agentName, capabilities, agentType, talksTo, null, null, null);
    }

    /**
     * Secure registration with full configuration including description, tags, and metadata.
     *
     * @param agentName    Name for your agent
     * @param capabilities List of capabilities to register
     * @param agentType    Type of agent (auto-detected if null)
     * @param talksTo      List of MCP servers this agent communicates with
     * @param description  Description of the agent
     * @param tags         List of tags for categorization (e.g., "production", "customer-facing"),
     *                     applied when AIM creates the agent; reconnecting does not change them
     * @param metadata     Additional metadata as key-value pairs
     * @return Configured AIMClient ready for use
     */
    public static AIMClient secure(String agentName, List<String> capabilities, AgentType agentType,
                                    List<String> talksTo, String description, List<String> tags,
                                    Map<String, Object> metadata) {
        return secure(agentName, capabilities, agentType, talksTo, description, tags, metadata, null);
    }

    /**
     * Secure registration with full configuration including MCP discovery commands.
     *
     * @param agentName    Name for your agent
     * @param capabilities List of capabilities to register
     * @param agentType    Type of agent (auto-detected if null)
     * @param talksTo      List of MCP servers this agent communicates with
     * @param description  Description of the agent
     * @param tags         List of tags for categorization (e.g., "production", "customer-facing"),
     *                     applied when AIM creates the agent; reconnecting does not change them
     * @param metadata     Additional metadata as key-value pairs
     * @param mcpCommands  Map of MCP server name to command for capability discovery
     * @return Configured AIMClient ready for use
     */
    public static AIMClient secure(String agentName, List<String> capabilities, AgentType agentType,
                                    List<String> talksTo, String description, List<String> tags,
                                    Map<String, Object> metadata, Map<String, String> mcpCommands) {
        // Load credentials from SDK download (with intelligent discovery)
        Map<String, String> credentials = CredentialManager.loadSdkCredentials();

        String aimUrl = credentials.getOrDefault("aimUrl", "http://localhost:8080");

        if (credentials.isEmpty()) {
            CredentialManager.printSdkCredentialsNotFoundError(aimUrl);
            throw new CredentialException(
                    "No SDK credentials found. Download the SDK from your AIM dashboard (Settings -> SDK Downloads)");
        }

        // SDK OAuth credentials (refresh token flow), the one sign-in AIM accepts from the SDK
        String refreshToken = credentials.get("refreshToken");
        String sdkTokenId = credentials.get("sdkTokenId");

        // A client ID and secret cannot sign in: refuse them before building a client
        String clientId = credentials.get("clientId");
        String clientSecret = credentials.get("clientSecret");

        boolean hasRefreshToken = refreshToken != null && !refreshToken.isEmpty();
        boolean hasClientCredentials = clientId != null && clientSecret != null;

        if (!hasRefreshToken && hasClientCredentials) {
            throw new AuthenticationException(CLIENT_SECRET_SIGN_IN_UNAVAILABLE);
        }
        if (!hasRefreshToken) {
            CredentialManager.CredentialType foundType = CredentialManager.detectCredentialType(credentials);
            CredentialManager.printWrongCredentialTypeError(foundType, aimUrl);
            throw new CredentialException(
                    "Invalid SDK credentials. Need a refreshToken. " +
                    "Re-download from AIM dashboard (Settings -> SDK Downloads).");
        }

        Builder builder = new Builder()
                .agentName(agentName)
                .aimUrl(aimUrl)
                .agentType(agentType != null ? agentType : AgentType.CUSTOM)
                .capabilities(capabilities != null ? capabilities : Collections.emptyList())
                .talksTo(talksTo != null ? talksTo : Collections.emptyList())
                .mcpCommands(mcpCommands != null ? mcpCommands : Collections.emptyMap())
                .description(description)
                .tags(tags != null ? tags : Collections.emptyList())
                .metadata(metadata != null ? metadata : Collections.emptyMap())
                .credentials(credentials);

        builder.refreshToken(refreshToken).sdkTokenId(sdkTokenId);
        String tokenIdPreview = sdkTokenId != null && sdkTokenId.length() > 8
                ? sdkTokenId.substring(0, 8) + "..."
                : sdkTokenId;
        logger.info("Using SDK OAuth authentication (token: {})", tokenIdPreview);

        AIMClient client = builder.build();

        // Register agent
        client.registerAgent();

        return client;
    }

    /**
     * Register this agent with AIM, or reconnect to existing agent if already registered.
     * Uses the authenticated /api/v1/agents endpoint (Bearer token).
     *
     * Follows the "get or create" pattern:
     * 1. First check if agent with this name already exists
     * 2. If exists: reconnect and update configuration (description, metadata, capabilities, talksTo)
     * 3. If not exists: create new agent
     */
    private void registerAgent() {
        try {
            // First, authenticate via OAuth
            authenticate();

            // Generate Ed25519 key pair for signing
            generateKeyPair();

            // FIRST: Check if agent already exists (get or create pattern)
            // Use sdk-api endpoint which accepts both ID and name
            String encodedName = URLEncoder.encode(agentName, StandardCharsets.UTF_8).replace("+", "%20");
            try {
                String response = get("/api/v1/sdk-api/agents/" + encodedName);
                // Agent exists - reconnect to it
                logger.info("Agent '{}' already exists, connecting...", agentName);
                handleRegistrationResponse(response, true);

                // Update the agent with new configuration
                if (this.agentId != null) {
                    updateExistingAgent();
                    // Register and attest MCP servers
                    registerAndAttestMcpServers();
                }
                return;
            } catch (AIMException e) {
                // 404 means agent doesn't exist - continue to create
                if (!e.getMessage().contains("404")) {
                    throw e;
                }
            }

            // Agent doesn't exist - create it
            ObjectNode payload = buildAgentPayload();
            try {
                String response = post("/api/v1/agents", payload.toString());
                handleRegistrationResponse(response, false);
            } catch (AIMException e) {
                // Handle race condition: agent was created between our check and create
                if (e.getMessage().contains("duplicate key") || e.getMessage().contains("already exists")) {
                    logger.info("Agent '{}' was created concurrently, connecting...", agentName);
                    String response = get("/api/v1/sdk-api/agents/" + encodedName);
                    handleRegistrationResponse(response, true);
                    if (this.agentId != null) {
                        updateExistingAgent();
                    }
                } else {
                    throw e;
                }
            }

            // Register and attest MCP servers
            registerAndAttestMcpServers();

        } catch (AIMException e) {
            throw e;
        } catch (Exception e) {
            throw new AIMException("Failed to register agent: " + e.getMessage(), e);
        }
    }

    /**
     * Build the agent registration/update payload.
     */
    private ObjectNode buildAgentPayload() {
        ObjectNode payload = objectMapper.createObjectNode();
        payload.put("name", agentName);
        payload.put("displayName", agentName);
        payload.put("description", description != null ? description : "Agent registered via AIM Java SDK");
        payload.put("publicKey", Base64.getEncoder().encodeToString(publicKey));
        payload.put("agentType", agentType.getValue());
        payload.put("version", "1.0.0");

        if (metadata != null && !metadata.isEmpty()) {
            payload.set("metadata", objectMapper.valueToTree(metadata));
        }

        if (!capabilities.isEmpty()) {
            var capArray = payload.putArray("capabilities");
            for (String cap : capabilities) {
                capArray.add(cap);
            }
        }

        if (talksTo != null && !talksTo.isEmpty()) {
            var talksToArray = payload.putArray("talksTo");
            for (String mcp : talksTo) {
                talksToArray.add(mcp);
            }
        }

        if (tags != null && !tags.isEmpty()) {
            var tagsArray = payload.putArray("tagIds");
            for (String tag : tags) {
                tagsArray.add(tag);
            }
        }

        return payload;
    }

    /**
     * Handle the registration response and extract agent ID.
     */
    private void handleRegistrationResponse(String response, boolean isReconnect) throws Exception {
        JsonNode result = objectMapper.readTree(response);

        // Handle nested response structure from GET /agents/{name}
        JsonNode agentNode = result.has("agent") ? result.get("agent") : result;

        String agentIdField = agentNode.has("agentId") ? "agentId" : "id";
        if (agentNode.has(agentIdField)) {
            this.agentId = agentNode.get(agentIdField).asText();
            if (isReconnect) {
                logger.info("Reconnected to existing agent: {} ({})", agentName, this.agentId);
            } else {
                logger.info("Agent registered: {} ({})", agentName, this.agentId);
            }

            if (!isReconnect && result.has("apiKey") && result.get("apiKey").has("key")) {
                String apiKeyPrefix = result.get("apiKey").get("prefix").asText();
                logger.info("API key auto-generated: {}...", apiKeyPrefix);
            }
        }
    }

    /**
     * Update an existing agent with the new public key, description, metadata, capabilities and talksTo.
     * This is called when reconnecting to an existing agent to sync configuration.
     */
    private void updateExistingAgent() {
        // 1. Update public key via dedicated /keys endpoint
        try {
            ObjectNode keyPayload = objectMapper.createObjectNode();
            keyPayload.put("publicKey", Base64.getEncoder().encodeToString(publicKey));
            put("/api/v1/agents/" + agentId + "/keys", keyPayload.toString());
            logger.debug("Updated public key for agent: {}", agentName);
        } catch (Exception e) {
            logger.warn("Could not update agent public key: {}", e.getMessage());
        }

        // 2. Update agent configuration (description, metadata, capabilities, talksTo)
        try {
            ObjectNode updatePayload = objectMapper.createObjectNode();
            boolean hasUpdates = false;

            // Update description if provided
            if (description != null) {
                updatePayload.put("description", description);
                hasUpdates = true;
            }

            // Update metadata if provided
            if (metadata != null && !metadata.isEmpty()) {
                updatePayload.set("metadata", objectMapper.valueToTree(metadata));
                hasUpdates = true;
            }

            // Update capabilities if provided
            if (!capabilities.isEmpty()) {
                var capArray = updatePayload.putArray("capabilities");
                for (String cap : capabilities) {
                    capArray.add(cap);
                }
                hasUpdates = true;
            }

            // Update talksTo if provided
            if (talksTo != null && !talksTo.isEmpty()) {
                var talksToArray = updatePayload.putArray("talksTo");
                for (String mcp : talksTo) {
                    talksToArray.add(mcp);
                }
                hasUpdates = true;
            }

            // Tags are not sent: AIM applies them when it creates the agent, and
            // the agent update route does not read them.

            if (hasUpdates) {
                put("/api/v1/agents/" + agentId, updatePayload.toString());
                logger.info("Updated agent configuration for: {}", agentName);
            }
        } catch (Exception e) {
            // Log but don't fail - agent is still usable
            logger.warn("Could not update agent configuration: {}", e.getMessage());
        }
    }

    /**
     * Register and attest MCP servers from talksTo list.
     *
     * Production-grade implementation with:
     * - Parallel discovery of multiple MCP servers (4x faster for multiple servers)
     * - File-based caching with 1-hour TTL (instant on subsequent runs)
     * - Automatic retry on transient failures
     * - Graceful degradation if discovery fails
     */
    private void registerAndAttestMcpServers() {
        if (talksTo == null || talksTo.isEmpty()) {
            return;
        }

        System.out.println("  Registering " + talksTo.size() + " MCP server(s)...");

        // Step 1: Build map of servers to discover (only those with commands)
        Map<String, String> serversToDiscover = new LinkedHashMap<>();
        if (mcpCommands != null) {
            for (String mcpName : talksTo) {
                String command = mcpCommands.get(mcpName);
                if (command != null && !command.isEmpty()) {
                    serversToDiscover.put(mcpName, command);
                }
            }
        }

        // Step 2: Discover all MCP servers in PARALLEL (production optimization)
        Map<String, MCPDiscoveryResult> discoveryResults = Collections.emptyMap();
        if (!serversToDiscover.isEmpty()) {
            System.out.println("  → Discovering capabilities from " + serversToDiscover.size() + " server(s) in parallel...");
            long discoveryStart = System.currentTimeMillis();

            discoveryResults = MCPDiscoveryService.getInstance().discoverAll(serversToDiscover);

            long discoveryTime = System.currentTimeMillis() - discoveryStart;
            int totalTools = discoveryResults.values().stream()
                    .filter(MCPDiscoveryResult::isSuccess)
                    .mapToInt(r -> r.getTools().size())
                    .sum();
            int totalResources = discoveryResults.values().stream()
                    .filter(MCPDiscoveryResult::isSuccess)
                    .mapToInt(r -> r.getResources().size())
                    .sum();

            System.out.println("  ✓ Discovery complete: " + totalTools + " tools, " +
                    totalResources + " resources (" + discoveryTime + "ms total)");
        }

        // Step 3: Register and attest each server
        for (String mcpName : talksTo) {
            try {
                // Get discovery result for this server (from parallel discovery)
                MCPDiscoveryResult discovery = discoveryResults.get(mcpName);
                List<String> discoveredCapabilities = Collections.emptyList();
                double latencyMs = 0.0;

                if (discovery != null && discovery.isSuccess()) {
                    discoveredCapabilities = discovery.getAllCapabilityNames();
                    latencyMs = discovery.getConnectionLatencyMs();

                    System.out.println("    ✓ " + mcpName + ": " +
                            discovery.getTools().size() + " tools" +
                            (discovery.getResources().size() > 0 ? ", " + discovery.getResources().size() + " resources" : "") +
                            (discovery.getPrompts().size() > 0 ? ", " + discovery.getPrompts().size() + " prompts" : ""));
                } else if (discovery != null && discovery.hasError()) {
                    System.out.println("    ⚠️  " + mcpName + ": discovery failed - " + discovery.getError());
                } else {
                    System.out.println("    ✓ " + mcpName + ": registered (no discovery command)");
                }

                // Register the MCP server with discovered capabilities
                String mcpServerId = registerMcpServerViaSdkEndpoint(mcpName, discoveredCapabilities);
                if (mcpServerId == null) {
                    System.out.println("    ⚠️  Could not register MCP server: " + mcpName);
                    continue;
                }

                // Attest to the MCP server
                try {
                    attestMcp(mcpServerId, "stdio://" + mcpName, mcpName, discoveredCapabilities, latencyMs);
                } catch (Exception e) {
                    System.out.println("    ⚠️  Attestation failed for " + mcpName + ": " + e.getMessage());
                }

            } catch (Exception e) {
                System.out.println("    ⚠️  Error with " + mcpName + ": " + e.getMessage());
            }
        }
    }

    /**
     * Register an MCP server using the SDK endpoint.
     * Uses Ed25519 signed request for authentication.
     *
     * Endpoint: POST /api/v1/sdk-api/agents/{agentId}/mcp-servers
     *
     * @param mcpName Name of the MCP server
     * @param capabilities List of discovered capability names (tools, resources, prompts)
     * @return MCP server ID or null if registration fails
     */
    private String registerMcpServerViaSdkEndpoint(String mcpName, List<String> capabilities) {
        try {
            String mcpUrl = "stdio://" + mcpName;

            // Build MCP server registration data
            ObjectNode mcpData = objectMapper.createObjectNode();
            mcpData.put("name", mcpName);
            mcpData.put("description", "MCP server registered by " + agentName);
            mcpData.put("url", mcpUrl);
            mcpData.put("version", "1.0.0");

            // Add discovered capabilities
            ArrayNode capabilitiesArray = mcpData.putArray("capabilities");
            if (capabilities != null) {
                for (String capability : capabilities) {
                    capabilitiesArray.add(capability);
                }
            }

            mcpData.put("registeredByAgent", agentId);

            // Use SDK endpoint for MCP registration
            String endpoint = "/api/v1/sdk-api/agents/" + agentId + "/mcp-servers";
            String response = postWithSignature(endpoint, mcpData.toString());

            JsonNode result = objectMapper.readTree(response);
            return result.has("id") ? result.get("id").asText() : null;

        } catch (AIMException e) {
            // 409 Conflict means server already exists - extract ID from response
            if (e.getMessage() != null && e.getMessage().contains("409")) {
                try {
                    // Try to get existing MCP server ID from the error message or list
                    String listEndpoint = "/api/v1/sdk-api/agents/" + agentId + "/mcp-servers";
                    String response = getWithSignature(listEndpoint);
                    JsonNode result = objectMapper.readTree(response);
                    JsonNode servers = result.has("mcpServers") ? result.get("mcpServers") : result;
                    if (servers.isArray()) {
                        for (JsonNode server : servers) {
                            if (mcpName.equals(server.path("name").asText())) {
                                return server.get("id").asText();
                            }
                        }
                    }
                } catch (Exception ex) {
                    logger.debug("Could not get existing MCP server: {}", ex.getMessage());
                }
            }
            logger.debug("MCP registration failed: {}", e.getMessage());
            return null;
        } catch (Exception e) {
            logger.debug("MCP registration error: {}", e.getMessage());
            return null;
        }
    }

    /**
     * The message signed for the X-Signature request headers: method, path
     * with query and Unix timestamp joined by newlines, then the body as a
     * fourth line only when the request has one. The platform rebuilds exactly
     * this before it verifies, so a GET or an empty-body POST ends at the
     * timestamp with no trailing newline.
     */
    static String signedRequestMessage(String method, String endpoint, String timestamp, String body) {
        String message = method + "\n" + endpoint + "\n" + timestamp;
        if (body != null && !body.isEmpty()) {
            message += "\n" + body;
        }
        return message;
    }

    /**
     * Refuses an agent's own report before anything is sent when this client has
     * no key to sign it with. The server takes these reports from the agent only.
     */
    private void requireSigningKey() {
        if (privateKey == null || publicKey == null || agentId == null) {
            throw new AIMException("The report must be signed by the agent, and this client has no signing key. "
                    + "No request was sent. The client must be made with AIMClient.secure(...).");
        }
    }

    /**
     * POST request with Ed25519 signature.
     */
    String postWithSignature(String endpoint, String body) {
        try {
            String requestBody = body != null ? body : "";
            String timestamp = String.valueOf(System.currentTimeMillis() / 1000);
            String signature = sign(signedRequestMessage("POST", endpoint, timestamp, requestBody));

            Request.Builder builder = new Request.Builder()
                .url(aimUrl + endpoint)
                .post(RequestBody.create(requestBody, JSON));

            builder.addHeader("X-Agent-ID", agentId);
            builder.addHeader("X-Signature", signature);
            builder.addHeader("X-Timestamp", timestamp);
            builder.addHeader("X-Public-Key", Base64.getEncoder().encodeToString(publicKey));

            try (Response response = httpClient.newCall(builder.build()).execute()) {
                String responseBody = response.body() != null ? response.body().string() : "";
                if (!response.isSuccessful()) {
                    throw new AIMException("HTTP " + response.code() + ": " + responseBody,
                            "HTTP_ERROR", response.code());
                }
                return responseBody;
            }
        } catch (AIMException e) {
            throw e;
        } catch (Exception e) {
            throw new AIMException("Request failed: " + e.getMessage(), e);
        }
    }

    /**
     * GET request with Ed25519 signature.
     */
    String getWithSignature(String endpoint) {
        try {
            String timestamp = String.valueOf(System.currentTimeMillis() / 1000);
            String signature = sign(signedRequestMessage("GET", endpoint, timestamp, null));

            Request.Builder builder = new Request.Builder()
                .url(aimUrl + endpoint)
                .get();

            builder.addHeader("X-Agent-ID", agentId);
            builder.addHeader("X-Signature", signature);
            builder.addHeader("X-Timestamp", timestamp);
            builder.addHeader("X-Public-Key", Base64.getEncoder().encodeToString(publicKey));

            try (Response response = httpClient.newCall(builder.build()).execute()) {
                String responseBody = response.body() != null ? response.body().string() : "";
                if (!response.isSuccessful()) {
                    throw new AIMException("HTTP " + response.code() + ": " + responseBody);
                }
                return responseBody;
            }
        } catch (AIMException e) {
            throw e;
        } catch (Exception e) {
            throw new AIMException("Request failed: " + e.getMessage(), e);
        }
    }

    /**
     * Authenticate with AIM using either refresh token or client credentials.
     */
    private void authenticate() {
        if (refreshToken != null && !refreshToken.isEmpty()) {
            if (credentials != null) {
                refreshWithSharedCredentials();
            } else {
                authenticateWithRefreshToken();
            }
        } else if (clientId != null && clientSecret != null) {
            authenticateWithClientCredentials();
        } else {
            throw new AuthenticationException("No valid authentication credentials available");
        }
    }

    /**
     * Refresh with the SDK credentials file, which other processes may share.
     *
     * <p>The server accepts each refresh token once, and treats a token presented again as
     * reuse. So the refresh runs under the file's cross-process lock and starts by re-reading
     * the file: an access token another process obtained with the stored refresh token is
     * used as is, with no request, and a refresh token another process rotated is never
     * presented. The lock is required: when it is not acquired, the refresh is not sent.</p>
     */
    private void refreshWithSharedCredentials() {
        try {
            CredentialManager.withSdkCredentialsLock(sdkCredentialsPath, () -> {
                adoptStoredCredentials();
                if (!useSharedAccessToken()) {
                    authenticateWithRefreshToken();
                }
                return null;
            });
        } catch (CredentialException e) {
            throw new AuthenticationException(
                    "Token refresh skipped, the SDK credentials lock was not acquired: " + e.getMessage(), e);
        }
    }

    /**
     * Take the credentials file as it is now. Called under the credentials lock, so no other
     * process using the lock changes the file until this refresh is saved.
     */
    private void adoptStoredCredentials() {
        Map<String, String> stored = CredentialManager.readSdkCredentialsFile(sdkCredentialsPath);
        String storedRefreshToken = stored.get("refreshToken");
        if (storedRefreshToken == null || storedRefreshToken.isEmpty()) {
            return;
        }
        if (!storedRefreshToken.equals(refreshToken)) {
            // Another process rotated the refresh token since this one read it.
            this.refreshToken = storedRefreshToken;
            this.accessToken = null;
            this.tokenExpiry = null;
        }
        Map<String, String> adopted = new HashMap<>(credentials);
        adopted.remove(CredentialManager.SHARED_ACCESS_TOKEN);
        adopted.remove(CredentialManager.SHARED_ACCESS_TOKEN_REFRESH_TOKEN_SHA256);
        adopted.putAll(stored);
        this.credentials = adopted;
    }

    /**
     * Use the access token stored with the current refresh token, when it has not expired.
     *
     * @return whether it was used
     */
    private boolean useSharedAccessToken() {
        String shared = credentials.get(CredentialManager.SHARED_ACCESS_TOKEN);
        String issuedWith = credentials.get(CredentialManager.SHARED_ACCESS_TOKEN_REFRESH_TOKEN_SHA256);
        if (shared == null || issuedWith == null || !issuedWith.equals(sha256Hex(refreshToken))) {
            return false;
        }
        Instant expiry = expiryFromJWT(shared);
        if (expiry == null || !Instant.now().isBefore(expiry)) {
            return false;
        }
        this.accessToken = shared;
        this.tokenExpiry = expiry;
        logger.debug("Using the access token another process obtained with the stored refresh token");
        return true;
    }

    private static String sha256Hex(String value) {
        try {
            return HexFormat.of().formatHex(
                    MessageDigest.getInstance("SHA-256").digest(value.getBytes(StandardCharsets.UTF_8)));
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException("SHA-256 is not available", e);
        }
    }

    /**
     * Authenticate using refresh token (SDK OAuth flow).
     * Uses authClient to avoid infinite loops from 401 handling.
     */
    private void authenticateWithRefreshToken() {
        String presented = refreshToken;
        if (presented.equals(refusedRefreshToken)) {
            throw new AuthenticationException(
                "The server refused this SDK refresh token, so it is not presented again. " +
                "Download a fresh SDK from your AIM dashboard.");
        }
        try {
            ObjectNode payload = objectMapper.createObjectNode();
            payload.put("refreshToken", presented);

            RequestBody body = RequestBody.create(payload.toString(), JSON);

            Request request = new Request.Builder()
                    .url(aimUrl + "/api/v1/auth/refresh")
                    .post(body)
                    .build();

            // Use authClient (no authenticator) to avoid infinite loops
            try (Response response = authClient.newCall(request).execute()) {
                if (!response.isSuccessful()) {
                    String errorBody = response.body() != null ? response.body().string() : "";
                    logger.warn("Refresh token auth failed: {} - {}", response.code(), errorBody);

                    // A refused token is not presented anywhere else. The
                    // recovery route (POST /api/v1/auth/sdk/recover) refuses an
                    // access token minted by refreshing a downloaded SDK's
                    // token, which is the access token this client holds, so
                    // the banner names how to replace the credential. A caller
                    // holding a dashboard sign-in can use recoverRevokedToken.
                    String error = errorBody.toLowerCase();
                    if (error.contains("revoked") || error.contains("invalid") || error.contains("expired")) {
                        printTokenExpiredError();
                    }

                    if (response.code() == 401) {
                        this.refusedRefreshToken = presented;
                    }
                    throw new AuthenticationException(
                        "SDK authentication failed. Download a fresh SDK from your AIM dashboard.");
                }

                String responseBody = response.body().string();
                JsonNode json = objectMapper.readTree(responseBody);

                this.accessToken = json.has("accessToken") ? json.get("accessToken").asText() : json.get("access_token").asText();

                // Handle token rotation - server may return a new refresh token
                if (json.has("refreshToken")) {
                    String newRefreshToken = json.get("refreshToken").asText();
                    if (!newRefreshToken.equals(this.refreshToken)) {
                        this.refreshToken = newRefreshToken;
                        extractAndSaveTokenId(newRefreshToken);
                        System.out.println("🔄 Token rotated successfully");
                        logger.debug("Refresh token rotated");
                    }
                }

                // Decode token expiry from JWT
                setTokenExpiryFromJWT(this.accessToken);

                // Saved on every refresh, rotated or not, so another process sharing the
                // file uses this access token instead of refreshing again.
                updateStoredCredentials();

                logger.debug("Authenticated successfully via refresh token");
            }
        } catch (IOException e) {
            throw new AuthenticationException("Failed to authenticate with refresh token: " + e.getMessage(), e);
        }
    }

    /**
     * Replaces a revoked SDK refresh token through {@code POST /api/v1/auth/sdk/recover}.
     *
     * <p>The route reads the revoked token from the body member {@code oldRefreshToken}. It
     * mints only for the access token of a dashboard sign-in by the token's owner, which this
     * client does not hold: the access tokens it obtains by refreshing a downloaded SDK's
     * token are refused. So the caller supplies that sign-in's access token, which is sent as
     * the bearer of this request only. On success the client uses the returned access and
     * refresh tokens and saves them to the SDK credentials file.
     *
     * @param oldRefreshToken     the revoked SDK refresh token
     * @param signedInAccessToken the access token of the owner's dashboard sign-in
     * @throws AuthenticationException when the server refuses the recovery
     */
    public void recoverRevokedToken(String oldRefreshToken, String signedInAccessToken) {
        if (oldRefreshToken == null || oldRefreshToken.isEmpty()) {
            throw new IllegalArgumentException("oldRefreshToken is required");
        }
        if (signedInAccessToken == null || signedInAccessToken.isEmpty()) {
            throw new IllegalArgumentException("signedInAccessToken is required");
        }
        ObjectNode payload = objectMapper.createObjectNode();
        payload.put("oldRefreshToken", oldRefreshToken);

        Request request = new Request.Builder()
                .url(aimUrl + "/api/v1/auth/sdk/recover")
                .header("Authorization", "Bearer " + signedInAccessToken)
                .post(RequestBody.create(payload.toString(), JSON))
                .build();

        try (Response response = authClient.newCall(request).execute()) {
            String responseBody = response.body() != null ? response.body().string() : "";
            if (!response.isSuccessful()) {
                logger.warn("SDK token recovery failed: {} - {}", response.code(), responseBody);
                throw new AuthenticationException(
                    "SDK token recovery failed with status " + response.code() + ": " + responseBody);
            }
            JsonNode json = objectMapper.readTree(responseBody);
            String recoveredAccess = json.path("accessToken").asText("");
            String recoveredRefresh = json.path("refreshToken").asText("");
            if (recoveredAccess.isEmpty() || recoveredRefresh.isEmpty()) {
                throw new AuthenticationException("SDK token recovery answered without an access and a refresh token");
            }
            tokenLock.lock();
            try {
                this.accessToken = recoveredAccess;
                this.refreshToken = recoveredRefresh;
                extractAndSaveTokenId(recoveredRefresh);
                setTokenExpiryFromJWT(recoveredAccess);
                updateStoredCredentials();
            } finally {
                tokenLock.unlock();
            }
            logger.debug("Recovered the revoked SDK refresh token");
        } catch (IOException e) {
            throw new AuthenticationException("Failed to recover the SDK refresh token: " + e.getMessage(), e);
        }
    }

    /**
     * Print user-friendly error when token is expired. The causes include the
     * server's maximum age for a download, which refreshing does not extend.
     */
    private void printTokenExpiredError() {
        String border = "=".repeat(72);
        System.out.println();
        System.out.println(border);
        System.out.println("SDK TOKEN EXPIRED");
        System.out.println(border);
        System.out.println();
        System.out.println("Your SDK authentication token has expired or been revoked.");
        System.out.println();
        System.out.println("This can happen if:");
        System.out.println("  - The token expired (90 days since last use)");
        System.out.println("  - The SDK download reached the server's maximum age");
        System.out.println("    (SDK_TOKEN_FAMILY_MAX_AGE, 365 days by default). Refreshing does");
        System.out.println("    not extend it; a fresh download starts a new one.");
        System.out.println("  - The token was revoked for security reasons");
        System.out.println("  - Another SDK installation rotated the token");
        System.out.println();
        System.out.println("TO FIX:");
        System.out.println("  1. Visit: " + aimUrl);
        System.out.println("  2. Go to Developers, then SDK & docs");
        System.out.println("  3. Download a fresh Java SDK");
        System.out.println("  4. Extract and add to your project");
        System.out.println();
        System.out.println("Your agents and data are safe! Only SDK credentials need updating.");
        System.out.println();
        System.out.println("Tip: You can also manage SDK tokens from the dashboard:");
        System.out.println("     Developers, then Credentials");
        System.out.println(border);
        System.out.println();
    }

    /**
     * Extract and save the token ID (JTI) from the refresh token.
     */
    private void extractAndSaveTokenId(String token) {
        try {
            String[] parts = token.split("\\.");
            if (parts.length == 3) {
                String payload = parts[1];
                // Add padding if needed
                int padding = 4 - payload.length() % 4;
                if (padding != 4) {
                    payload = payload + "=".repeat(padding);
                }
                byte[] decoded = Base64.getUrlDecoder().decode(payload);
                JsonNode claims = objectMapper.readTree(decoded);
                if (claims.has("jti") && credentials != null) {
                    credentials.put("sdkTokenId", claims.get("jti").asText());
                }
            }
        } catch (Exception e) {
            logger.debug("Could not extract token ID: {}", e.getMessage());
        }
    }

    /**
     * Set token expiry by decoding the JWT access token.
     */
    private void setTokenExpiryFromJWT(String token) {
        Instant expiry = expiryFromJWT(token);
        // Default: 15 minutes minus 60s buffer
        this.tokenExpiry = expiry != null ? expiry : Instant.now().plusSeconds(840);
    }

    /**
     * When a JWT access token is to be refreshed: 60 seconds before its expiry.
     *
     * @return that time, or null when the token carries no readable expiry
     */
    private Instant expiryFromJWT(String token) {
        try {
            String[] parts = token.split("\\.");
            if (parts.length == 3) {
                String payload = parts[1];
                // Add padding if needed
                int padding = 4 - payload.length() % 4;
                if (padding != 4) {
                    payload = payload + "=".repeat(padding);
                }
                byte[] decoded = Base64.getUrlDecoder().decode(payload);
                JsonNode claims = objectMapper.readTree(decoded);
                if (claims.has("exp")) {
                    long exp = claims.get("exp").asLong();
                    return Instant.ofEpochSecond(exp).minusSeconds(TOKEN_REFRESH_MARGIN_SECONDS);
                }
            }
        } catch (Exception e) {
            logger.debug("Could not decode token expiry: {}", e.getMessage());
        }
        return null;
    }

    /**
     * Save the current refresh token, with the access token issued with it, to the SDK
     * credentials file, so another process sharing the file uses this pair instead of
     * refreshing again.
     */
    private void updateStoredCredentials() {
        if (credentials != null) {
            credentials.put("refreshToken", refreshToken);
            if (accessToken != null) {
                credentials.put(CredentialManager.SHARED_ACCESS_TOKEN, accessToken);
                credentials.put(CredentialManager.SHARED_ACCESS_TOKEN_REFRESH_TOKEN_SHA256, sha256Hex(refreshToken));
            } else {
                credentials.remove(CredentialManager.SHARED_ACCESS_TOKEN);
                credentials.remove(CredentialManager.SHARED_ACCESS_TOKEN_REFRESH_TOKEN_SHA256);
            }
            try {
                CredentialManager.saveSdkCredentials(credentials, sdkCredentialsPath);
            } catch (Exception e) {
                logger.warn("Failed to save updated credentials: {}", e.getMessage());
            }
        }
    }

    /**
     * Refuses a client ID and secret before sending anything: the server's token
     * route accepts only the jwt-bearer grant, which this SDK does not send.
     */
    private void authenticateWithClientCredentials() {
        throw new AuthenticationException(CLIENT_SECRET_SIGN_IN_UNAVAILABLE);
    }

    /**
     * Generate Ed25519 key pair for signing.
     */
    private void generateKeyPair() {
        try {
            java.security.SecureRandom random = new java.security.SecureRandom();
            Ed25519PrivateKeyParameters privateKeyParams = new Ed25519PrivateKeyParameters(random);
            Ed25519PublicKeyParameters publicKeyParams = privateKeyParams.generatePublicKey();

            this.privateKey = privateKeyParams.getEncoded();
            this.publicKey = publicKeyParams.getEncoded();
        } catch (Exception e) {
            throw new AIMException("Failed to generate key pair: " + e.getMessage(), e);
        }
    }

    /**
     * Verify a capability before performing an action.
     *
     * @param capability The capability to verify (e.g., "db:read")
     * @param resource   The resource being accessed (e.g., "users_table")
     * @return VerificationResult with verification status
     */
    public VerificationResult verifyCapability(String capability, String resource) {
        return verifyCapability(capability, resource, RiskLevel.MEDIUM, null, false, 300);
    }

    /**
     * Verify a capability with risk level and context.
     *
     * @param capability The capability to verify
     * @param resource   The resource being accessed
     * @param riskLevel  Risk level of the action
     * @param context    Additional context for verification
     * @return VerificationResult with verification status
     */
    public VerificationResult verifyCapability(String capability, String resource,
                                                RiskLevel riskLevel, Map<String, Object> context) {
        return verifyCapability(capability, resource, riskLevel, context, false, 300);
    }

    /**
     * Verify a capability with JIT access (requires admin approval).
     *
     * When jitAccess is true, the action will be held for admin approval if the agent
     * doesn't already have the capability. Use this for critical operations that require
     * human oversight.
     *
     * @param capability The capability to verify
     * @param resource   The resource being accessed
     * @param riskLevel  Risk level of the action
     * @param context    Additional context for verification
     * @param jitAccess  If true, requires admin approval for sensitive operations
     * @return VerificationResult with verification status
     */
    public VerificationResult verifyCapability(String capability, String resource,
                                                RiskLevel riskLevel, Map<String, Object> context,
                                                boolean jitAccess) {
        return verifyCapability(capability, resource, riskLevel, context, jitAccess, 300);
    }

    /**
     * Verify a capability with risk level, context, JIT access, and timeout.
     *
     * This method:
     * 1. Creates a verification request with capability details
     * 2. Signs the request with the agent's private key
     * 3. Sends the request to AIM
     * 4. If status is "pending", waits for JIT approval (up to timeoutSeconds)
     * 5. Returns verification result
     *
     * @param capability     The capability to verify
     * @param resource       The resource being accessed
     * @param riskLevel      Risk level of the action
     * @param context        Additional context for verification
     * @param jitAccess      If true, requires admin approval for sensitive operations
     * @param timeoutSeconds Maximum time to wait for JIT approval (default: 300s = 5min)
     * @return VerificationResult with verification status
     */
    public VerificationResult verifyCapability(String capability, String resource,
                                                RiskLevel riskLevel, Map<String, Object> context,
                                                boolean jitAccess, int timeoutSeconds) {
        return verifyCapability(capability, resource, riskLevel, context, jitAccess, timeoutSeconds, null);
    }

    /**
     * Verify a capability, and state what the call is for.
     *
     * {@code declaredPurpose} is this agent's own statement of the task the
     * call serves: free text of at most 280 characters. AIM does not verify it
     * and makes no decision from it. A deployment that stores declared purposes
     * keeps it beside the decision; any other drops it. It is sent beside the
     * signed message, not inside it, and the answer is the same with and
     * without it. {@code null} sends nothing, which is what every other
     * overload does.
     *
     * @param capability      The capability to verify
     * @param resource        The resource being accessed
     * @param riskLevel       Risk level of the action
     * @param context         Additional context for verification
     * @param jitAccess       If true, requires admin approval for sensitive operations
     * @param timeoutSeconds  Maximum time to wait for JIT approval
     * @param declaredPurpose The agent's own statement of what the call is for, or null
     * @return VerificationResult with verification status
     * @throws VerificationException if AIM refuses the request or cannot be
     *         reached. When AIM denies the verification, the exception's cause
     *         is the {@link ActionDeniedException} with AIM's reason.
     */
    public VerificationResult verifyCapability(String capability, String resource,
                                                RiskLevel riskLevel, Map<String, Object> context,
                                                boolean jitAccess, int timeoutSeconds,
                                                String declaredPurpose) {
        try {
            // Create timestamp matching backend expected format
            String timestamp = Instant.now().toString();

            // Build merged context with JIT access info
            Map<String, Object> mergedContext = context != null ? new HashMap<>(context) : new HashMap<>();
            if (jitAccess) {
                mergedContext.put("jit_access", true);
                mergedContext.put("risk_level", riskLevel != null ? riskLevel.getValue() : "medium");
                logger.info("JIT access requested for capability '{}' - will wait for admin approval", capability);
            }

            // Create signature payload with sorted keys for deterministic signing
            // Uses format: json.dumps(payload, sort_keys=True, separators=(', ', ': '))
            // Keys must be sorted: action_type, agent_id, context, resource, timestamp
            Map<String, Object> signaturePayload = new TreeMap<>();  // TreeMap for sorted keys
            signaturePayload.put("action_type", capability);
            signaturePayload.put("agent_id", agentId);
            signaturePayload.put("context", mergedContext);
            signaturePayload.put("resource", resource);
            signaturePayload.put("timestamp", timestamp);

            // Create deterministic JSON matching Python format
            // Python: separators=(', ', ': ') means comma+space and colon+space
            String signatureMessage = createDeterministicJson(signaturePayload);
            String signature = sign(signatureMessage);

            // Create request payload (camelCase for backend)
            ObjectNode payload = objectMapper.createObjectNode();
            payload.put("agentId", agentId);
            payload.put("capability", capability);
            payload.put("resource", resource);
            payload.set("context", objectMapper.valueToTree(mergedContext));
            payload.put("timestamp", timestamp);
            payload.put("signature", signature);
            payload.put("publicKey", Base64.getEncoder().encodeToString(publicKey));
            if (declaredPurpose != null) {
                payload.put("declaredPurpose", declaredPurpose);
            }

            // Use SDK API endpoint (no OAuth auth - uses Ed25519 signature auth)
            String url = aimUrl + "/api/v1/sdk-api/verifications";
            RequestBody body = RequestBody.create(payload.toString(), JSON);
            Request request = new Request.Builder()
                    .url(url)
                    .post(body)
                    .header("Content-Type", "application/json")
                    .header("User-Agent", "AIM-Java-SDK/2.0.0")
                    .build();

            // Use authClient (no auth interceptor) for verification
            try (Response httpResponse = authClient.newCall(request).execute()) {
                if (!httpResponse.isSuccessful()) {
                    String errorBody = httpResponse.body() != null ? httpResponse.body().string() : "";
                    if (httpResponse.code() == 404) {
                        logger.warn("AIM verification endpoint not found (404)");
                        return VerificationResult.builder()
                                .verified(false)
                                .status("pending")
                                .capability(capability)
                                .resource(resource)
                                .timestamp(Instant.now())
                                .build();
                    }
                    // AIM answers a verification it denies with 403 and the
                    // verification in the body. The exception is the one thrown
                    // for every other refusal, and it carries the denial as its
                    // cause, as a denial read further down does.
                    ActionDeniedException denial = deniedVerification(httpResponse.code(), errorBody, capability, resource);
                    if (denial != null) {
                        logger.warn("Capability '{}' denied: {}", capability, denial.getMessage());
                        throw new VerificationException(
                                "Verification failed: " + httpResponse.code() + " - " + errorBody, denial);
                    }
                    throw new VerificationException("Verification failed: " + httpResponse.code() + " - " + errorBody);
                }

                String responseBody = httpResponse.body().string();
                JsonNode result = objectMapper.readTree(responseBody);

                // Get status - "approved" means verified
                String status = result.has("status") ? result.get("status").asText() : "unknown";

                // Get enforcement mode from response
                String enforcementMode = result.has("enforcementMode") ? result.get("enforcementMode").asText() : "monitoring";

                // Get verification ID - field might be "id" or "verificationId"
                String verificationId = null;
                if (result.has("id")) {
                    verificationId = result.get("id").asText();
                } else if (result.has("verificationId")) {
                    verificationId = result.get("verificationId").asText();
                }

                // If approved (or auto-approved in monitoring mode), return immediately
                if ("approved".equalsIgnoreCase(status) || "auto-approved".equalsIgnoreCase(status)) {
                    logger.info("Capability '{}' {}", capability, status);
                    return VerificationResult.builder()
                            .verified(true)
                            .status(status)
                            .verificationId(verificationId)
                            .capability(capability)
                            .resource(resource)
                            .enforcementMode(enforcementMode)
                            .timestamp(Instant.now())
                            .build();
                }

                // If denied, throw exception
                if ("denied".equalsIgnoreCase(status)) {
                    String reason = result.has("denialReason") ? result.get("denialReason").asText() : "Action denied by policy";
                    logger.warn("Capability '{}' denied: {}", capability, reason);
                    throw new ActionDeniedException("Action denied: " + reason, capability, resource);
                }

                // If pending, poll for JIT approval
                if ("pending".equalsIgnoreCase(status)) {
                    logger.info("Capability '{}' pending JIT approval, polling for {} seconds...", capability, timeoutSeconds);
                    return waitForApproval(verificationId, timeoutSeconds, capability, resource);
                }

                // Any other status is not an approval
                return VerificationResult.builder()
                        .verified(false)
                        .status(status)
                        .verificationId(verificationId)
                        .capability(capability)
                        .resource(resource)
                        .enforcementMode(enforcementMode)
                        .timestamp(Instant.now())
                        .build();
            }

        } catch (VerificationException e) {
            throw e;
        } catch (Exception e) {
            logger.error("Verification failed for {}: {}", capability, e.getMessage());
            throw new VerificationException("Failed to verify capability: " + e.getMessage(), e);
        }
    }

    /**
     * The denial AIM's refusal of a new verification states, or null when the
     * refusal is not a denial of that verification.
     *
     * <p>Only the answer AIM gives a verification it denies counts: status
     * 403 with a JSON object that holds the verification's {@code id} and the
     * {@code status} "denied". Any other refusal (a signature AIM does not
     * accept, an agent that may not ask, a 403 with another body) is not a
     * decision about the verification, and is null here.</p>
     */
    private ActionDeniedException deniedVerification(int code, String body, String capability, String resource) {
        if (code != 403) {
            return null;
        }
        JsonNode answer;
        try {
            answer = objectMapper.readTree(body);
        } catch (IOException e) {
            return null;
        }
        if (answer == null || !answer.isObject()) {
            return null;
        }
        JsonNode id = answer.get("id");
        JsonNode status = answer.get("status");
        if (id == null || !id.isTextual() || id.asText().isEmpty()
                || status == null || !status.isTextual() || !"denied".equals(status.asText())) {
            return null;
        }
        JsonNode denialReason = answer.get("denialReason");
        String reason = denialReason != null && denialReason.isTextual() && !denialReason.asText().isEmpty()
                ? denialReason.asText()
                : "Action denied by policy";
        return new ActionDeniedException("Action denied: " + reason, capability, resource);
    }

    /**
     * Execute an action with automatic verification.
     *
     * @param capability The capability required
     * @param resource   The resource being accessed
     * @param action     The action to execute if verified
     * @param <T>        Return type of the action
     * @return Result of the action
     * @throws ActionDeniedException if verification fails
     */
    public <T> T performAction(String capability, String resource, Supplier<T> action) {
        return performAction(capability, resource, RiskLevel.MEDIUM, action);
    }

    /**
     * Execute an action with automatic verification and risk level.
     *
     * @param capability The capability required
     * @param resource   The resource being accessed
     * @param riskLevel  Risk level of the action
     * @param action     The action to execute if verified
     * @param <T>        Return type of the action
     * @return Result of the action
     * @throws ActionDeniedException if verification fails
     */
    public <T> T performAction(String capability, String resource, RiskLevel riskLevel, Supplier<T> action) {
        return performAction(capability, resource, riskLevel, false, 300, action);
    }

    /**
     * Execute a critical action with JIT (Just-In-Time) approval.
     *
     * When jitAccess is true, the action will be held for admin approval if the agent
     * doesn't already have the capability. Use this for critical operations that require
     * human oversight.
     *
     * Example - equivalent to Python's @agent.perform_action(jit_access=True):
     * <pre>{@code
     * String result = agent.performAction("payment:refund", "stripe",
     *     RiskLevel.CRITICAL, true, 60,
     *     () -> processRefund(orderId, amount)
     * );
     * }</pre>
     *
     * @param capability     The capability required
     * @param resource       The resource being accessed
     * @param riskLevel      Risk level of the action
     * @param jitAccess      If true, requires admin approval for sensitive operations
     * @param timeoutSeconds Maximum time to wait for JIT approval
     * @param action         The action to execute if verified
     * @param <T>            Return type of the action
     * @return Result of the action
     * @throws ActionDeniedException if verification fails or times out
     */
    public <T> T performAction(String capability, String resource, RiskLevel riskLevel,
                                boolean jitAccess, int timeoutSeconds, Supplier<T> action) {
        VerificationResult result = verifyCapability(capability, resource, riskLevel, null, jitAccess, timeoutSeconds);

        if (!result.isVerified()) {
            throw new ActionDeniedException(
                    "Action denied: " + capability + " on " + resource,
                    capability,
                    resource
            );
        }

        try {
            return action.get();
        } catch (Exception e) {
            throw new AIMException("Action execution failed: " + e.getMessage(), e);
        }
    }

    /**
     * Get agent details from AIM.
     *
     * @return Map containing agent details
     */
    public Map<String, Object> getAgentDetails() {
        return getAgentDetails(null);
    }

    /**
     * Get details for a specific agent or the current agent.
     *
     * @param targetAgentId Agent ID to fetch (defaults to current agent)
     * @return Map containing agent details
     */
    public Map<String, Object> getAgentDetails(String targetAgentId) {
        try {
            String id = (targetAgentId != null && !targetAgentId.isEmpty()) ? targetAgentId : agentId;
            if (id == null || id.isEmpty()) {
                throw new AIMException("No agent ID available");
            }
            // Use SDK API endpoint for agent details
            String response = get("/api/v1/sdk-api/agents/" + id);
            return objectMapper.readValue(response, new TypeReference<Map<String, Object>>() {});
        } catch (Exception e) {
            throw new AIMException("Failed to get agent details: " + e.getMessage(), e);
        }
    }

    /**
     * Request a new capability.
     *
     * @param capabilityType Type of capability to request
     * @param reason         Justification for the request
     * @return Map containing request result
     */
    public Map<String, Object> requestCapability(String capabilityType, String reason) {
        try {
            ObjectNode payload = objectMapper.createObjectNode();
            payload.put("capabilityType", capabilityType);
            payload.put("reason", reason);

            // Use SDK-API endpoint with agent ID
            String url = "/api/v1/sdk-api/agents/" + agentId + "/capability-requests";
            String response = post(url, payload.toString());
            return objectMapper.readValue(response, new TypeReference<Map<String, Object>>() {});
        } catch (Exception e) {
            throw new AIMException("Failed to request capability: " + e.getMessage(), e);
        }
    }

    /**
     * Sends nothing and records nothing.
     *
     * This method posted the result of a capability execution to
     * POST /api/v1/sdk-api/verifications/{id}/result. AIM refuses every request
     * to that route, so the post recorded nothing, and the method no longer
     * sends it. It is kept so that code that calls it keeps compiling and
     * running. {@link #performAction} does not call it.
     *
     * @param verificationId accepted and not used
     * @param success        accepted and not used
     * @param resultSummary  accepted and not used
     * @param errorMessage   accepted and not used
     * @deprecated AIM records no execution result through this client; remove the call.
     */
    @Deprecated
    public void logCapabilityResult(String verificationId, boolean success, String resultSummary, String errorMessage) {
        logger.warn(RESULT_REPORT_WITHDRAWN, "logCapabilityResult");
    }

    /**
     * Sends nothing and records nothing, as {@link #logCapabilityResult} does.
     *
     * @param verificationId accepted and not used
     * @param resultSummary  accepted and not used
     * @deprecated AIM records no execution result through this client; remove the call.
     */
    @Deprecated
    public void logSuccess(String verificationId, String resultSummary) {
        logger.warn(RESULT_REPORT_WITHDRAWN, "logSuccess");
    }

    /**
     * Sends nothing and records nothing, as {@link #logCapabilityResult} does.
     *
     * @param verificationId accepted and not used
     * @param errorMessage   accepted and not used
     * @deprecated AIM records no execution result through this client; remove the call.
     */
    @Deprecated
    public void logFailure(String verificationId, String errorMessage) {
        logger.warn(RESULT_REPORT_WITHDRAWN, "logFailure");
    }

    /**
     * Register a new capability for this agent.
     * In MONITORING mode, capabilities are auto-granted.
     * In STRICT mode, a pending request awaits admin approval.
     *
     * @param capability  Capability to register (e.g., "db:write")
     * @param description Description of the capability
     * @return the registration outcome AIM answered with: "status" is "granted",
     *         "pending" (with "requestId" when the request is new) or "already_exists"
     * @throws AIMException if AIM refuses or fails the registration
     */
    public Map<String, Object> registerCapability(String capability, String description) {
        try {
            ObjectNode payload = objectMapper.createObjectNode();
            payload.put("capabilityType", capability);
            payload.put("description", description);
            return postCapabilityRegistration(capability, payload);
        } catch (AIMException e) {
            throw e;
        } catch (Exception e) {
            throw new AIMException("Failed to register capability: " + e.getMessage(), e);
        }
    }

    /**
     * Add an MCP server to this agent's list of MCP servers.
     *
     * Sends {@code PUT /api/v1/agents/{id}/mcp-servers} with {@code mcpServerIds},
     * {@code detectedMethod}, {@code confidence} and {@code metadata}, the members
     * the server reads. AIM adds to an agent's list only for a signed-in user with
     * the member role or higher, so the call succeeds when the client holds the SDK
     * sign-in (a refresh token from the dashboard's SDK download). The method does
     * not create an MCP server: the agent's list shows the server once one with that
     * ID or name is registered in the organization.
     *
     * @param mcpServerId     MCP server ID or name to add
     * @param detectionMethod How the MCP was detected ("manual", "auto_sdk", "auto_config", "cli")
     * @param confidence      Detection confidence score (0-100, default: 100 for manual)
     * @return what AIM answers: {@code message}, {@code talksTo}, {@code added_servers} and {@code total_count}
     * @throws AIMException if AIM refuses or fails the request; a refusal (401 or 403)
     *         says what the route admits and keeps its status code
     */
    public Map<String, Object> registerMcp(String mcpServerId, String detectionMethod, double confidence) {
        String response;
        try {
            ObjectNode payload = objectMapper.createObjectNode();
            var mcpArray = payload.putArray("mcpServerIds");
            mcpArray.add(mcpServerId);
            payload.put("detectedMethod", detectionMethod != null ? detectionMethod : "manual");
            payload.put("confidence", confidence);
            payload.putObject("metadata");

            String agentId = getAgentId();
            response = put("/api/v1/agents/" + agentId + "/mcp-servers", payload.toString());
        } catch (AIMException e) {
            String reason = "Failed to register MCP server: " + e.getMessage();
            if (e.getStatusCode() == 401 || e.getStatusCode() == 403) {
                reason += ". AIM adds an MCP server to an agent's list only for a signed-in user"
                        + " with the member role or higher.";
            }
            throw new AIMException(reason, e.getErrorCode(), e.getStatusCode(), e);
        } catch (Exception e) {
            throw new AIMException("Failed to register MCP server: " + e.getMessage(), e);
        }

        try {
            logger.info("Added MCP server to agent: {}", mcpServerId);
            return objectMapper.readValue(response, new TypeReference<Map<String, Object>>() {});
        } catch (Exception e) {
            throw new AIMException("Failed to read the MCP registration answer: " + e.getMessage(), e);
        }
    }

    /**
     * Add an MCP server to this agent's list with the "manual" detection method
     * and a confidence of 100. See {@link #registerMcp(String, String, double)}.
     *
     * @param mcpServerId MCP server ID or name to add
     * @return what AIM answered
     */
    public Map<String, Object> registerMcp(String mcpServerId) {
        return registerMcp(mcpServerId, "manual", 100.0);
    }

    /**
     * Record usage of an MCP tool.
     * Sends a usage report for one use of the tool to the backend's MCP supply chain
     * analytics, which also records that this agent is connected to the server.
     * The report is signed with the agent's key, which a client made with
     * {@code secure(...)} holds. Without that key no request is sent.
     *
     * @param serverId   MCP server ID (the UUID returned when the server was registered)
     * @param toolName   Name of the tool being used
     * @param mcpUrl     URL of the MCP server (not part of a usage report; not sent)
     * @param mcpName    Name of the MCP server (not part of a usage report; not sent)
     * @return Map containing usage recording result; on any failure {@code success} is false and
     *         {@code error} says why
     */
    public Map<String, Object> useMcpTool(String serverId, String toolName, String mcpUrl, String mcpName) {
        try {
            requireSigningKey();
            String agentId = getAgentId();
            String usedAt = java.time.Instant.now().toString();

            // A usage report is keyed by MCP server ID, then by tool name.
            ObjectNode payload = objectMapper.createObjectNode();
            payload.put("agentId", agentId);
            ObjectNode toolUsage = payload.putObject("mcpServers").putObject(serverId).putObject("toolUsage");
            ObjectNode usage = toolUsage.putObject(toolName);
            usage.put("count", 1);
            usage.put("firstUsed", usedAt);
            usage.put("lastUsed", usedAt);
            payload.put("reportedAt", usedAt);

            String response = postWithSignature("/api/v1/sdk-api/agents/" + agentId + "/mcp-usage-report", payload.toString());
            logger.debug("Recorded MCP tool usage: server={}, tool={}", serverId, toolName);
            return objectMapper.readValue(response, new TypeReference<Map<String, Object>>() {});
        } catch (Exception e) {
            // Don't fail if usage recording fails
            logger.warn("Failed to record MCP tool usage: {}", e.getMessage());
            Map<String, Object> result = new HashMap<>();
            result.put("success", false);
            result.put("error", e.getMessage());
            return result;
        }
    }

    /**
     * Record one connection of this agent to an MCP server, made by using one of its tools.
     * The report is signed with the agent's key, which a client made with
     * {@code secure(...)} holds.
     *
     * @param serverId UUID of the MCP server being used
     * @param toolName Name of the tool being used
     * @param mcpUrl   URL of the MCP server, or null to leave it out
     * @param mcpName  Name of the MCP server, or null to leave it out
     * @return what AIM answered
     * @throws IllegalArgumentException if {@code serverId} or {@code toolName} is empty
     * @throws AIMException if this client was not made with {@code secure(...)} and so has no key to
     *                      sign with (no request is sent), or if the server refuses the report
     */
    public Map<String, Object> recordMcpConnection(String serverId, String toolName, String mcpUrl, String mcpName) {
        if (serverId == null || serverId.isBlank()) {
            throw new IllegalArgumentException("serverId cannot be empty");
        }
        if (toolName == null || toolName.isBlank()) {
            throw new IllegalArgumentException("toolName cannot be empty");
        }
        requireSigningKey();

        try {
            ObjectNode payload = objectMapper.createObjectNode();
            payload.put("mcpServerId", serverId);
            payload.put("toolName", toolName);
            if (mcpUrl != null) {
                payload.put("mcpUrl", mcpUrl);
            }
            if (mcpName != null) {
                payload.put("mcpName", mcpName);
            }
            payload.put("connectionType", "attested");

            String agentId = getAgentId();
            String response = postWithSignature("/api/v1/sdk-api/agents/" + agentId + "/mcp-connections", payload.toString());
            return objectMapper.readValue(response, new TypeReference<Map<String, Object>>() {});
        } catch (AIMException e) {
            throw new AIMException("Failed to record MCP connection: " + e.getMessage(),
                    e.getErrorCode(), e.getStatusCode(), e);
        } catch (Exception e) {
            throw new AIMException("Failed to record MCP connection: " + e.getMessage(), e);
        }
    }

    /**
     * Submit cryptographic attestation for an MCP server.
     * Uses challenge-response mechanism for proof of key possession.
     *
     * @param mcpServerId       MCP server ID
     * @param mcpUrl            URL of the MCP server
     * @param mcpName           Name of the MCP server
     * @param capabilitiesFound List of capabilities discovered
     * @param latencyMs         Connection latency in milliseconds
     * @return Map containing attestation result
     */
    public Map<String, Object> attestMcp(String mcpServerId, String mcpUrl, String mcpName,
                                         List<String> capabilitiesFound, double latencyMs) {
        try {
            String agentId = getAgentId();
            String timestamp = java.time.Instant.now().toString();

            // Step 1: Get challenge from server (proof of key possession)
            String challenge = null;
            try {
                String challengeUrl = "/api/v1/mcp-servers/" + mcpServerId + "/challenge?agent_id=" + agentId;
                String challengeResponse = get(challengeUrl);
                JsonNode challengeJson = objectMapper.readTree(challengeResponse);
                if (challengeJson.has("challenge")) {
                    challenge = challengeJson.get("challenge").asText();
                    logger.info("Obtained attestation challenge for MCP server: {}", mcpServerId);
                }
            } catch (Exception e) {
                logger.warn("Could not get challenge, proceeding without: {}", e.getMessage());
                // Continue without challenge for backward compatibility
            }

            // Step 2: Build attestation payload with sorted keys (alphabetical order)
            // Backend expects camelCase keys: agentId, capabilitiesFound, challenge, connectionLatencyMs, etc.
            // TreeMap sorts keys alphabetically, matching backend's canonical JSON
            Map<String, Object> attestationData = new TreeMap<>();  // TreeMap for sorted keys
            attestationData.put("agentId", agentId);
            attestationData.put("capabilitiesFound", capabilitiesFound != null ? capabilitiesFound : Collections.emptyList());
            if (challenge != null) {
                attestationData.put("challenge", challenge);  // Include challenge for proof of key possession
            }
            attestationData.put("connectionLatencyMs", latencyMs);
            attestationData.put("connectionSuccessful", true);
            attestationData.put("healthCheckPassed", true);
            attestationData.put("mcpName", mcpName);
            attestationData.put("mcpUrl", mcpUrl);
            attestationData.put("sdkVersion", "2.0.0");  // SDK version for attestation
            attestationData.put("timestamp", timestamp);

            // Step 3: Create canonical JSON matching backend format EXACTLY
            // Backend uses compact JSON with no spaces: {"key1":"value1","key2":"value2"}
            String canonicalJson = createCompactJson(attestationData);
            String signature = sign(canonicalJson);
            logger.debug("Attestation canonical JSON: {}", canonicalJson);

            // Step 4: Build request payload
            ObjectNode request = objectMapper.createObjectNode();
            request.set("attestation", objectMapper.valueToTree(attestationData));
            request.put("signature", signature);

            String response = post("/api/v1/mcp-servers/" + mcpServerId + "/attest", request.toString());
            logger.info("Submitted attestation for MCP server: {} ({})", mcpName, mcpServerId);
            return objectMapper.readValue(response, new TypeReference<Map<String, Object>>() {});
        } catch (Exception e) {
            throw new AIMException("Failed to attest MCP server: " + e.getMessage(), e);
        }
    }

    /**
     * Submit an isolation attestation for this agent.
     * Reports the agent's runtime isolation posture (sandbox, network, filesystem, process)
     * to AIM. Contributes to the Execution Isolation trust factor (Factor 9).
     *
     * @param sandbox    Sandbox type
     * @param network    Network isolation level
     * @param filesystem Filesystem isolation level
     * @param process    Process isolation level
     * @return Map containing attestation ID and computed isolation score
     * @throws AIMException if this client was not made with {@code secure(...)} and so has no key to
     *                      sign with (no request is sent), or if the server refuses the report
     */
    public Map<String, Object> attestIsolation(
            SandboxType sandbox,
            NetworkIsolation network,
            FilesystemIsolation filesystem,
            ProcessIsolation process) {
        requireSigningKey();

        try {
            String agentId = getAgentId();

            Map<String, String> payload = new HashMap<>();
            payload.put("sandbox", sandbox.getValue());
            payload.put("network", network.getValue());
            payload.put("filesystem", filesystem.getValue());
            payload.put("process", process.getValue());

            String path = "/api/v1/sdk-api/agents/" + agentId + "/isolation-attestation";
            String jsonPayload = objectMapper.writeValueAsString(payload);
            String response = postWithSignature(path, jsonPayload);
            logger.info("Submitted isolation attestation for agent: {}", agentId);
            return objectMapper.readValue(response, new TypeReference<Map<String, Object>>() {});
        } catch (AIMException e) {
            throw new AIMException("Failed to submit isolation attestation: " + e.getMessage(),
                    e.getErrorCode(), e.getStatusCode(), e);
        } catch (Exception e) {
            throw new AIMException("Failed to submit isolation attestation: " + e.getMessage(), e);
        }
    }

    /**
     * Create compact JSON matching Python's format: json.dumps(data, sort_keys=True, separators=(',', ':'))
     * This is used for attestation signing - NO SPACES after separators.
     */
    private String createCompactJson(Map<String, Object> map) {
        StringBuilder sb = new StringBuilder();
        sb.append("{");
        boolean first = true;
        // TreeMap already provides sorted keys
        for (Map.Entry<String, Object> entry : map.entrySet()) {
            if (!first) {
                sb.append(",");  // Python separator: ',' (no space!)
            }
            first = false;
            sb.append("\"").append(entry.getKey()).append("\":");  // Python separator: ':' (no space!)
            sb.append(valueToCompactJson(entry.getValue()));
        }
        sb.append("}");
        return sb.toString();
    }

    /**
     * Convert a value to compact JSON string format (no spaces).
     */
    @SuppressWarnings("unchecked")
    private String valueToCompactJson(Object value) {
        if (value == null) {
            return "null";
        } else if (value instanceof String) {
            return "\"" + escapeJsonString((String) value) + "\"";
        } else if (value instanceof Number || value instanceof Boolean) {
            return value.toString();
        } else if (value instanceof Map) {
            // Recursively handle nested maps (sort keys)
            Map<String, Object> sortedMap = new TreeMap<>((Map<String, Object>) value);
            return createCompactJson(sortedMap);
        } else if (value instanceof List) {
            List<?> list = (List<?>) value;
            StringBuilder sb = new StringBuilder("[");
            for (int i = 0; i < list.size(); i++) {
                if (i > 0) sb.append(",");  // No space!
                sb.append(valueToCompactJson(list.get(i)));
            }
            sb.append("]");
            return sb.toString();
        } else {
            // Fallback: use ObjectMapper for complex objects
            try {
                return objectMapper.writeValueAsString(value);
            } catch (Exception e) {
                return "\"" + value.toString() + "\"";
            }
        }
    }

    /**
     * List the MCP servers of this agent's organization.
     *
     * The route answers every server of the organization; this returns the
     * first {@code limit} of them, in the order the route answered.
     *
     * @param limit Maximum number of servers to return
     * @return List of MCP server details
     * @throws IllegalArgumentException if {@code limit} is negative; nothing is sent
     * @throws AIMException if the request fails or the answer carries no {@code mcpServers} array
     */
    public List<Map<String, Object>> listMcpServers(int limit) {
        if (limit < 0) {
            throw new IllegalArgumentException("limit must not be negative: " + limit);
        }
        Map<String, Object> result;
        try {
            String agentId = getAgentId();
            // Use SDK API endpoint (Ed25519 auth) instead of dashboard API (JWT auth)
            String response = get("/api/v1/sdk-api/agents/" + agentId + "/mcp-servers");
            result = objectMapper.readValue(response, new TypeReference<Map<String, Object>>() {});
        } catch (Exception e) {
            throw new AIMException("Failed to list MCP servers: " + e.getMessage(), e);
        }
        Object servers = result.get("mcpServers");
        if (!(servers instanceof List)) {
            throw new AIMException("Failed to list MCP servers: the answer carries no mcpServers array");
        }
        List<Map<String, Object>> list = (List<Map<String, Object>>) servers;
        return new ArrayList<>(list.subList(0, Math.min(limit, list.size())));
    }

    /**
     * Gets the agent ID.
     * If not cached, fetches it from the backend.
     *
     * @return the agent ID
     */
    public String getAgentId() {
        if (agentId != null && !agentId.isEmpty()) {
            return agentId;
        }
        // Try to get from agent details
        try {
            Map<String, Object> details = getAgentDetails();
            String id = (String) details.get("id");
            if (id == null) {
                id = (String) details.get("agentId");
            }
            return id;
        } catch (Exception e) {
            throw new AIMException("Cannot determine agent ID", e);
        }
    }

    /**
     * Create deterministic JSON matching Python's format.
     * Python uses: json.dumps(payload, sort_keys=True, separators=(', ', ': '))
     * This produces: {"key1": value1, "key2": value2} with specific spacing.
     */
    private String createDeterministicJson(Map<String, Object> map) {
        StringBuilder sb = new StringBuilder();
        sb.append("{");
        boolean first = true;
        // TreeMap already provides sorted keys
        for (Map.Entry<String, Object> entry : map.entrySet()) {
            if (!first) {
                sb.append(", ");  // Python separator: ', '
            }
            first = false;
            sb.append("\"").append(entry.getKey()).append("\": ");  // Python separator: ': '
            sb.append(valueToJson(entry.getValue()));
        }
        sb.append("}");
        return sb.toString();
    }

    /**
     * Convert a value to JSON string format.
     */
    @SuppressWarnings("unchecked")
    private String valueToJson(Object value) {
        if (value == null) {
            return "null";
        } else if (value instanceof String) {
            return "\"" + escapeJsonString((String) value) + "\"";
        } else if (value instanceof Number || value instanceof Boolean) {
            return value.toString();
        } else if (value instanceof Map) {
            // Recursively handle nested maps (sort keys)
            Map<String, Object> sortedMap = new TreeMap<>((Map<String, Object>) value);
            return createDeterministicJson(sortedMap);
        } else if (value instanceof List) {
            List<?> list = (List<?>) value;
            StringBuilder sb = new StringBuilder("[");
            for (int i = 0; i < list.size(); i++) {
                if (i > 0) sb.append(", ");
                sb.append(valueToJson(list.get(i)));
            }
            sb.append("]");
            return sb.toString();
        } else {
            // Fallback: use ObjectMapper for complex objects
            try {
                return objectMapper.writeValueAsString(value);
            } catch (Exception e) {
                return "\"" + value.toString() + "\"";
            }
        }
    }

    /**
     * Escape special characters in JSON strings.
     */
    private String escapeJsonString(String s) {
        return s.replace("\\", "\\\\")
                .replace("\"", "\\\"")
                .replace("\n", "\\n")
                .replace("\r", "\\r")
                .replace("\t", "\\t");
    }

    /**
     * Sign data using Ed25519.
     */
    private String sign(String data) {
        try {
            Ed25519PrivateKeyParameters privateKeyParams = new Ed25519PrivateKeyParameters(privateKey, 0);
            Ed25519Signer signer = new Ed25519Signer();
            signer.init(true, privateKeyParams);
            byte[] dataBytes = data.getBytes(StandardCharsets.UTF_8);
            signer.update(dataBytes, 0, dataBytes.length);
            byte[] signature = signer.generateSignature();
            return Base64.getEncoder().encodeToString(signature);
        } catch (Exception e) {
            throw new AIMException("Failed to sign data: " + e.getMessage(), e);
        }
    }

    /**
     * Make a GET request to AIM.
     * Auth header and retry are handled by interceptors automatically.
     */
    private String get(String path) throws IOException {
        return get(HttpUrl.get(aimUrl + path));
    }

    /**
     * Make a GET request to a URL whose query parameters were added through
     * {@link HttpUrl.Builder}, which encodes each name and value.
     */
    private String get(HttpUrl url) throws IOException {
        Request request = new Request.Builder()
                .url(url)
                .get()
                .build();

        try (Response response = httpClient.newCall(request).execute()) {
            if (!response.isSuccessful()) {
                String errorBody = response.body() != null ? response.body().string() : "";
                throw new AIMException("Request failed: " + response.code() + " - " + errorBody,
                        "HTTP_ERROR", response.code());
            }
            return response.body().string();
        }
    }

    /**
     * Make a POST request to AIM.
     * Auth header and retry are handled by interceptors automatically.
     */
    private String post(String path, String json) throws IOException {
        RequestBody body = RequestBody.create(json, JSON);

        Request request = new Request.Builder()
                .url(aimUrl + path)
                .post(body)
                .build();

        try (Response response = httpClient.newCall(request).execute()) {
            if (!response.isSuccessful()) {
                String errorBody = response.body() != null ? response.body().string() : "";
                throw new AIMException("Request failed: " + response.code() + " - " + errorBody,
                        "HTTP_ERROR", response.code());
            }
            return response.body().string();
        }
    }

    /**
     * Gets the agent name.
     *
     * @return the agent name
     */
    public String getAgentName() {
        return agentName;
    }

    /**
     * Gets the AIM server URL.
     *
     * @return the AIM server URL
     */
    public String getAimUrl() {
        return aimUrl;
    }

    /**
     * Gets the current access token.
     * Ensures the token is valid before returning.
     *
     * @return the current access token
     */
    public String getAccessToken() {
        ensureValidToken();
        return accessToken;
    }

    /**
     * Gets the agent type.
     *
     * @return the agent type
     */
    public AgentType getAgentType() {
        return agentType;
    }

    // ========================================================================
    // CAPABILITY MANAGEMENT
    // ========================================================================

    /**
     * Request an additional capability for the agent.
     * When an agent needs a capability that wasn't granted during registration,
     * it can request it through this method. The request will be sent to admins for approval.
     *
     * @param capabilityType Type of capability being requested (e.g., "write_database")
     * @param reason Business justification for the capability request (minimum 10 characters)
     * @param metadata accepted and not sent: the capability request route reads the capability
     *                 type and the reason only, so put any context the approver needs in the reason
     * @return Map containing request details (id, status, etc.)
     */
    public Map<String, Object> requestCapability(String capabilityType, String reason, Map<String, Object> metadata) {
        if (capabilityType == null || capabilityType.isEmpty()) {
            throw new ConfigurationException("capabilityType must be a non-empty string");
        }
        if (reason == null || reason.length() < 10) {
            throw new ConfigurationException("reason must be at least 10 characters");
        }

        try {
            ObjectNode payload = objectMapper.createObjectNode();
            payload.put("capabilityType", capabilityType);
            payload.put("reason", reason);
            if (metadata != null && !metadata.isEmpty()) {
                logger.warn("requestCapability does not send metadata: the capability request route reads "
                        + "the capability type and the reason only");
            }

            String agentId = getAgentId();
            String url = "/api/v1/sdk-api/agents/" + agentId + "/capability-requests";
            String response = post(url, payload.toString());
            return objectMapper.readValue(response, new TypeReference<Map<String, Object>>() {});
        } catch (AIMException e) {
            // Handle 409 Conflict - capability request already exists
            if (e.getMessage().contains("409")) {
                logger.info("Capability request for '{}' already exists", capabilityType);
                Map<String, Object> result = new HashMap<>();
                result.put("status", "already_exists");
                result.put("message", "A capability request for '" + capabilityType + "' already exists");
                result.put("capabilityType", capabilityType);
                return result;
            }
            throw e;
        } catch (Exception e) {
            throw new AIMException("Failed to request capability: " + e.getMessage(), e);
        }
    }

    /**
     * Register a capability that this agent intends to use.
     * Different from requestCapability - declares intended capabilities for visibility/tracking.
     * In MONITORING mode: Capabilities are automatically granted.
     * In STRICT mode: Creates a pending request requiring admin approval.
     *
     * @param capabilityType The capability to register (e.g., "weather:check", "db:read")
     * @param description Optional description of what this capability does
     * @param riskLevel Risk level ("low", "medium", "high", "critical")
     * @return Map containing registration result; "status" is the outcome AIM answered
     *         with: "granted", "pending" (with "requestId" when the request is new) or
     *         "already_exists"
     * @throws AIMException if AIM refuses or fails the registration, including a 404
     */
    public Map<String, Object> registerCapability(String capabilityType, String description, String riskLevel) {
        if (capabilityType == null || capabilityType.isEmpty()) {
            throw new ConfigurationException("capabilityType must be a non-empty string");
        }
        if (riskLevel == null) {
            riskLevel = "medium";
        }

        try {
            ObjectNode payload = objectMapper.createObjectNode();
            payload.put("capabilityType", capabilityType);
            payload.put("description", description != null ? description : "Registered capability: " + capabilityType);
            payload.put("riskLevel", riskLevel);

            Map<String, Object> result = postCapabilityRegistration(capabilityType, payload);

            // Build response
            Map<String, Object> returnResult = new HashMap<>();
            returnResult.put("success", true);
            returnResult.put("capabilityType", capabilityType);
            returnResult.put("status", result.get("status"));
            returnResult.put("message", result.getOrDefault("message", "Capability '" + capabilityType + "' registered"));
            if (result.containsKey("requestId")) {
                returnResult.put("requestId", result.get("requestId"));
            }
            return returnResult;
        } catch (AIMException e) {
            throw e;
        } catch (Exception e) {
            logger.warn("Failed to register capability '{}': {}", capabilityType, e.getMessage());
            Map<String, Object> result = new HashMap<>();
            result.put("success", false);
            result.put("capabilityType", capabilityType);
            result.put("status", "error");
            result.put("message", e.getMessage());
            return result;
        }
    }

    /**
     * Posts one capability registration and returns the outcome AIM answered with.
     *
     * The registration route follows the organization's enforcement mode. It
     * answers a new capability with 201 "granted" (monitoring mode) or 202
     * "pending" with a requestId (strict mode), and a repeat with 409 carrying
     * "already_exists" or "pending". Those 409 bodies are outcomes and are
     * returned. Any other status, or a body without one of those outcomes, raises.
     */
    private Map<String, Object> postCapabilityRegistration(String capabilityType, ObjectNode payload) throws IOException {
        Request request = new Request.Builder()
                .url(aimUrl + "/api/v1/sdk-api/agents/" + getAgentId() + "/capabilities/register")
                .post(RequestBody.create(payload.toString(), JSON))
                .build();

        try (Response response = httpClient.newCall(request).execute()) {
            int code = response.code();
            String body = response.body() != null ? response.body().string() : "";
            if (!response.isSuccessful() && code != 409) {
                throw new AIMException("Failed to register capability '" + capabilityType
                        + "': Request failed: " + code + " - " + body, "HTTP_ERROR", code);
            }
            Map<String, Object> answer;
            try {
                answer = objectMapper.readValue(body, new TypeReference<Map<String, Object>>() {});
            } catch (IOException e) {
                answer = null;
            }
            Object status = answer != null ? answer.get("status") : null;
            if (!CAPABILITY_REGISTRATION_OUTCOMES.contains(status)) {
                throw new AIMException("Failed to register capability '" + capabilityType
                        + "': AIM answered " + code + " without a known outcome (status " + status + ")",
                        "HTTP_ERROR", code);
            }
            return answer;
        }
    }

    // ========================================================================
    // JIT (JUST-IN-TIME) APPROVAL
    // ========================================================================

    /**
     * Wait for JIT (Just-in-Time) approval.
     * Polls the AIM server for verification approval. Each poll is signed with
     * the agent's Ed25519 key, so the agent must be registered.
     *
     * @param verificationId ID of the verification request
     * @param timeoutSeconds Maximum time to wait for approval
     * @return VerificationResult when approved
     * @throws ActionDeniedException if the action is denied, with the denial reason AIM
     *         answered when it gave one, or if the verification expired before approval
     * @throws JITAccessTimeoutException if the request is still undecided when
     *         timeoutSeconds have passed; it is a VerificationException
     * @throws VerificationException if the wait is interrupted, or if the
     *         agent has no signing key or the IDs are not UUIDs
     */
    public VerificationResult waitForApproval(String verificationId, int timeoutSeconds) {
        return waitForApproval(verificationId, timeoutSeconds, null, null);
    }

    /**
     * Wait for JIT (Just-in-Time) approval with capability/resource info.
     * Polls the AIM server for verification approval.
     *
     * @param verificationId ID of the verification request
     * @param timeoutSeconds Maximum time to wait for approval
     * @param capability     The capability being verified (for result)
     * @param resource       The resource being accessed (for result)
     * @return VerificationResult when approved
     * @throws ActionDeniedException if the action is denied or the verification expired
     * @throws JITAccessTimeoutException if the request is still undecided at the timeout
     * @throws VerificationException if the wait is interrupted
     */
    private VerificationResult waitForApproval(String verificationId, int timeoutSeconds,
                                               String capability, String resource) {
        if (privateKey == null || agentId == null) {
            throw new VerificationException(
                    "Cannot poll verification: the agent has no signing key or agent ID; register the agent first");
        }
        String vid = canonicalUuid(verificationId, "verification ID");
        String agent = canonicalUuid(agentId, "agent ID");

        long startTime = System.currentTimeMillis();
        long pollInterval = 2000; // Start with 2 second polls
        long maxPollInterval = 10000; // Max 10 seconds between polls

        while (System.currentTimeMillis() - startTime < timeoutSeconds * 1000L) {
            try {
                String response = getVerificationSigned(vid, agent);
                Map<String, Object> result = objectMapper.readValue(response, new TypeReference<Map<String, Object>>() {});

                String status = (String) result.get("status");
                String enforcementMode = result.containsKey("enforcementMode") ? (String) result.get("enforcementMode") : "monitoring";
                if ("approved".equalsIgnoreCase(status) || "auto-approved".equalsIgnoreCase(status) || "verified".equalsIgnoreCase(status)) {
                    logger.info("JIT approval granted for verification {} (status: {})", verificationId, status);
                    return VerificationResult.builder()
                            .verified(true)
                            .status(status)
                            .verificationId(verificationId)
                            .capability(capability)
                            .resource(resource)
                            .enforcementMode(enforcementMode)
                            .timestamp(Instant.now())
                            .build();
                }

                if ("denied".equalsIgnoreCase(status) || "rejected".equalsIgnoreCase(status)) {
                    Object reason = result.get("denialReason");
                    String message = reason instanceof String && !((String) reason).isEmpty()
                            ? (String) reason
                            : "Action denied by administrator";
                    logger.warn("JIT approval denied for verification {}: {}", verificationId, message);
                    throw new ActionDeniedException(message, capability, resource);
                }

                // An expired verification is never approved: stop waiting.
                if ("expired".equalsIgnoreCase(status)) {
                    logger.warn("JIT approval for verification {} expired", verificationId);
                    throw new ActionDeniedException(
                            "Verification " + verificationId + " expired before it was approved",
                            capability, resource);
                }

                // Still pending, continue polling
                logger.debug("Waiting for JIT approval (status: {})", status);
                Thread.sleep(pollInterval);
                pollInterval = Math.min((long) (pollInterval * 1.5), maxPollInterval);

            } catch (ActionDeniedException e) {
                throw e;
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                throw new VerificationException("Interrupted while waiting for approval", e);
            } catch (Exception e) {
                logger.warn("Error polling verification status: {}", e.getMessage());
                try {
                    Thread.sleep(pollInterval);
                } catch (InterruptedException ie) {
                    Thread.currentThread().interrupt();
                    throw new VerificationException("Interrupted while waiting for approval", ie);
                }
                pollInterval = Math.min((long) (pollInterval * 1.5), maxPollInterval);
            }
        }

        throw new JITAccessTimeoutException(verificationId, timeoutSeconds);
    }

    /**
     * The message signed to read one of the agent's own verifications: GET,
     * the verification path, the agent ID and the Unix timestamp joined by
     * newlines with no trailing newline. Both IDs must already be in canonical
     * lowercase form, which is how the platform rebuilds them.
     */
    static String verificationReadMessage(String verificationId, String agentId, String timestamp) {
        return "GET\n" + VERIFICATIONS_PATH + verificationId + "\n" + agentId + "\n" + timestamp;
    }

    /**
     * Read one of this agent's verifications. The endpoint authenticates the
     * caller by the X-AIM-Agent-ID, X-AIM-Timestamp and X-AIM-Signature
     * headers, not by a bearer token, so this goes out on the client without
     * the auth interceptor.
     */
    private String getVerificationSigned(String verificationId, String agent) throws IOException {
        String timestamp = String.valueOf(System.currentTimeMillis() / 1000);
        String signature = sign(verificationReadMessage(verificationId, agent, timestamp));

        Request request = new Request.Builder()
                .url(aimUrl + VERIFICATIONS_PATH + verificationId)
                .get()
                .header("X-AIM-Agent-ID", agent)
                .header("X-AIM-Timestamp", timestamp)
                .header("X-AIM-Signature", signature)
                .build();

        try (Response response = authClient.newCall(request).execute()) {
            if (!response.isSuccessful()) {
                String errorBody = response.body() != null ? response.body().string() : "";
                throw new AIMException("Request failed: " + response.code() + " - " + errorBody,
                        "HTTP_ERROR", response.code());
            }
            return response.body().string();
        }
    }

    /**
     * Canonical lowercase form of a UUID, as the platform formats it when it
     * rebuilds a signed message. UUID.fromString also accepts shortened
     * groups and expands them, which would name a different ID, so only the
     * full 8-4-4-4-12 form in either case is accepted.
     */
    private static String canonicalUuid(String value, String what) {
        try {
            String canonical = UUID.fromString(value).toString();
            if (canonical.equals(value.toLowerCase(Locale.ROOT))) {
                return canonical;
            }
        } catch (IllegalArgumentException | NullPointerException e) {
            // fall through to the refusal below
        }
        throw new VerificationException("Cannot poll verification: the " + what + " is not a UUID: " + value);
    }

    // ========================================================================
    // AGENT MANAGEMENT
    // ========================================================================

    /**
     * List agents in the user's organization.
     *
     * @param limit Maximum number of agents to return (default 50, max 100)
     * @param offset Pagination offset
     * @param status Filter by status: "pending", "verified", "suspended" or "revoked"
     * @param agentType Filter by agent type
     * @return Map containing agents list and pagination info
     */
    public Map<String, Object> listAgents(int limit, int offset, String status, AgentType agentType) {
        try {
            HttpUrl.Builder url = HttpUrl.get(aimUrl + "/api/v1/agents").newBuilder()
                    .addQueryParameter("limit", String.valueOf(Math.min(limit, 100)))
                    .addQueryParameter("offset", String.valueOf(offset));
            if (status != null && !status.isEmpty()) {
                url.addQueryParameter("status", status);
            }
            if (agentType != null) {
                url.addQueryParameter("agentType", agentType.getValue());
            }

            String response = get(url.build());
            return objectMapper.readValue(response, new TypeReference<Map<String, Object>>() {});
        } catch (Exception e) {
            throw new AIMException("Failed to list agents: " + e.getMessage(), e);
        }
    }

    /**
     * Lists agents with default parameters.
     *
     * @return a map containing the list of agents
     */
    public Map<String, Object> listAgents() {
        return listAgents(50, 0, null, null);
    }

    /**
     * Update an agent's details.
     *
     * @param targetAgentId Agent ID to update (defaults to current agent)
     * @param displayName New display name
     * @param description New description
     * @param version New version
     * @param repositoryUrl New repository URL
     * @param documentationUrl New documentation URL
     * @return Map containing updated agent details
     */
    public Map<String, Object> updateAgent(String targetAgentId, String displayName, String description,
                                           String version, String repositoryUrl, String documentationUrl) {
        if (targetAgentId == null || targetAgentId.isEmpty()) {
            targetAgentId = getAgentId();
        }

        ObjectNode payload = objectMapper.createObjectNode();
        if (displayName != null) payload.put("displayName", displayName);
        if (description != null) payload.put("description", description);
        if (version != null) payload.put("version", version);
        if (repositoryUrl != null) payload.put("repositoryUrl", repositoryUrl);
        if (documentationUrl != null) payload.put("documentationUrl", documentationUrl);

        if (payload.isEmpty()) {
            throw new ConfigurationException("At least one field must be provided for update");
        }

        try {
            String url = "/api/v1/agents/" + targetAgentId;
            String response = put(url, payload.toString());
            return objectMapper.readValue(response, new TypeReference<Map<String, Object>>() {});
        } catch (Exception e) {
            throw new AIMException("Failed to update agent: " + e.getMessage(), e);
        }
    }

    /**
     * Delete/deactivate an agent (soft delete).
     * WARNING: This action cannot be easily undone.
     *
     * @param targetAgentId Agent ID to delete (cannot delete current agent)
     * @return {"success": true} when AIM answers the deletion with no content, as it
     *         does on success; otherwise the JSON object it answered with
     */
    public Map<String, Object> deleteAgent(String targetAgentId) {
        String currentAgentId = getAgentId();
        if (targetAgentId.equals(currentAgentId)) {
            throw new ConfigurationException("Cannot delete the currently authenticated agent");
        }

        try {
            String url = "/api/v1/agents/" + targetAgentId;
            String response = delete(url);
            if (response == null || response.isBlank()) {
                Map<String, Object> result = new HashMap<>();
                result.put("success", true);
                return result;
            }
            return objectMapper.readValue(response, new TypeReference<Map<String, Object>>() {});
        } catch (Exception e) {
            throw new AIMException("Failed to delete agent: " + e.getMessage(), e);
        }
    }

    // ========================================================================
    // ADDITIONAL SDK FEATURES
    // ========================================================================

    /**
     * Create/register a new agent through an authenticated client.
     * This allows an authenticated user to create a new agent programmatically.
     *
     * @param name           Agent name (required, must be unique within organization)
     * @param displayName    Human-readable display name (optional)
     * @param description    Agent description (optional)
     * @param agentType      Type of agent (optional, defaults to CUSTOM)
     * @param version        Agent version (optional)
     * @param capabilities   List of initial capabilities (optional)
     * @param mcpServers     List of MCP servers this agent uses (optional)
     * @return Map containing new agent details including agentId
     */
    public Map<String, Object> createNewAgent(String name, String displayName, String description,
                                              AgentType agentType, String version,
                                              List<String> capabilities, List<String> mcpServers) {
        if (name == null || name.isEmpty()) {
            throw new ConfigurationException("Agent name is required");
        }

        try {
            ObjectNode payload = objectMapper.createObjectNode();
            payload.put("name", name);
            payload.put("displayName", displayName != null ? displayName : name);
            if (description != null) payload.put("description", description);
            payload.put("agentType", agentType != null ? agentType.getValue() : AgentType.CUSTOM.getValue());
            if (version != null) payload.put("version", version);

            if (capabilities != null && !capabilities.isEmpty()) {
                var capsArray = payload.putArray("capabilities");
                for (String cap : capabilities) {
                    capsArray.add(cap);
                }
            }

            if (mcpServers != null && !mcpServers.isEmpty()) {
                var mcpArray = payload.putArray("talksTo");
                for (String mcp : mcpServers) {
                    mcpArray.add(mcp);
                }
            }

            String response = post("/api/v1/agents", payload.toString());
            return objectMapper.readValue(response, new TypeReference<Map<String, Object>>() {});
        } catch (Exception e) {
            throw new AIMException("Failed to create new agent: " + e.getMessage(), e);
        }
    }

    /**
     * Report capabilities to AIM.
     * Each distinct capability is registered once, one at a time and in the order it
     * first appears, through the registration route that follows the organization's
     * enforcement mode: in monitoring mode a capability is granted, in strict mode it
     * stays pending until an administrator approves it.
     *
     * @param capabilities List of capability types to report
     * @return Map with "granted" (granted now or already held), "pending" (awaiting
     *         approval), "total" (distinct capabilities) and "results" (one map per
     *         distinct capability, in order, with "capabilityType", "status" ("granted",
     *         "already_exists" or "pending"), "message" and, for a newly created pending
     *         request, "requestId")
     * @throws ConfigurationException if an entry is null or empty; nothing is sent
     * @throws AIMException if AIM refuses or fails a registration, or answers without a
     *         known outcome; the capabilities after it are not sent
     */
    public Map<String, Object> reportCapabilities(List<String> capabilities) {
        Set<String> distinct = new LinkedHashSet<>();
        if (capabilities != null) {
            for (String capabilityType : capabilities) {
                if (capabilityType == null || capabilityType.isEmpty()) {
                    throw new ConfigurationException("reportCapabilities takes capability types as non-empty strings");
                }
                distinct.add(capabilityType);
            }
        }

        List<Map<String, Object>> results = new ArrayList<>();
        int grantedCount = 0;
        int pendingCount = 0;
        for (String capabilityType : distinct) {
            ObjectNode payload = objectMapper.createObjectNode();
            payload.put("capabilityType", capabilityType);

            Map<String, Object> answer;
            try {
                answer = postCapabilityRegistration(capabilityType, payload);
            } catch (IOException e) {
                throw new AIMException("Failed to register capability '" + capabilityType + "': "
                        + e.getMessage(), "NETWORK_ERROR", 0, e);
            }

            String status = (String) answer.get("status");
            Map<String, Object> outcome = new LinkedHashMap<>();
            outcome.put("capabilityType", capabilityType);
            outcome.put("status", status);
            outcome.put("message", answer.getOrDefault("message", ""));
            if ("pending".equals(status) && answer.get("requestId") != null) {
                outcome.put("requestId", answer.get("requestId"));
            }
            results.add(outcome);

            if ("pending".equals(status)) {
                pendingCount++;
            } else {
                grantedCount++;
            }
        }

        Map<String, Object> result = new HashMap<>();
        result.put("granted", grantedCount);
        result.put("pending", pendingCount);
        result.put("total", distinct.size());
        result.put("results", results);
        return result;
    }

    /**
     * Report capabilities to AIM.
     *
     * @param capabilities List of capability types to report
     * @param scope        Ignored; capability registration does not take a scope
     * @return see {@link #reportCapabilities(List)}
     * @deprecated {@code scope} is ignored and passing one logs a warning. Use
     *             {@link #reportCapabilities(List)}.
     */
    @Deprecated
    public Map<String, Object> reportCapabilities(List<String> capabilities, Map<String, Object> scope) {
        if (scope != null) {
            logger.warn("The scope argument of reportCapabilities is deprecated and is ignored: "
                    + "capability registration does not take a scope.");
        }
        return reportCapabilities(capabilities);
    }

    /**
     * Report SDK integration status to AIM dashboard.
     * Updates the Detection tab to show SDK is installed and integrated.
     *
     * @param sdkVersion   SDK version string (e.g., "aim-sdk-java@2.0.0")
     * @param platform     Platform/language (e.g., "java", "python", "go")
     * @param capabilities Optional list of SDK capabilities enabled
     * @return Map with success status and message
     * @throws AIMException if this client was not made with {@code secure(...)} and so has no key to
     *                      sign with (no request is sent), or if the server refuses the report
     */
    public Map<String, Object> reportSdkIntegration(String sdkVersion, String platform,
                                                     List<String> capabilities) {
        requireSigningKey();

        try {
            ObjectNode detectionEvent = objectMapper.createObjectNode();
            detectionEvent.put("mcpServer", "aim-sdk-integration");
            detectionEvent.put("detectionMethod", "sdk_integration");
            detectionEvent.put("confidence", 100.0);
            detectionEvent.put("sdkVersion", sdkVersion != null ? sdkVersion : "aim-sdk-java@2.0.0");
            detectionEvent.put("timestamp", Instant.now().toString());

            ObjectNode details = objectMapper.createObjectNode();
            details.put("platform", platform != null ? platform : "java");
            details.put("integrated", true);
            if (capabilities != null) {
                var capsArray = details.putArray("capabilities");
                for (String cap : capabilities) {
                    capsArray.add(cap);
                }
            }
            detectionEvent.set("details", details);

            ObjectNode payload = objectMapper.createObjectNode();
            var detectionsArray = payload.putArray("detections");
            detectionsArray.add(detectionEvent);

            String agentId = getAgentId();
            String response = postWithSignature("/api/v1/sdk-api/agents/" + agentId + "/detection/report", payload.toString());
            return objectMapper.readValue(response, new TypeReference<Map<String, Object>>() {});
        } catch (AIMException e) {
            throw new AIMException("Failed to report SDK integration: " + e.getMessage(),
                    e.getErrorCode(), e.getStatusCode(), e);
        } catch (Exception e) {
            throw new AIMException("Failed to report SDK integration: " + e.getMessage(), e);
        }
    }

    /**
     * Report MCP server detections to AIM.
     * Used for auto-detection of MCP servers by the SDK.
     *
     * @param detections List of detection events, each containing:
     *                   - mcpServer: Server name or ID
     *                   - detectionMethod: How it was detected
     *                   - confidence: Detection confidence (0-100)
     *                   - sdkVersion: SDK version
     * @return Map with detectionsProcessed count
     * @throws AIMException if this client was not made with {@code secure(...)} and so has no key to
     *                      sign with (no request is sent), or if the server refuses the report
     */
    public Map<String, Object> reportDetections(List<Map<String, Object>> detections) {
        if (detections == null || detections.isEmpty()) {
            Map<String, Object> result = new HashMap<>();
            result.put("detectionsProcessed", 0);
            return result;
        }
        requireSigningKey();

        try {
            // Add timestamps if not present
            for (Map<String, Object> detection : detections) {
                if (!detection.containsKey("timestamp")) {
                    detection.put("timestamp", Instant.now().toString());
                }
                if (!detection.containsKey("sdkVersion")) {
                    detection.put("sdkVersion", "aim-sdk-java@2.0.0");
                }
            }

            ObjectNode payload = objectMapper.createObjectNode();
            payload.set("detections", objectMapper.valueToTree(detections));

            String agentId = getAgentId();
            String response = postWithSignature("/api/v1/sdk-api/agents/" + agentId + "/detection/report", payload.toString());
            return objectMapper.readValue(response, new TypeReference<Map<String, Object>>() {});
        } catch (AIMException e) {
            throw new AIMException("Failed to report detections: " + e.getMessage(),
                    e.getErrorCode(), e.getStatusCode(), e);
        } catch (Exception e) {
            throw new AIMException("Failed to report detections: " + e.getMessage(), e);
        }
    }

    /**
     * Get the SDK version string.
     *
     * @return SDK version string
     */
    public static String getSdkVersion() {
        return "aim-sdk-java@2.0.0";
    }

    /**
     * Make a PUT request to AIM.
     */
    private String put(String path, String json) throws IOException {
        RequestBody body = RequestBody.create(json, JSON);
        Request request = new Request.Builder()
                .url(aimUrl + path)
                .put(body)
                .build();

        try (Response response = httpClient.newCall(request).execute()) {
            if (!response.isSuccessful()) {
                String errorBody = response.body() != null ? response.body().string() : "";
                throw new AIMException("Request failed: " + response.code() + " - " + errorBody,
                        "HTTP_ERROR", response.code());
            }
            return response.body().string();
        }
    }

    /**
     * Make a DELETE request to AIM.
     */
    private String delete(String path) throws IOException {
        Request request = new Request.Builder()
                .url(aimUrl + path)
                .delete()
                .build();

        try (Response response = httpClient.newCall(request).execute()) {
            if (!response.isSuccessful()) {
                String errorBody = response.body() != null ? response.body().string() : "";
                throw new AIMException("Request failed: " + response.code() + " - " + errorBody,
                        "HTTP_ERROR", response.code());
            }
            return response.body() != null ? response.body().string() : "{\"success\": true}";
        }
    }

    // ========== Post-Quantum Cryptography (PQC) Methods ==========

    // Hybrid mode marks an agent as requiring both an Ed25519 and an ML-DSA
    // signature. No AIM SDK signs requests in that form, so registerPQCKey()
    // and setHybridMode() refuse to turn it on before sending anything.
    private static final String HYBRID_MODE_UNAVAILABLE =
            "Hybrid mode is not available from this SDK: it marks the agent as "
            + "requiring both an Ed25519 and an ML-DSA signature, and no AIM SDK "
            + "signs requests in that form yet. Register the key without it: "
            + "registerPQCKey(pqcPublicKey, algorithm, false).";

    /**
     * Register an ML-DSA public key for this agent.
     *
     * <p>Sends POST /api/v1/agents/{id}/pqc-key. The server stores the key and
     * its algorithm, and {@link #getPQCKeyInfo()} then returns them.
     *
     * @param pqcPublicKey Base64-encoded ML-DSA public key
     * @param algorithm The ML-DSA algorithm variant (e.g., Algorithm.ML_DSA_65)
     * @param enableHybridMode Must be false. True throws {@link ConfigurationException}
     *        before any request is sent, because no AIM SDK signs requests in the
     *        hybrid form.
     * @return Map containing registration result with pqcKeyAlgorithm and hybridModeEnabled
     * @throws ConfigurationException if enableHybridMode is true
     */
    public Map<String, Object> registerPQCKey(String pqcPublicKey, Algorithm algorithm, boolean enableHybridMode) {
        if (enableHybridMode) {
            throw new ConfigurationException(HYBRID_MODE_UNAVAILABLE);
        }
        if (agentId == null) {
            throw new AuthenticationException("Agent not registered. Call register() first.");
        }

        try {
            ObjectNode body = objectMapper.createObjectNode();
            body.put("publicKey", pqcPublicKey);
            body.put("algorithm", algorithm.getAlgorithmId());
            body.put("enableHybrid", enableHybridMode);

            String url = aimUrl + "/api/v1/agents/" + agentId + "/pqc-key";
            RequestBody requestBody = RequestBody.create(body.toString(), JSON);
            Request request = new Request.Builder()
                    .url(url)
                    .post(requestBody)
                    .header("Content-Type", "application/json")
                    .build();

            try (Response response = httpClient.newCall(request).execute()) {
                if (!response.isSuccessful()) {
                    String errorBody = response.body() != null ? response.body().string() : "";
                    throw new AIMException("Failed to register PQC key: " + response.code() + " - " + errorBody,
                            "PQC_REGISTER_FAILED", response.code());
                }
                String responseBody = response.body() != null ? response.body().string() : "{}";
                return objectMapper.readValue(responseBody, new TypeReference<Map<String, Object>>() {});
            }
        } catch (IOException e) {
            throw new AIMException("Failed to register PQC key: " + e.getMessage(), "NETWORK_ERROR", 0, e);
        }
    }

    /**
     * Register the ML-DSA public key of a HybridKeyPair for this agent.
     *
     * @param keyPair The hybrid key pair containing ML-DSA keys
     * @param enableHybridMode Must be false; true throws {@link ConfigurationException}
     *        before any request is sent
     * @return Map containing registration result
     * @throws ConfigurationException if enableHybridMode is true
     */
    public Map<String, Object> registerPQCKey(HybridKeyPair keyPair, boolean enableHybridMode) {
        return registerPQCKey(keyPair.getMldsaPublicKeyBase64(), keyPair.getMldsaVariant(), enableHybridMode);
    }

    /**
     * Rotate the PQC key for this agent.
     *
     * @param newPqcPublicKey Base64-encoded new ML-DSA public key
     * @param algorithm The ML-DSA algorithm variant
     * @return Map containing rotation result
     */
    public Map<String, Object> rotatePQCKey(String newPqcPublicKey, Algorithm algorithm) {
        if (agentId == null) {
            throw new AuthenticationException("Agent not registered. Call register() first.");
        }

        try {
            ObjectNode body = objectMapper.createObjectNode();
            body.put("newPublicKey", newPqcPublicKey);
            body.put("algorithm", algorithm.getAlgorithmId());

            String url = aimUrl + "/api/v1/agents/" + agentId + "/pqc-key";
            RequestBody requestBody = RequestBody.create(body.toString(), JSON);
            Request request = new Request.Builder()
                    .url(url)
                    .put(requestBody)
                    .header("Content-Type", "application/json")
                    .build();

            try (Response response = httpClient.newCall(request).execute()) {
                if (!response.isSuccessful()) {
                    String errorBody = response.body() != null ? response.body().string() : "";
                    throw new AIMException("Failed to rotate PQC key: " + response.code() + " - " + errorBody,
                            "PQC_ROTATE_FAILED", response.code());
                }
                String responseBody = response.body() != null ? response.body().string() : "{}";
                return objectMapper.readValue(responseBody, new TypeReference<Map<String, Object>>() {});
            }
        } catch (IOException e) {
            throw new AIMException("Failed to rotate PQC key: " + e.getMessage(), "NETWORK_ERROR", 0, e);
        }
    }

    /**
     * Turn this agent's hybrid mode off.
     *
     * <p>Sends POST /api/v1/agents/{id}/hybrid-mode, and the response's
     * hybridModeEnabled is false. {@code setHybridMode(true)} throws
     * {@link ConfigurationException} before any request is sent: hybrid mode
     * marks the agent as requiring both an Ed25519 and an ML-DSA signature, and
     * no AIM SDK signs requests in that form.
     *
     * @param enabled Must be false; true throws {@link ConfigurationException}
     * @return Map containing the updated hybrid mode status
     * @throws ConfigurationException if enabled is true
     */
    public Map<String, Object> setHybridMode(boolean enabled) {
        if (enabled) {
            throw new ConfigurationException(HYBRID_MODE_UNAVAILABLE);
        }
        if (agentId == null) {
            throw new AuthenticationException("Agent not registered. Call register() first.");
        }

        try {
            ObjectNode body = objectMapper.createObjectNode();
            body.put("enable", enabled);

            String url = aimUrl + "/api/v1/agents/" + agentId + "/hybrid-mode";
            RequestBody requestBody = RequestBody.create(body.toString(), JSON);
            Request request = new Request.Builder()
                    .url(url)
                    .post(requestBody)
                    .header("Content-Type", "application/json")
                    .build();

            try (Response response = httpClient.newCall(request).execute()) {
                if (!response.isSuccessful()) {
                    String errorBody = response.body() != null ? response.body().string() : "";
                    throw new AIMException("Failed to set hybrid mode: " + response.code() + " - " + errorBody,
                            "HYBRID_MODE_FAILED", response.code());
                }
                String responseBody = response.body() != null ? response.body().string() : "{}";
                return objectMapper.readValue(responseBody, new TypeReference<Map<String, Object>>() {});
            }
        } catch (IOException e) {
            throw new AIMException("Failed to set hybrid mode: " + e.getMessage(), "NETWORK_ERROR", 0, e);
        }
    }

    /**
     * Get PQC key information for this agent.
     *
     * @return Map containing algorithm, hybridModeEnabled, and registeredAt
     */
    public Map<String, Object> getPQCKeyInfo() {
        if (agentId == null) {
            throw new AuthenticationException("Agent not registered. Call register() first.");
        }

        try {
            String url = aimUrl + "/api/v1/agents/" + agentId + "/pqc-key";
            Request request = new Request.Builder()
                    .url(url)
                    .get()
                    .build();

            try (Response response = httpClient.newCall(request).execute()) {
                if (!response.isSuccessful()) {
                    String errorBody = response.body() != null ? response.body().string() : "";
                    throw new AIMException("Failed to get PQC key info: " + response.code() + " - " + errorBody,
                            "PQC_INFO_FAILED", response.code());
                }
                String responseBody = response.body() != null ? response.body().string() : "{}";
                return objectMapper.readValue(responseBody, new TypeReference<Map<String, Object>>() {});
            }
        } catch (IOException e) {
            throw new AIMException("Failed to get PQC key info: " + e.getMessage(), "NETWORK_ERROR", 0, e);
        }
    }

    /**
     * Get the signature algorithms the server supports, from GET /api/v1/crypto/algorithms.
     *
     * The server lists them in three groups; this returns the classical entries,
     * then the post-quantum entries, then the hybrid entries, in the order the
     * server listed each group. Every entry carries "algorithm" (for example
     * "ML-DSA-65") and "type" ("classical", "post-quantum" or "hybrid").
     *
     * @return List of algorithm info maps
     */
    public List<Map<String, Object>> getSupportedAlgorithms() {
        try {
            String url = aimUrl + "/api/v1/crypto/algorithms";
            Request request = new Request.Builder()
                    .url(url)
                    .get()
                    .build();

            try (Response response = httpClient.newCall(request).execute()) {
                if (!response.isSuccessful()) {
                    String errorBody = response.body() != null ? response.body().string() : "";
                    throw new AIMException("Failed to get supported algorithms: " + response.code() + " - " + errorBody,
                            "PQC_ALGORITHMS_FAILED", response.code());
                }
                String responseBody = response.body() != null ? response.body().string() : "{}";
                Map<String, Object> groups =
                        objectMapper.readValue(responseBody, new TypeReference<Map<String, Object>>() {});
                List<Map<String, Object>> algorithms = new ArrayList<>();
                for (String group : new String[]{"classical", "postQuantum", "hybrid"}) {
                    Object entries = groups.get(group);
                    if (entries instanceof List) {
                        for (Object entry : (List<Object>) entries) {
                            if (entry instanceof Map) {
                                algorithms.add((Map<String, Object>) entry);
                            }
                        }
                    }
                }
                return algorithms;
            }
        } catch (IOException e) {
            throw new AIMException("Failed to get supported algorithms: " + e.getMessage(), "NETWORK_ERROR", 0, e);
        }
    }

    /**
     * Generate a new hybrid key pair locally.
     * Does not register with the server - use registerPQCKey for that.
     *
     * @param variant The ML-DSA variant to use (defaults to ML-DSA-65)
     * @return A new HybridKeyPair
     */
    public static HybridKeyPair generateHybridKeyPair(Algorithm variant) {
        return PQCOperations.generateHybridKeyPair(variant);
    }

    /**
     * Generate a new hybrid key pair locally with default ML-DSA-65.
     *
     * @return A new HybridKeyPair using ML-DSA-65
     */
    public static HybridKeyPair generateHybridKeyPair() {
        return PQCOperations.generateHybridKeyPair(Algorithm.ED25519_ML_DSA_65);
    }

    /**
     * Sign a message using hybrid Ed25519+ML-DSA.
     *
     * @param keys The hybrid key pair to sign with
     * @param message The message bytes to sign
     * @return A HybridSignature containing both signatures
     */
    public static HybridSignature hybridSign(HybridKeyPair keys, byte[] message) {
        return PQCOperations.hybridSign(keys, message);
    }

    /**
     * Verify a hybrid signature.
     * BOTH Ed25519 and ML-DSA signatures must be valid.
     *
     * @param publicKey The hybrid public key
     * @param message The original message bytes
     * @param signature The hybrid signature to verify
     * @return true if BOTH signatures are valid
     */
    public static boolean hybridVerify(HybridPublicKey publicKey, byte[] message, HybridSignature signature) {
        return PQCOperations.hybridVerify(publicKey, message, signature);
    }

    /**
     * Create hybrid Ed25519+ML-DSA signature headers for a request.
     *
     * @param keys The hybrid key pair
     * @param method HTTP method (GET, POST, etc.)
     * @param path Request path
     * @param body Request body (optional)
     * @return Map of headers to add to the request
     * @deprecated AIM's request verification does not accept these headers. AIM
     *     verifies a signature over the method, path, timestamp and body joined
     *     by newlines; these headers sign {@code timestamp:METHOD:path:sha256(body)},
     *     so a request carrying them does not authenticate as the agent.
     */
    @Deprecated
    public static Map<String, String> createHybridRequestHeaders(
            HybridKeyPair keys, String method, String path, String body) {
        return PQCOperations.createHybridRequestHeaders(keys, method, path, body, null);
    }

    /**
     * Check if PQC support is available (BouncyCastle with ML-DSA).
     *
     * @return true if PQC operations are available
     */
    public static boolean isPQCAvailable() {
        return PQCOperations.isPQCAvailable();
    }

    @Override
    public void close() {
        httpClient.dispatcher().executorService().shutdown();
        httpClient.connectionPool().evictAll();
        authClient.dispatcher().executorService().shutdown();
        authClient.connectionPool().evictAll();
    }

    /**
     * Builder for creating AIMClient instances.
     * Provides a fluent API for configuring agent identity and authentication settings.
     */
    public static class Builder {
        private String agentId;
        private String agentName;
        private String aimUrl = "http://localhost:8080";
        private AgentType agentType = AgentType.CUSTOM;
        private List<String> capabilities = new ArrayList<>();
        private List<String> talksTo = new ArrayList<>();
        private Map<String, String> mcpCommands = new HashMap<>();
        private List<String> tags = new ArrayList<>();
        private String description;
        private Map<String, Object> metadata = new HashMap<>();
        private String clientId;
        private String clientSecret;
        private String organizationId;
        private String refreshToken;
        private String sdkTokenId;
        private Map<String, String> credentials;

        /**
         * Creates a new Builder with default settings.
         */
        public Builder() {}

        /**
         * Sets the agent ID.
         *
         * @param agentId the unique identifier for the agent
         * @return this builder for chaining
         */
        public Builder agentId(String agentId) {
            this.agentId = agentId;
            return this;
        }

        /**
         * Sets the agent name.
         *
         * @param agentName the human-readable name for the agent
         * @return this builder for chaining
         */
        public Builder agentName(String agentName) {
            this.agentName = agentName;
            return this;
        }

        /**
         * Sets the AIM server URL.
         *
         * @param aimUrl the base URL of the AIM server (default: http://localhost:8080)
         * @return this builder for chaining
         */
        public Builder aimUrl(String aimUrl) {
            this.aimUrl = aimUrl;
            return this;
        }

        /**
         * Sets the agent type.
         *
         * @param agentType the type of agent framework being used
         * @return this builder for chaining
         */
        public Builder agentType(AgentType agentType) {
            this.agentType = agentType;
            return this;
        }

        /**
         * Sets the list of agent capabilities.
         *
         * @param capabilities the list of capability strings the agent supports
         * @return this builder for chaining
         */
        public Builder capabilities(List<String> capabilities) {
            this.capabilities = capabilities;
            return this;
        }

        /**
         * Adds a single capability to the agent.
         *
         * @param capability the capability string to add
         * @return this builder for chaining
         */
        public Builder addCapability(String capability) {
            this.capabilities.add(capability);
            return this;
        }

        /**
         * Sets the list of MCP servers the agent communicates with.
         *
         * @param talksTo the list of MCP server names
         * @return this builder for chaining
         */
        public Builder talksTo(List<String> talksTo) {
            this.talksTo = talksTo;
            return this;
        }

        /**
         * Adds an MCP server that the agent communicates with.
         *
         * @param mcpServer the name of the MCP server
         * @return this builder for chaining
         */
        public Builder addTalksTo(String mcpServer) {
            this.talksTo.add(mcpServer);
            return this;
        }

        /**
         * Sets the MCP server commands mapping.
         *
         * @param mcpCommands map of MCP server names to their startup commands
         * @return this builder for chaining
         */
        public Builder mcpCommands(Map<String, String> mcpCommands) {
            this.mcpCommands = new HashMap<>(mcpCommands);
            return this;
        }

        /**
         * Adds an MCP server command mapping.
         *
         * @param serverName the name of the MCP server
         * @param command the startup command for the server
         * @return this builder for chaining
         */
        public Builder addMcpCommand(String serverName, String command) {
            this.mcpCommands.put(serverName, command);
            return this;
        }

        /**
         * Sets the list of tags for agent categorization. AIM applies them when it
         * creates the agent; reconnecting to an existing agent does not change its tags.
         *
         * @param tags the list of tag strings
         * @return this builder for chaining
         */
        public Builder tags(List<String> tags) {
            this.tags = tags;
            return this;
        }

        /**
         * Adds a single tag for agent categorization.
         *
         * @param tag the tag string to add
         * @return this builder for chaining
         */
        public Builder addTag(String tag) {
            this.tags.add(tag);
            return this;
        }

        /**
         * Sets the agent description.
         *
         * @param description a human-readable description of the agent
         * @return this builder for chaining
         */
        public Builder description(String description) {
            this.description = description;
            return this;
        }

        /**
         * Sets the agent metadata.
         *
         * @param metadata map of additional metadata key-value pairs
         * @return this builder for chaining
         */
        public Builder metadata(Map<String, Object> metadata) {
            this.metadata = metadata;
            return this;
        }

        /**
         * Adds a single metadata entry.
         *
         * @param key the metadata key
         * @param value the metadata value
         * @return this builder for chaining
         */
        public Builder addMetadata(String key, Object value) {
            this.metadata.put(key, value);
            return this;
        }

        /**
         * Sets an OAuth client ID. AIM does not sign in with a client ID and secret,
         * so a client built with them and no refresh token throws
         * {@link AuthenticationException} when it signs in, before sending anything.
         *
         * @param clientId the OAuth client ID
         * @return this builder for chaining
         * @deprecated sign in with {@link #refreshToken(String)}.
         */
        @Deprecated
        public Builder clientId(String clientId) {
            this.clientId = clientId;
            return this;
        }

        /**
         * Sets an OAuth client secret. AIM does not sign in with a client ID and secret,
         * so a client built with them and no refresh token throws
         * {@link AuthenticationException} when it signs in, before sending anything.
         *
         * @param clientSecret the OAuth client secret
         * @return this builder for chaining
         * @deprecated sign in with {@link #refreshToken(String)}.
         */
        @Deprecated
        public Builder clientSecret(String clientSecret) {
            this.clientSecret = clientSecret;
            return this;
        }

        /**
         * Sets the organization ID.
         *
         * @param organizationId the organization identifier
         * @return this builder for chaining
         */
        public Builder organizationId(String organizationId) {
            this.organizationId = organizationId;
            return this;
        }

        /**
         * Sets the OAuth refresh token for token renewal.
         *
         * @param refreshToken the OAuth refresh token
         * @return this builder for chaining
         */
        public Builder refreshToken(String refreshToken) {
            this.refreshToken = refreshToken;
            return this;
        }

        /**
         * Sets the SDK token ID.
         *
         * @param sdkTokenId the SDK token identifier
         * @return this builder for chaining
         */
        public Builder sdkTokenId(String sdkTokenId) {
            this.sdkTokenId = sdkTokenId;
            return this;
        }

        /**
         * Sets the SDK credentials the client was created from. With them, the client saves
         * a rotated refresh token to {@code ~/.aim/sdk_credentials.json}, and refreshes under
         * that file's cross-process lock, starting from what the file holds.
         *
         * @param credentials map of credential key-value pairs
         * @return this builder for chaining
         */
        public Builder credentials(Map<String, String> credentials) {
            this.credentials = new HashMap<>(credentials);
            return this;
        }

        /**
         * Builds the AIMClient instance with the configured settings.
         *
         * @return a new AIMClient instance
         */
        public AIMClient build() {
            return new AIMClient(this);
        }
    }
}
