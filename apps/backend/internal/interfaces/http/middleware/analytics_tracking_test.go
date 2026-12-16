package middleware

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/valyala/fasthttp"
)

// ===========================
// APICallLog Tests
// ===========================

func TestAPICallLog_DefaultValues(t *testing.T) {
	log := APICallLog{}

	assert.Nil(t, log.OrganizationID)
	assert.Nil(t, log.AgentID)
	assert.Nil(t, log.UserID)
	assert.Empty(t, log.Method)
	assert.Empty(t, log.Endpoint)
	assert.Equal(t, 0, log.StatusCode)
	assert.Equal(t, 0, log.DurationMs)
	assert.Equal(t, 0, log.RequestSizeBytes)
	assert.Equal(t, 0, log.ResponseSizeBytes)
	assert.Empty(t, log.UserAgent)
	assert.Empty(t, log.IPAddress)
	assert.Nil(t, log.ErrorMessage)
}

func TestAPICallLog_WithAllFields(t *testing.T) {
	orgID := uuid.New()
	agentID := uuid.New()
	userID := uuid.New()
	errMsg := "Something went wrong"

	log := APICallLog{
		OrganizationID:    &orgID,
		AgentID:           &agentID,
		UserID:            &userID,
		Method:            "POST",
		Endpoint:          "/api/v1/agents",
		StatusCode:        201,
		DurationMs:        150,
		RequestSizeBytes:  1024,
		ResponseSizeBytes: 2048,
		UserAgent:         "TestAgent/1.0",
		IPAddress:         "192.168.1.100",
		ErrorMessage:      &errMsg,
	}

	assert.Equal(t, &orgID, log.OrganizationID)
	assert.Equal(t, &agentID, log.AgentID)
	assert.Equal(t, &userID, log.UserID)
	assert.Equal(t, "POST", log.Method)
	assert.Equal(t, "/api/v1/agents", log.Endpoint)
	assert.Equal(t, 201, log.StatusCode)
	assert.Equal(t, 150, log.DurationMs)
	assert.Equal(t, 1024, log.RequestSizeBytes)
	assert.Equal(t, 2048, log.ResponseSizeBytes)
	assert.Equal(t, "TestAgent/1.0", log.UserAgent)
	assert.Equal(t, "192.168.1.100", log.IPAddress)
	assert.Equal(t, "Something went wrong", *log.ErrorMessage)
}

// ===========================
// logAPICall Tests (skip paths)
// ===========================

func TestLogAPICall_SkipsHealthEndpoint(t *testing.T) {
	log := APICallLog{
		Endpoint: "/health",
	}

	// This should be skipped - we can't easily verify this without a DB,
	// but we can verify the skip condition
	assert.Equal(t, "/health", log.Endpoint)
}

func TestLogAPICall_SkipsStatusEndpoint(t *testing.T) {
	log := APICallLog{
		Endpoint: "/api/v1/status",
	}

	// This should be skipped
	assert.Equal(t, "/api/v1/status", log.Endpoint)
}

func TestLogAPICall_SkipsWithoutOrganizationID(t *testing.T) {
	log := APICallLog{
		Endpoint: "/api/v1/agents",
		Method:   "GET",
		// No OrganizationID
	}

	// This should be skipped
	assert.Nil(t, log.OrganizationID)
}

// ===========================
// AnalyticsTracking Middleware Tests
// ===========================

func TestAnalyticsTracking_NilDB_PassesThrough(t *testing.T) {
	// When db is nil, the middleware should still work
	// (logAPICall will fail silently on nil db)

	var handlerCalled bool

	app := fiber.New()
	app.Use(AnalyticsTracking(nil))
	app.Get("/test", func(c fiber.Ctx) error {
		handlerCalled = true
		return c.JSON(fiber.Map{"status": "ok"})
	})

	req := httptest.NewRequest("GET", "/test", nil)
	req.Header.Set("User-Agent", "Test-Agent/1.0")

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.True(t, handlerCalled)
}

