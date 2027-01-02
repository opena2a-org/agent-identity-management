package org.opena2a.aim.annotations;

import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import okhttp3.mockwebserver.Dispatcher;
import okhttp3.mockwebserver.MockResponse;
import okhttp3.mockwebserver.MockWebServer;
import okhttp3.mockwebserver.RecordedRequest;
import okhttp3.mockwebserver.SocketPolicy;
import org.aspectj.lang.ProceedingJoinPoint;
import org.aspectj.lang.reflect.MethodSignature;
import org.bouncycastle.crypto.params.Ed25519PrivateKeyParameters;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.DisplayName;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.opena2a.aim.client.AIMClient;
import org.opena2a.aim.client.RiskLevel;
import org.opena2a.aim.exceptions.ActionDeniedException;
import org.opena2a.aim.exceptions.ConfigurationException;
import org.opena2a.aim.exceptions.JITAccessTimeoutException;
import org.opena2a.aim.exceptions.VerificationException;

import java.io.IOException;
import java.lang.reflect.Field;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.Proxy;
import java.time.Instant;
import java.util.ArrayList;
import java.util.Iterator;
import java.util.List;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * {@code @SecureAction(jitAccess = true)} through {@link SecureActionAspect}:
 * the verification carries the flag, the method runs only after an approval,
 * and every other end of the approval (a denial, a timeout, an answer that
 * cannot be read, no answer, no client) leaves the method not run.
 *
 * <p>There is no backend. The stand-in server chooses the status of a new
 * verification as {@code CreateVerification} in the backend's
 * {@code verification_handler.go} does: {@code approved} for a call the agent
 * is granted, {@code pending} for a call it is not granted that carries
 * {@code "jit_access": true} in an organization in strict mode, and
 * {@code denied} for any other. A grant here is one a person gave: the
 * handler also holds a flagged call in strict mode whose grant no person
 * gave, which no test of this class sets up. It answers with the handler's
 * status lines too: 201 for a new verification that is approved or pending,
 * 403 for one that is denied, with the verification in the body of each, and
 * 200 for a read of the verification, which answers the decision a test
 * sets. Every other request is answered 404.</p>
 *
 * <p>This build does not weave the aspect into classes, so each test calls
 * the aspect's advice with a join point for an annotated method of
 * {@link Actions}; proceeding from that join point invokes the method.</p>
 */
@Timeout(value = 90, unit = TimeUnit.SECONDS)
class SecureActionJitTest {

    private static final String AGENT_ID = "6f1c2e8a-3b4d-4c5e-9f60-718293a4b5c6";
    private static final String VERIFICATION_ID = "0b6d2f3e-4a5b-4c6d-8e7f-9a0b1c2d3e4f";
    private static final String VERIFICATIONS_PATH = "/api/v1/sdk-api/verifications";
    private static final String VERIFICATION_PATH = VERIFICATIONS_PATH + "/" + VERIFICATION_ID;
    private static final String CREATE = "POST " + VERIFICATIONS_PATH;
    private static final String READ = "GET " + VERIFICATION_PATH;

    /** The annotated methods under test. Each counts its own runs. */
    public static class Actions {
        final AtomicInteger runs = new AtomicInteger();

        @SecureAction(capability = "db:delete", resource = "users_table",
                riskLevel = RiskLevel.CRITICAL, jitAccess = true, jitTimeout = 30)
        public String deleteUser() {
            runs.incrementAndGet();
            return "deleted";
        }

        @SecureAction(capability = "db:delete", resource = "users_table",
                riskLevel = RiskLevel.CRITICAL, jitAccess = true, jitTimeout = 1)
        public String deleteUserWithinOneSecond() {
            runs.incrementAndGet();
            return "deleted";
        }

        @SecureAction(capability = "db:delete", resource = "users_table",
                riskLevel = RiskLevel.CRITICAL, jitAccess = true, jitTimeout = 3)
        public String deleteUserWithinThreeSeconds() {
            runs.incrementAndGet();
            return "deleted";
        }

        /** No jitTimeout: the annotation's own default applies. */
        @SecureAction(capability = "data:export", resource = "customer_pii", jitAccess = true)
        public String exportCustomers() {
            runs.incrementAndGet();
            return "exported";
        }

        @SecureAction(capability = "db:read", resource = "users_table", riskLevel = RiskLevel.LOW)
        public String readUser() {
            runs.incrementAndGet();
            return "read";
        }
    }

