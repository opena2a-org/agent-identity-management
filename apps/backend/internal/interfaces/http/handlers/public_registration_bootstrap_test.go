package handlers

import (
	"errors"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/opena2a-org/agent-identity-management/apps/backend/internal/application"
)

// The sign-up page shows the error string verbatim, so the message itself is the contract.
func TestRegistrationErrorResponse_NoAdministratorsNamesTheServerSideStep(t *testing.T) {
	status, message := registrationErrorResponse(application.ErrNoAdministrators)
	if status != fiber.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", status, fiber.StatusServiceUnavailable)
	}
	for _, name := range []string{"ADMIN_EMAIL", "ADMIN_PASSWORD", "aim-bootstrap"} {
		if !strings.Contains(message, name) {
			t.Fatalf("message does not name %s: %q", name, message)
		}
	}
	// A listed address is approved by no registration, so the message sends nobody to the list.
	if strings.Contains(message, "AIM_PLATFORM_ADMINS") || strings.Contains(message, "approved automatically") {
		t.Fatalf("message still sends the operator to the platform admin list: %q", message)
	}
	if message != NoAdministratorsMessage {
		t.Fatalf("message is not the verbatim copy: %q", message)
	}
}

func TestRegistrationErrorResponse_ExistingMappingsUnchanged(t *testing.T) {
	cases := []struct {
		err    error
		status int
	}{
		{application.ErrUserAlreadyExists, fiber.StatusConflict},
		{application.ErrRegistrationRequestExists, fiber.StatusConflict},
		{errors.New("password validation failed: too short"), fiber.StatusBadRequest},
		{errors.New("database exploded"), fiber.StatusInternalServerError},
	}
	for _, c := range cases {
		status, message := registrationErrorResponse(c.err)
		if status != c.status {
			t.Errorf("%v: status = %d, want %d", c.err, status, c.status)
		}
		if c.status == fiber.StatusInternalServerError && strings.Contains(message, "exploded") {
			t.Errorf("internal error text leaked to the client: %q", message)
		}
	}
}

// Every accepted sign-up is answered with the one message, which asks to wait.
func TestRegistrationSubmittedMessage_AsksToWait(t *testing.T) {
	if !strings.Contains(RegistrationSubmittedMessage, "wait for admin approval") {
		t.Fatalf("message must ask to wait for approval: %q", RegistrationSubmittedMessage)
	}
	if strings.Contains(RegistrationSubmittedMessage, "sign in now") {
		t.Fatalf("message must not say the account is ready: %q", RegistrationSubmittedMessage)
	}
}

// The refusal carries a machine-readable code; unrelated errors carry none.
func TestRegistrationErrorBody_CarriesTheCodeOnlyForTheOperatorRefusal(t *testing.T) {
	body := registrationErrorBody(application.ErrNoAdministrators, NoAdministratorsMessage)
	if body["success"] != false || body["error"] != NoAdministratorsMessage || body["code"] != NoAdministratorsCode {
		t.Fatalf("unexpected refusal body: %v", body)
	}
	other := registrationErrorBody(errors.New("boom"), "Registration failed")
	if _, ok := other["code"]; ok {
		t.Fatalf("code attached to an unrelated error: %v", other)
	}
}

// One message serves every refusal state (no administrator yet, sole administrator
// deactivated), so it must not claim a variable is unset.
func TestNoAdministratorsMessage_IsTrueInEveryRefusalState(t *testing.T) {
	lower := strings.ToLower(NoAdministratorsMessage)
	if strings.Contains(lower, "no administrators configured") || strings.Contains(lower, "not set") {
		t.Fatalf("message asserts an unset variable, which is false when it is set: %q", NoAdministratorsMessage)
	}
	if !strings.Contains(lower, "no active administrator") {
		t.Fatalf("message does not state the measured condition: %q", NoAdministratorsMessage)
	}
}
