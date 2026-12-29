package org.opena2a.aim.a2a;

import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.node.ArrayNode;
import com.fasterxml.jackson.databind.node.ObjectNode;
import okhttp3.mockwebserver.Dispatcher;
import okhttp3.mockwebserver.MockResponse;
import okhttp3.mockwebserver.MockWebServer;
import okhttp3.mockwebserver.RecordedRequest;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.DisplayName;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.NullSource;
import org.junit.jupiter.params.provider.ValueSource;
import org.opena2a.aim.client.AIMClient;

import java.io.IOException;
import java.lang.reflect.Method;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.time.Instant;
import java.util.Iterator;
import java.util.List;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.TimeUnit;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;
import static org.mockito.Mockito.mock;
import static org.mockito.Mockito.when;

/**
 * Checks what {@link A2AClient#listUserConsents}, {@link A2AClient#listSkills} and
 * {@link A2AClient#getPublicAgentCard} send, and what they read back, against the
 * backend source: the route each call reaches, the query parameter its handler reads
 * and the members its handler answers with.
 *
 * The stand-in server answers those routes the way their handlers do and 404s every
 * other path, as the backend's router does. Each of the three requested a path the
 * backend does not register, so against the previous client every call here is a 404.
 *
 * It also holds the removal of revokeAttestation: the backend registers no route that
 * revokes an A2A skill attestation, and the client has no method that asks for one.
 */
class A2AClientServerContractTest {

    private static final String ROUTES = "apps/backend/cmd/server/main.go";
    private static final String A2A_HANDLER = "apps/backend/internal/interfaces/http/handlers/a2a_handler.go";
    private static final String A2A_DOMAIN = "apps/backend/internal/domain/a2a.go";
    private static final String A2A_SERVICE = "apps/backend/internal/application/a2a_service.go";

    private static final String AGENT_ID = "550e8400-e29b-41d4-a716-446655440000";
    private static final String PEER_AGENT_ID = "7c9e6679-7425-40de-944b-e07fc1f90ae7";
    private static final String ACCESS_TOKEN = "not-a-real-token";

    private static final Pattern V1_GROUP = Pattern.compile("v1 := app\\.Group\\(\"([^\"]+)\"\\)");
    private static final Pattern A2A_GROUP = Pattern.compile("a2a := v1\\.Group\\(\"([^\"]+)\"\\)");
    private static final Pattern JSON_MEMBER = Pattern.compile("`json:\"([^\",`]+)");
    private static final Pattern MAP_KEY = Pattern.compile("\"(\\w+)\":");

    private final ObjectMapper objectMapper = new ObjectMapper();

    private MockWebServer server;
    private String a2aBase;
    private String consentsRoute;
    private String skillsRoute;
    private String publicCardRoute;
    private Set<String> consentMembers;
    private Set<String> skillMembers;
    private Set<String> cardMembers;
    private Set<String> aimMembers;
    private Set<String> attestationMembers;
    private volatile boolean cardAttested = true;