    /** One request as the stand-in server received it. */
    private record Received(String line, String body) {
    }

    private final ObjectMapper objectMapper = new ObjectMapper();
    private final List<Received> received = new CopyOnWriteArrayList<>();
    /** The status code of each answer the stand-in server gave, in order. */
    private final List<Integer> answered = new CopyOnWriteArrayList<>();
    /** When each read of the decision arrived, by System.nanoTime(). */
    private final List<Long> readAt = new CopyOnWriteArrayList<>();
    private final Actions actions = new Actions();

    /** Whether the agent is granted the capability it asks for. */
    private volatile boolean granted;
    /** Whether the organization enforces (strict mode) or only records (monitoring mode). */
    private volatile boolean strictMode = true;
    /** What a read of the pending verification answers. */
    private volatile String decision = "pending";
    /** Set to answer the create with this instead of the server's choice. */
    private volatile MockResponse createOverride;
    /** Set to answer the read with this instead of the decision. */
    private volatile MockResponse readOverride;

    private MockWebServer server;
    private AIMClient client;
    private AIMClient clientBefore;

    @BeforeEach
    void setUp() throws Exception {
        server = new MockWebServer();
        server.setDispatcher(new Dispatcher() {
            @Override
            public MockResponse dispatch(RecordedRequest request) {
                String line = request.getMethod() + " " + request.getRequestUrl().encodedPath();
                String body = request.getBody().readUtf8();
                received.add(new Received(line, body));
                MockResponse answer;
                if (line.equals(CREATE)) {
                    answer = createOverride != null ? createOverride : created(body);
                } else if (line.equals(READ)) {
                    readAt.add(System.nanoTime());
                    answer = readOverride != null ? readOverride : verification(decision);
                } else {
                    answer = json(404, "{\"error\":\"Cannot " + line + "\"}");
                }
                // "HTTP/1.1 403 Client Error": the code is the second word.
                answered.add(Integer.valueOf(answer.getStatus().split(" ")[1]));
                return answer;
            }
        });
        server.start();

        client = registeredClient();
        clientBefore = SecureActionAspect.getClient();
        SecureActionAspect.setClient(client);
    }

    @AfterEach
    void tearDown() throws IOException {
        SecureActionAspect.setClient(clientBefore);
        client.close();
        server.shutdown();
    }

    // ------------------------------------------------------------------------
    // (a) jitAccess = true: the flag is sent, and an approval runs the method once
    // ------------------------------------------------------------------------

    @Test
    @DisplayName("jitAccess = true sends jit_access true and runs the method once after the approval")
    void jitAccessSendsTheFlagAndRunsOnceAfterApproval() throws Throwable {
        decision = "approved";

        Object returned = invoke("deleteUser");

        JsonNode context = createBody().get("context");
        assertTrue(context.path("jit_access").isBoolean() && context.path("jit_access").asBoolean(),
                "the verification's context holds no jit_access true: " + context);
        assertEquals("critical", context.path("risk_level").asText(), "context: " + context);
        assertEquals(List.of(CREATE, READ), lines(), "the method did not wait for the decision");
        assertEquals("deleted", returned);
        assertEquals(1, actions.runs.get(), "the method ran " + actions.runs.get() + " times");
    }

    @Test
    @DisplayName("a call the agent is granted is approved at once: nobody is asked and the method runs once")
    void aGrantedCallIsApprovedAtOnceAndNobodyIsAsked() throws Throwable {
        granted = true;

        Object returned = invoke("deleteUser");

        JsonNode context = createBody().get("context");
        assertTrue(context.path("jit_access").isBoolean() && context.path("jit_access").asBoolean(),
                "the verification's context holds no jit_access true: " + context);
        assertEquals(List.of(CREATE), lines(), "the method waited for a decision nobody was asked for");
        assertEquals("deleted", returned);
        assertEquals(1, actions.runs.get(), "the method ran " + actions.runs.get() + " times");
    }

    // ------------------------------------------------------------------------
    // (b) the approval stays pending past jitTimeout
    // ------------------------------------------------------------------------

