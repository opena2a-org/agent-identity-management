package handlers

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The image verification gate must not exempt sdk/** while the handler walks
// the sdk folder under the image's working directory.
func TestSDKNotExemptFromImageVerificationWhileHandlerReadsIt(t *testing.T) {
	handler, err := os.ReadFile("sdk_handler.go")
	if err != nil {
		t.Fatal(err)
	}
	reads := regexp.MustCompile(`filepath\.Join\(\s*"\.",\s*"sdk"\s*\)`).Match(handler)

	exempt, err := os.ReadFile("../../../../../../.docker-verify-exempt-paths")
	if err != nil {
		t.Fatal(err)
	}
	exempted := false
	for _, line := range strings.Split(string(exempt), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "sdk/") && !strings.HasPrefix(strings.TrimSpace(line), "#") {
			exempted = true
		}
	}
	if reads && exempted {
		t.Fatal("sdk/** is exempt in .docker-verify-exempt-paths but sdk_handler.go reads the sdk folder at runtime; remove the exemption")
	}
}