    @BeforeEach
    void setUp() throws IOException {
        String routes = read(ROUTES);
        String handler = read(A2A_HANDLER);
        String domain = read(A2A_DOMAIN);

        a2aBase = single(V1_GROUP, routes, "the v1 group") + single(A2A_GROUP, routes, "the a2a group");
        assertTrue(routes.contains("a2a.Use(middleware.AuthMiddleware(jwtService))"),
                "the a2a group does not authenticate a bearer token");
        consentsRoute = a2aBase + a2aRoute(routes, "Get", "ListUserConsents");
        skillsRoute = a2aBase + a2aRoute(routes, "Get", "GetAgentSkills");
        publicCardRoute = single(Pattern.compile("\\bapp\\.Get\\(\"([^\"]+)\",\\s*h\\.A2A\\.GetPublicAgentCard\\)"),
                routes, "the unauthenticated route of GetPublicAgentCard in " + ROUTES);

        String listConsents = function(handler, "ListUserConsents");
        assertTrue(listConsents.contains("c.Params(\"userId\")"), "ListUserConsents does not read the userId segment");
        assertTrue(listConsents.contains("c.Query(\"includeRevoked\") == \"true\""),
                "ListUserConsents does not read includeRevoked as the text true");
        assertEquals(Set.of("userId", "consents", "count"), mapKeys(block(listConsents, "return c.JSON(fiber.Map{")),
                "the members ListUserConsents answers with");
        assertTrue(listConsents.contains("h.a2aService.ListUserConsents("));
        assertTrue(read(A2A_SERVICE).contains(
                        "ListUserConsents(ctx context.Context, userID string, orgID uuid.UUID, includeRevoked bool)"
                                + " ([]*domain.A2AConsentRecord, error)"),
                "ListUserConsents no longer answers consent records; this test's answer needs revisiting");
        consentMembers = jsonMembers(block(domain, "type A2AConsentRecord struct {"));

        String listSkills = function(handler, "GetAgentSkills");
        assertFalse(listSkills.contains("c.Query("), "GetAgentSkills reads a query parameter; listSkills sends none");
        assertEquals(Set.of("agentId", "skills", "count"), mapKeys(block(listSkills, "return c.JSON(fiber.Map{")),
                "the members GetAgentSkills answers with");
        skillMembers = jsonMembers(block(domain, "type A2ASkill struct {"));

        String publicCard = function(handler, "GetPublicAgentCard");
        assertTrue(publicCard.contains("c.Query(\"agentId\")"), "GetPublicAgentCard does not read the agentId query");
        assertTrue(publicCard.contains("h.a2aService.GetEnhancedAgentCard("),
                "GetPublicAgentCard no longer answers the enhanced card; this test's answer needs revisiting");
        cardMembers = jsonMembers(block(domain, "type A2AAgentCardParsed struct {"));
        aimMembers = jsonMembers(block(domain, "type A2AAIMExtension struct {"));
        attestationMembers = jsonMembers(block(domain, "type A2AAttestation struct {"));

        Pattern consents = routePattern(consentsRoute);
        Pattern skills = routePattern(skillsRoute);
        server = new MockWebServer();
        server.setDispatcher(new Dispatcher() {
            @Override
            public MockResponse dispatch(RecordedRequest request) {
                String path = request.getRequestUrl().encodedPath();
                String method = request.getMethod();
                boolean bearer = ("Bearer " + ACCESS_TOKEN).equals(request.getHeader("Authorization"));
                if ("GET".equals(method) && consents.matcher(path).matches()) {
                    if (!bearer) {
                        return json(401, "{\"error\":\"Unauthorized\"}");
                    }
                    List<String> segments = request.getRequestUrl().pathSegments();
                    return json(200, consentsAnswer(segments.get(segments.size() - 1),
                            "true".equals(request.getRequestUrl().queryParameter("includeRevoked"))));
                }
                if ("GET".equals(method) && skills.matcher(path).matches()) {
                    return bearer ? json(200, skillsAnswer()) : json(401, "{\"error\":\"Unauthorized\"}");
                }
                if ("GET".equals(method) && publicCardRoute.equals(path)) {
                    String agentId = request.getRequestUrl().queryParameter("agentId");
                    if (agentId == null || agentId.isEmpty()) {
                        return json(400, "{\"error\":\"Agent ID is required\"}");
                    }
                    if (!AGENT_ID.equals(agentId)) {
                        return json(404, "{\"error\":\"Agent card not found\"}");
                    }
                    return json(200, cardAnswer());
                }
                return json(404, "{\"error\":\"Cannot " + method + " " + path + "\"}");
            }
        });
        server.start();
    }

    @AfterEach
    void tearDown() throws IOException {
        server.shutdown();
    }

    // ------------------------------------------------------------------------
    // listUserConsents
    // ------------------------------------------------------------------------

