package org.opena2a.aim.client;

import com.fasterxml.jackson.databind.ObjectMapper;
import okhttp3.mockwebserver.Dispatcher;
import okhttp3.mockwebserver.MockResponse;
import okhttp3.mockwebserver.MockWebServer;
import okhttp3.mockwebserver.RecordedRequest;
import org.bouncycastle.crypto.params.Ed25519PublicKeyParameters;
import org.bouncycastle.crypto.signers.Ed25519Signer;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.DisplayName;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.MethodSource;
import org.opena2a.aim.exceptions.AIMException;
import org.opena2a.aim.integrations.mcp.MCPIntegration;
import org.opena2a.aim.isolation.FilesystemIsolation;
import org.opena2a.aim.isolation.NetworkIsolation;
import org.opena2a.aim.isolation.ProcessIsolation;
import org.opena2a.aim.isolation.SandboxType;

import java.io.IOException;
import java.lang.reflect.Method;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Base64;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;
import java.util.stream.Stream;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * The five calls by which an agent reports on itself. The server takes them
 * from the agent only, so each is signed with the key registration made, a
 * client without that key sends nothing, and a refusal reaches the caller with
 * the server's sentence and status.
 */
class AIMClientAgentReportsTest {

    private static final String AGENT_ID = "6f1c2e8a-3b4d-4c5e-9f60-718293a4b5c6";
    private static final String AGENT_PATH = "/api/v1/sdk-api/agents/" + AGENT_ID;
    private static final String AGENT_NAME = "reporting-agent";
    private static final String SERVER_ID = "7c9e6679-7425-40de-944b-e07fc1f90ae7";
    private static final String REFUSAL = "This route takes an agent's own report; the stand-in refuses it";

    @FunctionalInterface
    interface Report {
        Map<String, Object> send(AIMClient client);
    }

    record Call(String name, String path, Report report) {
        @Override
        public String toString() {
            return name;
        }
    }

    static Stream<Call> calls() {
        return Stream.of(
                new Call("recordToolUsage", AGENT_PATH + "/mcp-connections",
                        c -> MCPIntegration.recordToolUsage(c, SERVER_ID, "read_file",
                                "http://localhost:3000", "filesystem-mcp")),
                new Call("useMcpTool", AGENT_PATH + "/mcp-usage-report",
                        c -> c.useMcpTool(SERVER_ID, "read_file", "http://localhost:3000", "filesystem-mcp")),
                new Call("attestIsolation", AGENT_PATH + "/isolation-attestation",
                        c -> c.attestIsolation(SandboxType.values()[0], NetworkIsolation.values()[0],
                                FilesystemIsolation.values()[0], ProcessIsolation.values()[0])),
                new Call("reportSdkIntegration", AGENT_PATH + "/detection/report",
                        c -> c.reportSdkIntegration(null, "java", List.of("signing"))),
                new Call("reportDetections", AGENT_PATH + "/detection/report",
                        c -> c.reportDetections(List.of(new HashMap<>(Map.of(
                                "mcpServer", "dateisystem-prüfung", "detectionMethod", "manual", "confidence", 90.0)))))
        );
    }

    private final ObjectMapper objectMapper = new ObjectMapper();
    private MockWebServer server;
    private volatile int reportStatus = 200;
    private volatile String reportAnswer = "{\"success\":true}";

    @BeforeEach
    void setUp() throws IOException {
        server = new MockWebServer();
        server.setDispatcher(new Dispatcher() {
            @Override
            public MockResponse dispatch(RecordedRequest request) {
                String path = request.getPath();
                if ("/api/v1/auth/refresh".equals(path)) {
                    return json(200, "{\"accessToken\":\"test-access-token\"}");
                }
                if ("GET".equals(request.getMethod())) {
                    return json(200, "{\"id\":\"" + AGENT_ID + "\",\"name\":\"" + AGENT_NAME + "\"}");
                }
                if (path.startsWith(AGENT_PATH + "/")) {
                    return json(reportStatus, reportAnswer);
                }
                return json(200, "{}");
            }
        });
        server.start();
    }

