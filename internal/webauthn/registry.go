package webauthn

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

type credential struct {
	id, rpID, userHandle string
	key                  *ecdsa.PrivateKey
	count                uint32
}

// Registry owns the restored credentials for one isolated browser context.
type Registry struct {
	mu          sync.Mutex
	credentials []credential
}

type PlaywrightCredential struct {
	ID         string  `json:"id"`
	RPID       string  `json:"rpId"`
	UserHandle string  `json:"userHandle"`
	PrivateKey string  `json:"privateKey"`
	PublicKey  string  `json:"publicKey"`
	SignCount  *uint32 `json:"signCount"`
}

func ParsePlaywright(records []json.RawMessage) (*Registry, error) {
	registry := &Registry{}
	seen := make(map[string]bool, len(records))
	decode := base64.RawURLEncoding.Strict().DecodeString
	for index, raw := range records {
		var record PlaywrightCredential
		invalid := func(field string) error {
			return fmt.Errorf("Playwright virtual WebAuthn credential %d has an invalid %s", index+1, field)
		}
		if json.Unmarshal(raw, &record) != nil || record.SignCount == nil {
			return nil, invalid("record or signCount")
		}
		id, err := decode(record.ID)
		if err != nil || len(id) == 0 || seen[string(id)] {
			return nil, invalid("or duplicate id")
		}
		seen[string(id)] = true
		if record.RPID == "" || strings.TrimSpace(record.RPID) != record.RPID {
			return nil, invalid("rpId")
		}
		userHandle, err := decode(record.UserHandle)
		if err != nil || len(userHandle) == 0 || len(userHandle) > 64 {
			return nil, invalid("userHandle")
		}
		privateDER, err := decode(record.PrivateKey)
		if err != nil {
			return nil, invalid("privateKey")
		}
		key, err := x509.ParsePKCS8PrivateKey(privateDER)
		privateKey, ok := key.(*ecdsa.PrivateKey)
		if err != nil || !ok || privateKey.Curve != elliptic.P256() {
			return nil, invalid("ES256 privateKey")
		}
		publicDER, err := decode(record.PublicKey)
		if err != nil {
			return nil, invalid("publicKey")
		}
		derived, err := x509.MarshalPKIXPublicKey(privateKey.Public())
		if err != nil || !bytes.Equal(publicDER, derived) {
			return nil, invalid("publicKey for the privateKey")
		}
		registry.credentials = append(registry.credentials, credential{
			id: base64.RawURLEncoding.EncodeToString(id), rpID: record.RPID,
			userHandle: base64.RawURLEncoding.EncodeToString(userHandle), key: privateKey, count: *record.SignCount,
		})
	}
	return registry, nil
}

// ExportPlaywright returns a consistent credential snapshot for an explicit
// private-file export. It must never be included in default CLI output.
func (r *Registry) ExportPlaywright() ([]PlaywrightCredential, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	encode := base64.RawURLEncoding.EncodeToString
	records := make([]PlaywrightCredential, 0, len(r.credentials))
	for _, credential := range r.credentials {
		private, err := x509.MarshalPKCS8PrivateKey(credential.key)
		if err != nil {
			return nil, fmt.Errorf("encode virtual WebAuthn private key: %w", err)
		}
		public, err := x509.MarshalPKIXPublicKey(credential.key.Public())
		if err != nil {
			return nil, fmt.Errorf("encode virtual WebAuthn public key: %w", err)
		}
		count := credential.count
		records = append(records, PlaywrightCredential{
			ID: credential.id, RPID: credential.rpID, UserHandle: credential.userHandle,
			PrivateKey: encode(private), PublicKey: encode(public), SignCount: &count,
		})
	}
	return records, nil
}