    @Test
    @DisplayName("listUserConsents asks the route of ListUserConsents for the consents that are not revoked")
    void listUserConsents_readsTheAnsweredConsents() throws Exception {
        List<A2AConsent> consents = client().listUserConsents("user-123");

        RecordedRequest request = only();
        assertEquals("GET", request.getMethod());
        assertEquals(consentsRoute.replace(":userId", "user-123"), request.getRequestUrl().encodedPath());
        assertEquals("includeRevoked=false", request.getRequestUrl().encodedQuery());

        assertEquals(1, consents.size());
        A2AConsent consent = consents.get(0);
        assertEquals(consentId(1), consent.getId());
        assertEquals("user-123", consent.getUserId());
        assertEquals(AGENT_ID, consent.getGrantorAgentId());
        assertEquals(PEER_AGENT_ID, consent.getRecipientAgentId());
        assertEquals(List.of("profile"), consent.getScope());
        assertEquals("booking", consent.getPurpose());
        assertEquals(List.of("profile", "email"), consent.getDataTypes());
        assertEquals("api", consent.getConsentMethod());
        assertEquals(Instant.parse("2026-12-01T10:00:00Z"), consent.getGrantedAt());
        assertEquals(Instant.parse("2099-01-01T00:00:00Z"), consent.getExpiresAt());
        assertEquals(A2AConsent.ConsentStatus.GRANTED, consent.getStatus());
        assertTrue(consent.isActive());
        assertNull(consent.getRevokedAt());
        assertNull(consent.getRevocationReason());
    }

    @Test
    @DisplayName("listUserConsents with includeRevoked reads a revoked consent's status, time and reason")
    void listUserConsents_withRevoked_readsTheRevocation() throws Exception {
        List<A2AConsent> consents = client().listUserConsents("user-123", true);

        assertEquals("includeRevoked=true", only().getRequestUrl().encodedQuery());
        assertEquals(2, consents.size());
        assertEquals(A2AConsent.ConsentStatus.GRANTED, consents.get(0).getStatus());
        A2AConsent revoked = consents.get(1);
        assertEquals(consentId(2), revoked.getId());
        assertEquals(A2AConsent.ConsentStatus.REVOKED, revoked.getStatus());
        assertFalse(revoked.isActive());
        assertEquals(Instant.parse("2026-12-02T10:00:00Z"), revoked.getRevokedAt());
        assertEquals("user asked", revoked.getRevocationReason());
    }

    @Test
    @DisplayName("listUserConsents returns an empty list for a user the server answers no consent for")
    void listUserConsents_readsAnEmptyAnswer() throws Exception {
        // The handler answers a list with no record as null: a nil slice of records.
        assertEquals(List.of(), client().listUserConsents("user-with-none"));
    }

    @Test
    @DisplayName("listUserConsents keeps a user ID with a slash, a space or a question mark in one path segment")
    void listUserConsents_encodesTheUserId() throws Exception {
        List<A2AConsent> consents = client().listUserConsents("team/alice smith?x=1");

        RecordedRequest request = only();
        List<String> segments = request.getRequestUrl().pathSegments();
        assertEquals(consentsRoute.split("/").length - 1, segments.size(), request.getPath());
        assertEquals("team/alice smith?x=1", segments.get(segments.size() - 1));
        assertEquals("includeRevoked=false", request.getRequestUrl().encodedQuery());
        assertEquals(1, consents.size());
        assertEquals("team/alice smith?x=1", consents.get(0).getUserId());
    }

    @ParameterizedTest
    @NullSource
    @ValueSource(strings = {""})
    @DisplayName("listUserConsents refuses a missing user ID before any request is sent")
    void listUserConsents_refusesAMissingUserId(String userId) {
        assertThrows(A2AException.class, () -> client().listUserConsents(userId));
        assertThrows(A2AException.class, () -> client().listUserConsents(userId, true));
        assertEquals(0, server.getRequestCount());
    }