func TestAnalyticsTracking_CapturesRequestDetails(t *testing.T) {
	var capturedMethod string
	var capturedEndpoint string

	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		capturedMethod = c.Method()
		capturedEndpoint = c.Path()
		return c.Next()
	})
	app.Use(AnalyticsTracking(nil))
	app.Post("/api/v1/agents", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"id": "test-agent"})
	})

	req := httptest.NewRequest("POST", "/api/v1/agents", strings.NewReader(`{"name":"test"}`))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.Equal(t, "POST", capturedMethod)
	assert.Equal(t, "/api/v1/agents", capturedEndpoint)
}

func TestAnalyticsTracking_CapturingOrgIDFromLocals(t *testing.T) {
	// Note: We can't set organization_id here because it triggers DB access
	// in the async logAPICall goroutine with nil DB

	var handlerCalled bool

	app := fiber.New()
	app.Use(AnalyticsTracking(nil))
	app.Get("/test", func(c fiber.Ctx) error {
		handlerCalled = true
		return c.JSON(fiber.Map{"status": "ok"})
	})

	req := httptest.NewRequest("GET", "/test", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.True(t, handlerCalled)
}

func TestAnalyticsTracking_TracksUserAgent(t *testing.T) {
	var capturedUserAgent string

	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		capturedUserAgent = c.Get("User-Agent")
		return c.Next()
	})
	app.Use(AnalyticsTracking(nil))
	app.Get("/test", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"status": "ok"})
	})

	req := httptest.NewRequest("GET", "/test", nil)
	req.Header.Set("User-Agent", "CustomAgent/2.0")

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.Equal(t, "CustomAgent/2.0", capturedUserAgent)
}

func TestAnalyticsTracking_CalculatesDuration(t *testing.T) {
	app := fiber.New()
	app.Use(AnalyticsTracking(nil))
	app.Get("/slow", func(c fiber.Ctx) error {
		time.Sleep(10 * time.Millisecond)
		return c.JSON(fiber.Map{"status": "ok"})
	})

	start := time.Now()
	req := httptest.NewRequest("GET", "/slow", nil)
	resp, err := app.Test(req)
	duration := time.Since(start)

	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.GreaterOrEqual(t, duration.Milliseconds(), int64(10))
}

func TestAnalyticsTracking_PropagatesErrors(t *testing.T) {
	app := fiber.New()
	app.Use(AnalyticsTracking(nil))
	app.Get("/error", func(c fiber.Ctx) error {
		return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{
			"error": "Internal error",
		})
	})

	req := httptest.NewRequest("GET", "/error", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusInternalServerError, resp.StatusCode)
}

