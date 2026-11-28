package cli

import (
	"strings"
	"testing"

	"github.com/pankaj28843/cdp-cli/internal/cdp"
)

func TestProtocolWebAuthnRejectionExplainsSessionLifetime(t *testing.T) {
	err := protocolCommandError("WebAuthn.addVirtualAuthenticator", "target", "fixture-page", &cdp.ProtocolError{
		Code: -32000, Message: "The Virtual Authenticator Environment has not been enabled for this session",
	})
	if !strings.Contains(err.Error(), "same attached CDP session") {
		t.Fatalf("missing session lifetime guidance: %v", err)
	}
}