    // ------------------------------------------------------------------------
    // listSkills
    // ------------------------------------------------------------------------

    @Test
    @DisplayName("listSkills asks the route of GetAgentSkills for the current agent's skills")
    void listSkills_readsTheCurrentAgentsSkills() throws Exception {
        List<A2AAgentCard.Skill> skills = client().listSkills();

        RecordedRequest request = only();
        assertEquals("GET", request.getMethod());
        assertEquals(skillsRoute.replace(":id", AGENT_ID), request.getRequestUrl().encodedPath());
        assertNull(request.getRequestUrl().encodedQuery(), "GetAgentSkills reads no query parameter");

        assertEquals(2, skills.size());
        A2AAgentCard.Skill first = skills.get(0);
        assertEquals(skillRowId(1), first.getId());
        assertEquals(AGENT_ID, first.getAgentId());
        assertEquals("Skill 1", first.getName());
        assertEquals("Does thing 1", first.getDescription());
        assertEquals(List.of("travel"), first.getTags());
        assertEquals(List.of("text"), first.getInputModes());
        assertEquals(List.of("text"), first.getOutputModes());
        assertEquals(List.of("Do thing 1"), first.getExamples());
        assertEquals(skillRowId(2), skills.get(1).getId());
    }

    // ------------------------------------------------------------------------
    // getPublicAgentCard
    // ------------------------------------------------------------------------

    @Test
    @DisplayName("getPublicAgentCard asks the unauthenticated route of GetPublicAgentCard and reads the card")
    void getPublicAgentCard_readsTheAnsweredCard() throws Exception {
        A2AAgentCard card = client().getPublicAgentCard(baseUrl(), AGENT_ID);

        RecordedRequest request = only();
        assertEquals("GET", request.getMethod());
        assertEquals(publicCardRoute, request.getRequestUrl().encodedPath());
        assertEquals("agentId=" + AGENT_ID, request.getRequestUrl().encodedQuery());
        assertNull(request.getHeader("Authorization"), "the public card is asked for without credentials");

        assertEquals("booking-agent", card.getName());
        assertEquals("Books trips", card.getDescription());
        assertEquals("https://booking.example.com", card.getUrl());
        assertEquals("1.2.0", card.getVersion());
        assertEquals(List.of("text"), card.getDefaultInputModes());
        assertEquals(List.of("text", "data"), card.getDefaultOutputModes());
        assertEquals(1, card.getSkills().size());
        assertEquals("book-flight", card.getSkills().get(0).getId());
        assertEquals("Book a flight", card.getSkills().get(0).getName());
        assertEquals(AGENT_ID, card.getAgentId());
        assertEquals("FAKE-PUBLIC-KEY", card.getPublicKey());
        assertEquals("FAKE-ATTESTATION-SIGNATURE", card.getAimAttestation());
        assertEquals(Instant.parse("2027-01-01T00:00:00Z"), card.getAimAttestationExpiresAt());
    }

    @Test
    @DisplayName("getPublicAgentCard takes a base URL that ends with a slash")
    void getPublicAgentCard_takesABaseUrlWithATrailingSlash() throws Exception {
        A2AAgentCard card = client().getPublicAgentCard(baseUrl() + "/", AGENT_ID);

        assertEquals(publicCardRoute, only().getRequestUrl().encodedPath());
        assertEquals(AGENT_ID, card.getAgentId());
    }

    @Test
    @DisplayName("getPublicAgentCard reads a card that carries no attestation")
    void getPublicAgentCard_readsACardWithoutAttestation() throws Exception {
        cardAttested = false;

        A2AAgentCard card = client().getPublicAgentCard(baseUrl(), AGENT_ID);

        assertEquals(AGENT_ID, card.getAgentId());
        assertEquals("FAKE-PUBLIC-KEY", card.getPublicKey());
        assertNull(card.getAimAttestation());
        assertNull(card.getAimAttestationExpiresAt());
    }

