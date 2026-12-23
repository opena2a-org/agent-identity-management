package org.opena2a.aim.a2a;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import okhttp3.mockwebserver.MockResponse;
import okhttp3.mockwebserver.MockWebServer;
import okhttp3.mockwebserver.RecordedRequest;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.DisplayName;
import org.junit.jupiter.api.Test;
import org.opena2a.aim.client.AIMClient;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.util.Iterator;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.TimeUnit;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

import static org.junit.jupiter.api.Assertions.*;
import static org.mockito.Mockito.*;

/**
 * {@code A2AClient.verifyRequest} sends the request the server reads.
 *
 * <p>{@code POST /api/v1/a2a/verify} binds {@code VerifyA2ARequestRequest} ({@code agentId},
 * {@code timestamp}, {@code nonce}, {@code signature} and {@code requestHash}), read here from the
 * backend source. The client sent {@code signature}, {@code publicKey}, {@code timestamp},
 * {@code nonce}, {@code method}, {@code path} and {@code body}, so the server looked up the zero
 * agent and answered 401 "agent not found" to every request. The request is pinned in
 * {@code sdk/typescript/tests/fixtures/sdk_requests/a2a_verify_request.json}, which the backend's
 * handler test POSTs to that route and the TypeScript SDK's tests hold its client to.</p>
 */
@DisplayName("verifyRequest sends the request the server reads")
class A2AVerifyRequestWireTest {

    private static final String SERVICE = "apps/backend/internal/application/a2a_service.go";
    private static final String FIXTURE = "sdk/typescript/tests/fixtures/sdk_requests/a2a_verify_request.json";
    private static final Pattern REQUEST_STRUCT =
            Pattern.compile("type VerifyA2ARequestRequest struct \\{(.*?)\\n\\}", Pattern.DOTALL);
    private static final Pattern JSON_NAME = Pattern.compile("`json:\"(\\w+)[,\"]");

    private final ObjectMapper objectMapper = new ObjectMapper();

    private MockWebServer server;
    private JsonNode fixture;
    private A2AClient client;

    @BeforeEach
    void setUp() throws IOException {
        fixture = objectMapper.readTree(read(FIXTURE));
        server = new MockWebServer();
        server.start();
        AIMClient aim = mock(AIMClient.class);
        String url = server.url("/").toString();
        when(aim.getAimUrl()).thenReturn(url.substring(0, url.length() - 1));
        when(aim.getAccessToken()).thenReturn("test-token");
        client = new A2AClient(aim, 10);
    }

    @AfterEach
    void tearDown() throws IOException {
        server.shutdown();
    }

    @Test
    @DisplayName("the server binds exactly the members the pinned request carries")
    void theServerBindsTheMembersThePinnedRequestCarries() throws Exception {
        Matcher declared = REQUEST_STRUCT.matcher(read(SERVICE));
        assertTrue(declared.find(), "VerifyA2ARequestRequest is not declared in " + SERVICE);
        Set<String> members = new TreeSet<>();
        Matcher name = JSON_NAME.matcher(declared.group(1));
        while (name.find()) {
            members.add(name.group(1));
        }
        Set<String> pinned = new TreeSet<>();
        for (Iterator<String> it = fixture.get("body").fieldNames(); it.hasNext(); ) {
            pinned.add(it.next());
        }
        assertEquals(members, pinned);
    }

    @Test
    @DisplayName("the request is sent as the pinned request, and the verified agent is read")
    void theRequestIsSentAsThePinnedRequest() throws Exception {
        server.enqueue(new MockResponse()
                .setResponseCode(200)
                .setHeader("Content-Type", "application/json")
                .setBody("{\"valid\":true,\"agentName\":\"billing-agent\",\"trustScore\":0.8}"));

        Map<String, Object> result = verifyPinned();

        RecordedRequest request = server.takeRequest(5, TimeUnit.SECONDS);
        assertNotNull(request, "no request reached the stand-in server");
        assertEquals(fixture.get("method").asText(), request.getMethod());
        assertEquals(fixture.get("path").asText(), request.getRequestUrl().encodedPath());
        assertEquals(fixture.get("body"), objectMapper.readTree(request.getBody().readUtf8()));
        assertEquals(true, result.get("valid"));
        assertEquals("billing-agent", result.get("agentName"));
    }

    @Test
    @DisplayName("a request the server refuses fails the call")
    void aRefusalFailsTheCall() {
        server.enqueue(new MockResponse()
                .setResponseCode(401)
                .setBody("{\"error\":\"signature verification failed\",\"valid\":false}"));

        A2AException e = assertThrows(A2AException.class, this::verifyPinned);
        assertTrue(e.getMessage().contains("signature verification failed"), e.getMessage());
    }

    private Map<String, Object> verifyPinned() throws A2AException {
        JsonNode body = fixture.get("body");
        return client.verifyRequest(
                body.get("agentId").asText(),
                body.get("timestamp").asLong(),
                body.get("nonce").asText(),
                body.get("signature").asText(),
                body.get("requestHash").asText());
    }

    private static String read(String relative) throws IOException {
        Path start = Paths.get("").toAbsolutePath();
        for (Path dir = start; dir != null; dir = dir.getParent()) {
            Path candidate = dir.resolve(relative);
            if (Files.isRegularFile(candidate)) {
                return new String(Files.readAllBytes(candidate), StandardCharsets.UTF_8);
            }
        }
        return fail(relative + " was not found above " + start
                + ". This test reads the backend source and has to run inside the repository.");
    }
}