    @Test
    @DisplayName("an approval still pending after jitTimeout is a JITAccessTimeoutException and the method is not run")
    void pendingPastJitTimeoutIsATimeoutAndTheMethodIsNotRun() {
        decision = "pending";

        JITAccessTimeoutException timeout = assertThrows(JITAccessTimeoutException.class,
                () -> invoke("deleteUserWithinOneSecond"));

        assertEquals(VERIFICATION_ID, timeout.getVerificationId());
        assertEquals(1, timeout.getTimeoutSeconds());
        assertInstanceOf(VerificationException.class, timeout);
        assertTrue(lines().contains(READ), "the decision was never read: " + lines());
        assertEquals(0, actions.runs.get(), "the method ran without an approval");
    }

    @Test
    @DisplayName("jitTimeout is 60 seconds unless the annotation sets it")
    void jitTimeoutIsSixtySecondsUnlessTheAnnotationSetsIt() throws Exception {
        SecureAction unset = Actions.class.getMethod("exportCustomers").getAnnotation(SecureAction.class);
        SecureAction set = Actions.class.getMethod("deleteUser").getAnnotation(SecureAction.class);

        assertTrue(unset.jitAccess());
        assertEquals(60, unset.jitTimeout(), "the timeout of a method that sets none");
        assertEquals(60, SecureAction.class.getMethod("jitTimeout").getDefaultValue());
        assertEquals(30, set.jitTimeout(), "the timeout of a method that sets one");
    }

    @Test
    @DisplayName("the timeout is checked between reads of the decision, 2 to 10 seconds apart, so it can come that much later")
    void theTimeoutIsCheckedBetweenReadsOfTheDecision() {
        decision = "pending";

        long calledAt = System.nanoTime();
        JITAccessTimeoutException timeout = assertThrows(JITAccessTimeoutException.class,
                () -> invoke("deleteUserWithinThreeSeconds"));
        long waitedMs = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - calledAt);