    @Test
    @DisplayName("getPublicAgentCard fails with the status when the server has no card for the agent")
    void getPublicAgentCard_failsOnARefusal() {
        A2AException e = assertThrows(A2AException.class,
                () -> client().getPublicAgentCard(baseUrl(), PEER_AGENT_ID));
        assertTrue(e.getMessage().contains("404"), e.getMessage());
    }

    @ParameterizedTest
    @NullSource
    @ValueSource(strings = {""})
    @DisplayName("getPublicAgentCard refuses a missing agent ID before any request is sent")
    void getPublicAgentCard_refusesAMissingAgentId(String agentId) {
        assertThrows(A2AException.class, () -> client().getPublicAgentCard(baseUrl(), agentId));
        assertThrows(A2AException.class, () -> client().getPublicAgentCard("not a url", AGENT_ID));
        assertEquals(0, server.getRequestCount());
    }

    // ------------------------------------------------------------------------
    // revokeAttestation
    // ------------------------------------------------------------------------

    @Test
    @DisplayName("the backend registers no route that revokes an A2A skill attestation, and the client asks for none")
    void noRouteRevokesASkillAttestation() throws Exception {
        String routes = read(ROUTES);
        assertFalse(Pattern.compile("\\ba2a\\w*\\.\\w+\\(\"[^\"]*attestations?[^\"]*revoke").matcher(routes).find(),
                "the a2a group now registers a route that revokes an attestation; "
                        + "A2AClient can offer revokeAttestation again, and this test needs revisiting");
        assertFalse(read(A2A_HANDLER).contains("func (h *A2AHandler) RevokeAttestation("),
                "A2AHandler now has RevokeAttestation; A2AClient can offer revokeAttestation again");
        // The one revoke under /attestations is of an agent's attestation of an MCP server.
        assertTrue(Pattern.compile("attestations\\.Post\\(\"/:attestation_id/revoke\",[^\\n]*h\\.MCPAttestation\\.RevokeAttestation\\)")
                        .matcher(routes).find(),
                "the route that revokes an attestation of an MCP server is no longer registered as this test reads it");

        for (Method method : A2AClient.class.getMethods()) {
            assertFalse(method.getName().equals("revokeAttestation"),
                    "A2AClient offers revokeAttestation, which no route of the backend serves");
        }
    }

    // ------------------------------------------------------------------------
    // The stand-in server's answers, built from members the backend declares
    // ------------------------------------------------------------------------

    private String consentsAnswer(String userId, boolean includeRevoked) {
        ObjectNode answer = objectMapper.createObjectNode();
        answer.put("userId", userId);
        if ("user-with-none".equals(userId)) {
            answer.putNull("consents");
            answer.put("count", 0);
            return answer.toString();
        }
        ArrayNode consents = answer.putArray("consents");
        consents.add(consent(1, userId, false));
        if (includeRevoked) {
            consents.add(consent(2, userId, true));
        }
        answer.put("count", consents.size());
        return answer.toString();
    }

    private ObjectNode consent(int n, String userId, boolean revoked) {
        ObjectNode consent = objectMapper.createObjectNode();
        consent.put("id", consentId(n));
        consent.put("userId", userId);
        consent.put("organizationId", "11111111-1111-4111-8111-111111111111");
        consent.put("grantorAgentId", AGENT_ID);
        consent.put("recipientAgentId", PEER_AGENT_ID);
        consent.putArray("scope").add("profile");
        consent.put("purpose", "booking");
        consent.putArray("dataTypes").add("profile").add("email");
        consent.put("grantedAt", "2026-12-01T10:00:00Z");
        consent.put("expiresAt", "2099-01-01T00:00:00Z");
        consent.put("revoked", revoked);
        if (revoked) {
            consent.put("revokedAt", "2026-12-02T10:00:00Z");
            consent.put("revokedReason", "user asked");
        }
        consent.put("consentMethod", "api");
        consent.put("createdAt", "2026-12-01T10:00:00Z");
        consent.put("updatedAt", "2026-12-01T10:00:00Z");
        return declared(consent, consentMembers, "A2AConsentRecord");
    }