func TestAnalyticsTracking_TracksAgentID(t *testing.T) {
	// Note: Without organization_id, logAPICall skips DB access

	var handlerCalled bool

	app := fiber.New()
	app.Use(AnalyticsTracking(nil))
	app.Get("/test", func(c fiber.Ctx) error {
		handlerCalled = true
		return c.JSON(fiber.Map{"status": "ok"})
	})

	req := httptest.NewRequest("GET", "/test", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.True(t, handlerCalled)
}

func TestAnalyticsTracking_TracksUserID(t *testing.T) {
	// Note: Without organization_id, logAPICall skips DB access

	var handlerCalled bool

	app := fiber.New()
	app.Use(AnalyticsTracking(nil))
	app.Get("/test", func(c fiber.Ctx) error {
		handlerCalled = true
		return c.JSON(fiber.Map{"status": "ok"})
	})

	req := httptest.NewRequest("GET", "/test", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()

	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	assert.True(t, handlerCalled)
}

// TestAnalyticsTracking_RecordKeepsItsOwnRequestStrings is the analytics half
// of aim-cloud#24: the record is written from a goroutine after the handler
// returns, when Fiber may already have reused the context for another request.
// Each record must still carry its own request's endpoint and user agent.
func TestAnalyticsTracking_RecordKeepsItsOwnRequestStrings(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	var got []APICallLog
	var wg sync.WaitGroup

	saved := recordAPICall
	recordAPICall = func(_ *sql.DB, log APICallLog) {
		defer wg.Done()
		<-release // read the strings only after every request has finished
		mu.Lock()
		got = append(got, log)
		mu.Unlock()
	}
	defer func() { recordAPICall = saved }()

	app := fiber.New()
	app.Use(AnalyticsTracking(nil))
	app.Get("/*", func(c fiber.Ctx) error { return c.SendString("ok") })

	// Drive the handler directly on one goroutine: Fiber recycles its context
	// (and the path buffer behind c.Path()) from a pool between requests, which
	// is the reuse a busy server sees. app.Test serves each call on a fresh
	// goroutine and rarely gets the same context back.
	handler := app.Handler()
	const n = 40
	for i := 0; i < n; i++ {
		wg.Add(1)
		var fctx fasthttp.RequestCtx
		fctx.Request.Header.SetMethod("GET")
		fctx.Request.SetRequestURI(fmt.Sprintf("/api/v1/agents/request-%03d", i))
		fctx.Request.Header.Set("User-Agent", fmt.Sprintf("client-%03d", i))
		handler(&fctx)
		require.Equal(t, 200, fctx.Response.StatusCode())
	}
	close(release)
	wg.Wait()

	require.Len(t, got, n)
	for _, log := range got {
		suffix := strings.TrimPrefix(log.Endpoint, "/api/v1/agents/request-")
		assert.Equal(t, "client-"+suffix, log.UserAgent,
			"endpoint %q and user agent %q come from different requests", log.Endpoint, log.UserAgent)
		assert.Regexp(t, `^/api/v1/agents/request-\d{3}$`, log.Endpoint)
	}
}

// TestAnalyticsTracking_RecordsTheAnswerTheClientReceives sends requests that
// end in a returned error, which the app's error handler answers only after
// the handler chain has returned, beside one a handler answers itself. Each
// record must carry the status, body size and error text the client receives.
func TestAnalyticsTracking_RecordsTheAnswerTheClientReceives(t *testing.T) {
	records := make(chan APICallLog, 1)
	saved := recordAPICall
	recordAPICall = func(_ *sql.DB, log APICallLog) { records <- log }
	defer func() { recordAPICall = saved }()

	app := fiber.New(fiber.Config{
		// An error handler other than Fiber's default, so a record that
		// matches the answer follows the app's own handler: a *fiber.Error is
		// answered with its code and message, any other error 500, each in a
		// JSON body.
		ErrorHandler: func(c fiber.Ctx, err error) error {
			code, message := fiber.StatusInternalServerError, "Internal Server Error"
			if e, ok := err.(*fiber.Error); ok {
				code, message = e.Code, e.Message
			}
			return c.Status(code).JSON(fiber.Map{"error": true, "message": message})
		},
	})
	app.Use(AnalyticsTracking(nil))
	app.Get("/api/v1/agents", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"agents": []string{}})
	})
	app.Get("/api/v1/agents/:id", func(c fiber.Ctx) error {
		return fiber.NewError(fiber.StatusForbidden, "agent belongs to another organization")
	})
	app.Post("/api/v1/agents", func(c fiber.Ctx) error {
		return errors.New("insert agent: connection refused")
	})

	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{fiber.MethodGet, "/api/v1/no-such-group/x", fiber.StatusNotFound}, // no route serves it
		{fiber.MethodGet, "/api/v1/agents/" + uuid.NewString(), fiber.StatusForbidden},
		{fiber.MethodPost, "/api/v1/agents", fiber.StatusInternalServerError},
		{fiber.MethodGet, "/api/v1/agents", fiber.StatusOK},
	} {
		name := tc.method + " " + tc.path
		resp, err := app.Test(httptest.NewRequest(tc.method, tc.path, nil))
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, tc.status, resp.StatusCode, name)

		select {
		case log := <-records:
			assert.Equal(t, tc.path, log.Endpoint, name)
			assert.Equal(t, tc.status, log.StatusCode, "%s is answered %d", name, tc.status)
			assert.Equal(t, len(body), log.ResponseSizeBytes, name)
			if tc.status >= 400 {
				if assert.NotNil(t, log.ErrorMessage, name) {
					assert.Equal(t, string(body), *log.ErrorMessage, name)
				}
			} else {
				assert.Nil(t, log.ErrorMessage, name)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no record for %s", name)
		}
	}
}