        assertEquals(3, timeout.getTimeoutSeconds());
        // A read as the wait begins and one two seconds later; the third would
        // come three seconds after that, past the timeout, and is not sent.
        assertEquals(2, readAt.size(), "reads of the decision: " + lines());
        long apartMs = TimeUnit.NANOSECONDS.toMillis(readAt.get(1) - readAt.get(0));
        // 50 ms of grace below the two seconds: the reads are timed where they arrive.
        assertTrue(apartMs >= 1_950 && apartMs <= 10_000, "the reads were " + apartMs + " ms apart");
        // The timeout is three seconds; the exception comes when the pause after
        // the second read is over, and no more than one pause of 10 seconds late.
        assertTrue(waitedMs >= 3_000 && waitedMs <= 13_000, "the exception came after " + waitedMs + " ms");
        assertEquals(0, actions.runs.get(), "the method ran without an approval");
    }

    // ------------------------------------------------------------------------
    // (c) denied
    // ------------------------------------------------------------------------

    @Test
    @DisplayName("an administrator's denial is an ActionDeniedException and the method is not run")
    void deniedByAnAdministratorIsADenialAndTheMethodIsNotRun() {
        decision = "denied";

        ActionDeniedException denied = assertThrows(ActionDeniedException.class, () -> invoke("deleteUser"));

        assertTrue(denied.getMessage().contains("Outside the change window"), denied.getMessage());
        assertEquals("db:delete", denied.getCapability());
        assertEquals("users_table", denied.getResource());
        assertEquals(List.of(CREATE, READ), lines());
        assertEquals(0, actions.runs.get(), "the method ran after a denial");
    }

    @Test
    @DisplayName("a denial at the first answer is an ActionDeniedException and the method is not run")
    void deniedAtTheFirstAnswerIsADenialAndTheMethodIsNotRun() {
        // In monitoring mode nothing waits for an administrator: the server
        // denies a call the agent is not granted, with the flag or without it.
        // It answers that denial 403, with the verification in the body.
        strictMode = false;

        ActionDeniedException denied = assertThrows(ActionDeniedException.class, () -> invoke("deleteUser"));

        assertEquals(List.of(403), answered, "the status line of the denial");
        assertTrue(denied.getMessage().contains("Agent does not have capability"), denied.getMessage());
        assertEquals("users_table", denied.getResource());
        assertEquals(List.of(CREATE), lines());
        assertEquals(0, actions.runs.get(), "the method ran after a denial");
    }

    @Test
    @DisplayName("a request that expired undecided is an ActionDeniedException and the method is not run")
    void expiredUndecidedIsADenialAndTheMethodIsNotRun() {
        decision = "expired";

        ActionDeniedException expired = assertThrows(ActionDeniedException.class, () -> invoke("deleteUser"));

        assertTrue(expired.getMessage().contains("expired"), expired.getMessage());
        assertEquals(0, actions.runs.get(), "the method ran after its request expired");
    }

    // ------------------------------------------------------------------------
    // (d) jitAccess = false: the request holds no jit_access
    // ------------------------------------------------------------------------

    @Test
    @DisplayName("jitAccess = false sends no jit_access and no member the request did not have before")
    void withoutJitAccessTheRequestHoldsNoFlag() throws Throwable {
        granted = true;

        Object returned = invoke("readUser");

        JsonNode body = createBody();
        assertFalse(body.get("context").has("jit_access"), "context: " + body.get("context"));
        assertEquals(0, body.get("context").size(), "context: " + body.get("context"));
        assertEquals(Set.of("agentId", "capability", "resource", "context", "timestamp", "signature", "publicKey"),
                members(body));
        assertEquals("db:read", body.get("capability").asText());
        assertEquals("users_table", body.get("resource").asText());
        assertEquals(List.of(CREATE), lines());
        assertEquals("read", returned);
        assertEquals(1, actions.runs.get());
    }

    @Test
    @DisplayName("jitAccess = false: a denial at the first answer is the VerificationException it was, and the method is not run")
    void withoutJitAccessADenialAtTheFirstAnswerIsTheVerificationExceptionItWas() {
        // The agent is not granted the call and sends no flag: the server
        // denies it, 403, with the verification in the body.
        VerificationException refused = assertThrows(VerificationException.class, () -> invoke("readUser"));

        assertEquals(VerificationException.class, refused.getClass(), "the class a caller catches");
        assertEquals(List.of(403), answered, "the status line of the denial");
        assertTrue(refused.getMessage().startsWith("Verification failed: 403 - {"), refused.getMessage());
        assertTrue(refused.getMessage().contains("Agent does not have capability"), refused.getMessage());
        assertEquals(List.of(CREATE), lines());
        assertEquals(0, actions.runs.get(), "the method ran after a denial");
    }

    // ------------------------------------------------------------------------
    // (e) jitAccess = true with no client
    // ------------------------------------------------------------------------

    @Test
    @DisplayName("jitAccess = true with no client is a ConfigurationException and the method is not run")
    void jitAccessWithoutAClientIsRefused() {
        SecureActionAspect.setClient(null);

        ConfigurationException refused = assertThrows(ConfigurationException.class, () -> invoke("deleteUser"));

        assertTrue(refused.getMessage().contains("setClient"), refused.getMessage());
        assertEquals(List.of(), lines());
        assertEquals(0, actions.runs.get(), "the method ran with nobody asked for approval");
    }

    // ------------------------------------------------------------------------
    // Unknown is not a pass
    // ------------------------------------------------------------------------

    @Test
    @DisplayName("a refusal at the first answer that is not a denial of the verification is a VerificationException and the method is not run")
    void aRefusalThatIsNotADenialIsAVerificationExceptionAndTheMethodIsNotRun() {
        List<MockResponse> refusals = List.of(
                // The handler's own refusals of a request it does not decide:
                // a signature it does not accept, and an agent that may not ask.
                json(401, "{\"error\":\"Signature verification failed\"}"),
                json(403, "{\"error\":\"Agent status is suspended, cannot perform actions\"}"),
                // A 403 that is not the handler's: it names no verification.
                json(403, "{\"status\":\"denied\",\"message\":\"Request blocked\"}"),
                new MockResponse().setResponseCode(403)
                        .setHeader("Content-Type", "text/html").setBody("<html>Forbidden</html>"));

        for (MockResponse refusal : refusals) {
            createOverride = refusal;

            VerificationException refused = assertThrows(VerificationException.class, () -> invoke("deleteUser"),
                    refusal.getStatus() + " " + refusal.getBody().clone().readUtf8());

            assertEquals(VerificationException.class, refused.getClass(), refused.getMessage());
            assertNull(refused.getCause(), "a refusal that is no denial was handed over as one: " + refused);
        }

        assertEquals(List.of(401, 403, 403, 403), answered);
        assertEquals(List.of(CREATE, CREATE, CREATE, CREATE), lines(), "a decision was read after a refusal");
        assertEquals(0, actions.runs.get(), "the method ran after a refusal");
    }

    @Test
    @DisplayName("no answer to the verification leaves the method not run")
    void aNetworkErrorLeavesTheMethodNotRun() {
        // The connection is closed after the request is read, with no answer.
        createOverride = new MockResponse().setSocketPolicy(SocketPolicy.DISCONNECT_AFTER_REQUEST);

        VerificationException failed = assertThrows(VerificationException.class, () -> invoke("deleteUser"));

        assertInstanceOf(IOException.class, failed.getCause(), "not a network error: " + failed);
        assertEquals(0, actions.runs.get(), "the method ran without an answer");
    }

    @Test
    @DisplayName("an answer to the verification that cannot be read leaves the method not run")
    void anUnreadableAnswerLeavesTheMethodNotRun() {
        createOverride = new MockResponse().setResponseCode(200)
                .setHeader("Content-Type", "text/html").setBody("<html>gateway</html>");

        assertThrows(VerificationException.class, () -> invoke("deleteUser"));

        assertEquals(0, actions.runs.get(), "the method ran on an answer that cannot be read");
    }

    @Test
    @DisplayName("an answer with no known status leaves the method not run")
    void anAnswerWithoutAKnownStatusLeavesTheMethodNotRun() {
        createOverride = json(201, "{\"id\":\"" + VERIFICATION_ID + "\"}");

        assertThrows(ActionDeniedException.class, () -> invoke("deleteUser"));

        assertEquals(0, actions.runs.get(), "the method ran on an answer with no status");
    }

    @Test
    @DisplayName("a server error on the verification leaves the method not run")
    void aServerErrorLeavesTheMethodNotRun() {
        createOverride = serverError();

        assertThrows(VerificationException.class, () -> invoke("deleteUser"));

        assertEquals(0, actions.runs.get(), "the method ran after a server error");
    }

    @Test
    @DisplayName("a decision that cannot be read until jitTimeout is a JITAccessTimeoutException and the method is not run")
    void anUnreadableDecisionLeavesTheMethodNotRun() {
        readOverride = serverError();

        assertThrows(JITAccessTimeoutException.class, () -> invoke("deleteUserWithinOneSecond"));

        assertTrue(lines().contains(READ), "the decision was never read: " + lines());
        assertEquals(0, actions.runs.get(), "the method ran on a decision that cannot be read");
    }

    // ------------------------------------------------------------------------
    // The stand-in server
    // ------------------------------------------------------------------------

    /**
     * The answer to a new verification, with the status and the status line
     * the backend's handler chooses ({@code decideAndRecord} in
     * {@code verification_handler.go}): 201, and 403 for a denial
     * ({@code if status == "denied" { statusCode = fiber.StatusForbidden }}).
     * The body is the handler's {@code VerificationResponse} in both.
     */
    private MockResponse created(String requestBody) {
        boolean jitRequest;
        String capability;
        try {
            JsonNode request = objectMapper.readTree(requestBody);
            // Only the JSON boolean true sets the flag, as in the handler.
            JsonNode flag = request.path("context").path("jit_access");
            jitRequest = flag.isBoolean() && flag.asBoolean();
            capability = request.path("capability").asText();
        } catch (IOException e) {
            return json(400, "{\"error\":\"Invalid request body\"}");
        }
        String status;
        if (granted) {
            status = strictMode ? "approved" : "auto-approved";
        } else if (jitRequest && strictMode) {
            status = "pending";
        } else {
            status = "denied";
        }
        String member = "";
        if ("denied".equals(status)) {
            member = "\"denialReason\":\"Agent does not have capability " + capability + "\",";
        } else if (!"pending".equals(status)) {
            member = "\"approvedBy\":\"" + (strictMode ? "system" : "monitoring-mode") + "\",";
        }
        // The level is the one the server detects for the capability: high for a delete.
        String level = capability.endsWith(":delete") ? "high" : "low";
        return json("denied".equals(status) ? 403 : 201,
                "{\"id\":\"" + VERIFICATION_ID + "\",\"status\":\"" + status + "\"," + member
                        + "\"trustScore\":0.8,\"enforcementMode\":\"" + (strictMode ? "strict" : "monitoring") + "\","
                        + "\"riskLevel\":\"" + level + "\",\"riskAutoDetected\":true}");
    }

    /**
     * The answer to a read of the verification: 200 with the decision, as
     * {@code writeVerificationResponse} in the handler answers every decision.
     */
    private MockResponse verification(String status) {
        String reason = "denied".equals(status) ? "\"denialReason\":\"Outside the change window\"," : "";
        return json(200, "{\"id\":\"" + VERIFICATION_ID + "\",\"status\":\"" + status + "\"," + reason
                + "\"trustScore\":0.4,\"enforcementMode\":\"" + (strictMode ? "strict" : "monitoring") + "\","
                + "\"riskLevel\":\"\",\"riskAutoDetected\":false}");
    }

    /** The answer of the server's error handler ({@code customErrorHandler} in {@code main.go}) to a failure of its own. */
    private static MockResponse serverError() {
        return json(500, "{\"error\":true,\"message\":\"Internal Server Error\",\"timestamp\":\"2027-01-01T00:00:00Z\"}");
    }

    private static MockResponse json(int code, String body) {
        return new MockResponse().setResponseCode(code)
                .setHeader("Content-Type", "application/json").setBody(body);
    }

    /** The body of the one verification the aspect asked for. */
    private JsonNode createBody() throws IOException {
        List<Received> creates = new ArrayList<>();
        for (Received request : received) {
            if (request.line().equals(CREATE)) {
                creates.add(request);
            }
        }
        assertEquals(1, creates.size(), "verifications asked for: " + lines());
        return objectMapper.readTree(creates.get(0).body());
    }

    private List<String> lines() {
        List<String> lines = new ArrayList<>();
        for (Received request : received) {
            lines.add(request.line());
        }
        return lines;
    }

    private static Set<String> members(JsonNode object) {
        Set<String> names = new TreeSet<>();
        for (Iterator<String> it = object.fieldNames(); it.hasNext(); ) {
            names.add(it.next());
        }
        return names;
    }

    // ------------------------------------------------------------------------
    // The aspect and the client
    // ------------------------------------------------------------------------

    /** Calls the aspect's advice around the named method of {@link #actions}. */
    private Object invoke(String methodName) throws Throwable {
        Method method = Actions.class.getMethod(methodName);
        ClassLoader loader = SecureActionJitTest.class.getClassLoader();

        MethodSignature signature = (MethodSignature) Proxy.newProxyInstance(loader,
                new Class<?>[] {MethodSignature.class}, (proxy, called, args) -> {
                    switch (called.getName()) {
                        case "getMethod":
                            return method;
                        case "getName":
                            return method.getName();
                        case "getDeclaringType":
                            return Actions.class;
                        case "toString":
                            return method.toString();
                        default:
                            throw new UnsupportedOperationException("MethodSignature." + called.getName());
                    }
                });

        ProceedingJoinPoint joinPoint = (ProceedingJoinPoint) Proxy.newProxyInstance(loader,
                new Class<?>[] {ProceedingJoinPoint.class}, (proxy, called, args) -> {
                    switch (called.getName()) {
                        case "getSignature":
                            return signature;
                        case "getArgs":
                            return new Object[0];
                        case "getTarget":
                        case "getThis":
                            return actions;
                        case "proceed":
                            try {
                                return method.invoke(actions);
                            } catch (InvocationTargetException e) {
                                throw e.getCause();
                            }
                        case "toString":
                            return "execution(" + method + ")";
                        default:
                            throw new UnsupportedOperationException("ProceedingJoinPoint." + called.getName());
                    }
                });

        return new SecureActionAspect().verifyAction(joinPoint);
    }

    /** A client in the state registration leaves it in: agent ID, key pair and a bearer token. */
    private AIMClient registeredClient() throws Exception {
        String url = server.url("/").toString();
        AIMClient registered = new AIMClient.Builder()
                .agentName("secure-action-jit-test-agent")
                .aimUrl(url.substring(0, url.length() - 1))
                .agentId(AGENT_ID)
                .build();
        byte[] seed = new byte[32];
        for (int i = 0; i < seed.length; i++) {
            seed[i] = (byte) (i + 11);
        }
        Ed25519PrivateKeyParameters privateKey = new Ed25519PrivateKeyParameters(seed, 0);
        setField(registered, "privateKey", privateKey.getEncoded());
        setField(registered, "publicKey", privateKey.generatePublicKey().getEncoded());
        setField(registered, "accessToken", "test-access-token");
        setField(registered, "tokenExpiry", Instant.now().plusSeconds(3600));
        return registered;
    }

    private static void setField(AIMClient target, String name, Object value) throws Exception {
        Field field = AIMClient.class.getDeclaredField(name);
        field.setAccessible(true);
        field.set(target, value);
    }
}