    private String skillsAnswer() {
        ObjectNode answer = objectMapper.createObjectNode();
        answer.put("agentId", AGENT_ID);
        ArrayNode skills = answer.putArray("skills");
        for (int n = 1; n <= 2; n++) {
            ObjectNode skill = objectMapper.createObjectNode();
            skill.put("id", skillRowId(n));
            skill.put("agentId", AGENT_ID);
            skill.put("skillId", "skill-" + n);
            skill.put("name", "Skill " + n);
            skill.put("description", "Does thing " + n);
            skill.putArray("tags").add("travel");
            skill.putArray("inputModes").add("text");
            skill.putArray("outputModes").add("text");
            skill.putArray("examples").add("Do thing " + n);
            skill.put("invocationCount", 0);
            skill.put("successCount", 0);
            skill.put("failureCount", 0);
            skill.put("isVerified", false);
            skill.put("attestationCount", 0);
            skill.put("createdAt", "2026-12-01T10:00:00Z");
            skill.put("updatedAt", "2026-12-01T10:00:00Z");
            skills.add(declared(skill, skillMembers, "A2ASkill"));
        }
        answer.put("count", skills.size());
        return answer.toString();
    }

    private String cardAnswer() {
        ObjectNode card = objectMapper.createObjectNode();
        card.put("name", "booking-agent");
        card.put("description", "Books trips");
        card.put("url", "https://booking.example.com");
        card.put("version", "1.2.0");
        ObjectNode skill = card.putArray("skills").addObject();
        skill.put("id", "book-flight");
        skill.put("name", "Book a flight");
        card.putArray("defaultInputModes").add("text");
        card.putArray("defaultOutputModes").add("text").add("data");

        ObjectNode aim = objectMapper.createObjectNode();
        aim.put("agentId", AGENT_ID);
        aim.put("publicKey", "FAKE-PUBLIC-KEY");
        aim.put("aimServer", "https://aim.example.com");
        aim.put("trustScore", 0.8);
        aim.putArray("capabilities").add("db:read");
        if (cardAttested) {
            ObjectNode attestation = objectMapper.createObjectNode();
            attestation.put("issuer", "aim");
            attestation.put("issuedAt", "2026-12-01T00:00:00Z");
            attestation.put("expiresAt", "2027-01-01T00:00:00Z");
            attestation.put("signature", "FAKE-ATTESTATION-SIGNATURE");
            aim.set("attestation", declared(attestation, attestationMembers, "A2AAttestation"));
        }
        card.set("aim", declared(aim, aimMembers, "A2AAIMExtension"));
        return declared(card, cardMembers, "A2AAgentCardParsed").toString();
    }

    /** The answer, after checking that the backend's type declares each of its members. */
    private static ObjectNode declared(ObjectNode answer, Set<String> members, String type) {
        for (Iterator<String> it = answer.fieldNames(); it.hasNext(); ) {
            String member = it.next();
            assertTrue(members.contains(member), type + " declares no member " + member + ": " + members);
        }
        return answer;
    }

    private static String consentId(int n) {
        return "00000000-0000-4000-8000-00000000000" + n;
    }

    private static String skillRowId(int n) {
        return "00000000-0000-4000-9000-00000000000" + n;
    }

    // ------------------------------------------------------------------------
    // Helpers
    // ------------------------------------------------------------------------

    private A2AClient client() {
        AIMClient aim = mock(AIMClient.class);
        when(aim.getAimUrl()).thenReturn(baseUrl());
        when(aim.getAgentId()).thenReturn(AGENT_ID);
        when(aim.getAccessToken()).thenReturn(ACCESS_TOKEN);
        return new A2AClient(aim, 10);
    }