    @AfterEach
    void tearDown() throws IOException {
        server.shutdown();
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("calls")
    @DisplayName("a registered client signs the report over the method, path, time and body it sends")
    void signsTheReport(Call call) throws Exception {
        try (AIMClient client = builtClient()) {
            String registeredKey = register(client);

            Map<String, Object> result = call.report().send(client);

            assertEquals(Map.of("success", true), result);
            List<RecordedRequest> requests = sent();
            assertEquals(1, requests.size(), "requests: " + requests);
            RecordedRequest request = requests.get(0);
            assertEquals("POST", request.getMethod());
            assertEquals(call.path(), request.getPath());
            assertEquals(AGENT_ID, request.getHeader("X-Agent-ID"));
            assertEquals(registeredKey, request.getHeader("X-Public-Key"));
            String timestamp = request.getHeader("X-Timestamp");
            assertNotNull(timestamp, "X-Timestamp header");
            String signature = request.getHeader("X-Signature");
            assertNotNull(signature, "X-Signature header");
            String body = request.getBody().readUtf8();
            assertTrue(objectMapper.readTree(body).size() > 0, "the report has no body: " + body);

            byte[] message = ("POST\n" + request.getPath() + "\n" + timestamp + "\n" + body)
                    .getBytes(StandardCharsets.UTF_8);
            Ed25519Signer verifier = new Ed25519Signer();
            verifier.init(false, new Ed25519PublicKeyParameters(Base64.getDecoder().decode(registeredKey), 0));
            verifier.update(message, 0, message.length);
            assertTrue(verifier.verifySignature(Base64.getDecoder().decode(signature)),
                    "the signature does not verify over what was sent");
        }
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("calls")
    @DisplayName("a client made with the Builder alone sends nothing and says why")
    void sendsNothingWithoutAKey(Call call) {
        try (AIMClient client = builtClient()) {
            String message = failureOf(call, client);

            assertTrue(message.contains("must be signed by the agent"), message);
            assertTrue(message.contains("must be made with ") && message.contains("secure(...)"), message);
            assertEquals(0, server.getRequestCount());
        }
    }

    @ParameterizedTest(name = "{0}")
    @MethodSource("calls")
    @DisplayName("a 403 is reported with the server's sentence and the status code")
    void reportsARefusal(Call call) throws Exception {
        try (AIMClient client = builtClient()) {
            register(client);
            reportStatus = 403;
            reportAnswer = "{\"error\":\"" + REFUSAL + "\"}";

            String message = failureOf(call, client);

            assertTrue(message.contains(REFUSAL), message);
            assertTrue(message.contains("403"), message);
            if (!"useMcpTool".equals(call.name())) {
                AIMException thrown = assertThrows(AIMException.class, () -> call.report().send(client));
                assertEquals(403, thrown.getStatusCode());
            }
        }
    }

    @Test
    @DisplayName("an empty list of detections is no report: nothing is sent and no key is needed")
    void noDetectionsIsNoReport() {
        try (AIMClient client = builtClient()) {
            assertEquals(Map.of("detectionsProcessed", 0), client.reportDetections(List.of()));
            assertEquals(0, server.getRequestCount());
        }
    }

    /** What the caller is told: useMcpTool returns the message, the other calls throw it. */
    private static String failureOf(Call call, AIMClient client) {
        if ("useMcpTool".equals(call.name())) {
            Map<String, Object> result = call.report().send(client);
            assertEquals(Boolean.FALSE, result.get("success"), "answer: " + result);
            return String.valueOf(result.get("error"));
        }
        return assertThrows(AIMException.class, () -> call.report().send(client)).getMessage();
    }

    private AIMClient builtClient() {
        String url = server.url("/").toString();
        return new AIMClient.Builder()
                .agentName(AGENT_NAME)
                .aimUrl(url.substring(0, url.length() - 1))
                .agentId(AGENT_ID)
                .refreshToken("test-refresh-token")
                .build();
    }

    /** Registers the client as secure(...) does, and returns the public key it gave the server. */
    private String register(AIMClient client) throws Exception {
        Method registerAgent = AIMClient.class.getDeclaredMethod("registerAgent");
        registerAgent.setAccessible(true);
        registerAgent.invoke(client);
        for (RecordedRequest request : sent()) {
            if (("/api/v1/agents/" + AGENT_ID + "/keys").equals(request.getPath())) {
                return objectMapper.readTree(request.getBody().readUtf8()).path("publicKey").asText();
            }
        }
        throw new AssertionError("registration gave the server no public key");
    }

    /** The requests the server received since the last call of this method. */
    private List<RecordedRequest> sent() throws InterruptedException {
        List<RecordedRequest> requests = new ArrayList<>();
        for (RecordedRequest request; (request = server.takeRequest(100, TimeUnit.MILLISECONDS)) != null; ) {
            requests.add(request);
        }
        return requests;
    }

    private static MockResponse json(int status, String body) {
        return new MockResponse()
                .setResponseCode(status)
                .setHeader("Content-Type", "application/json")
                .setBody(body);
    }
}