    private String baseUrl() {
        String url = server.url("/").toString();
        return url.substring(0, url.length() - 1);
    }

    private RecordedRequest only() throws InterruptedException {
        RecordedRequest request = server.takeRequest(1, TimeUnit.SECONDS);
        assertNotNull(request, "no request was sent");
        assertEquals(1, server.getRequestCount(), "expected exactly one request");
        return request;
    }

    private static MockResponse json(int status, String body) {
        return new MockResponse()
                .setResponseCode(status)
                .setHeader("Content-Type", "application/json")
                .setBody(body);
    }

    /**
     * The path, relative to the a2a group, of the route the server wires to the named
     * method of A2AHandler with no role gate, on the group or on its held view (which
     * serves an agent credential that names another agent, and records it).
     */
    private static String a2aRoute(String routes, String method, String handler) {
        Matcher route = Pattern.compile("\\b(a2a\\w*)\\." + method + "\\(\"([^\"]+)\",\\s*h\\.A2A\\." + handler + "\\)")
                .matcher(routes);
        assertTrue(route.find(), ROUTES + " registers no " + method + " route for h.A2A." + handler);
        String group = route.group(1);
        String path = route.group(2);
        assertFalse(route.find(), method + " route of h.A2A." + handler + " found more than once");
        if (!"a2a".equals(group)) {
            assertEquals("a2aHeld", group, "the group of the " + method + " route of h.A2A." + handler);
            assertTrue(routes.contains("a2aHeld := holdAgentRoutes(a2a)"), "a2aHeld is not a view of the a2a group");
        }
        return path;
    }

    /** A registered route as a pattern; a ":name" path segment matches any single segment. */
    private static Pattern routePattern(String route) {
        StringBuilder regex = new StringBuilder();
        for (String segment : route.split("/")) {
            if (segment.isEmpty()) {
                continue;
            }
            regex.append('/').append(segment.startsWith(":") ? "[^/]+" : Pattern.quote(segment));
        }
        return Pattern.compile(regex.toString());
    }

    private static Set<String> jsonMembers(String struct) {
        Set<String> members = new TreeSet<>();
        Matcher member = JSON_MEMBER.matcher(struct);
        while (member.find()) {
            members.add(member.group(1));
        }
        assertFalse(members.isEmpty(), "no JSON member found in " + struct);
        return members;
    }

    private static Set<String> mapKeys(String source) {
        Set<String> keys = new TreeSet<>();
        Matcher key = MAP_KEY.matcher(source);
        while (key.find()) {
            keys.add(key.group(1));
        }
        return keys;
    }

    private static String function(String source, String name) {
        return block(source, "func (h *A2AHandler) " + name + "(");
    }

    /** From the opening line to the first line that is a lone closing brace at the opening's indent. */
    private static String block(String source, String opening) {
        int start = source.indexOf(opening);
        assertTrue(start >= 0, "not found: " + opening);
        int lineStart = source.lastIndexOf('\n', start) + 1;
        String indent = source.substring(lineStart, start);
        int end = source.indexOf("\n" + indent + "}", start);
        assertTrue(end >= 0, "no end found for: " + opening);
        return source.substring(start, end);
    }

    private static String single(Pattern pattern, String source, String what) {
        Matcher matcher = pattern.matcher(source);
        assertTrue(matcher.find(), what + " not found");
        String found = matcher.group(1);
        assertFalse(matcher.find(), what + " found more than once");
        return found;
    }

    private static String read(String repoRelative) throws IOException {
        Path start = Paths.get("").toAbsolutePath();
        for (Path dir = start; dir != null; dir = dir.getParent()) {
            Path candidate = dir.resolve(repoRelative);
            if (Files.isRegularFile(candidate)) {
                return new String(Files.readAllBytes(candidate), StandardCharsets.UTF_8);
            }
        }
        return fail(repoRelative + " was not found above " + start
                + ". This test reads the backend source and has to run inside the repository.");
    }
}
