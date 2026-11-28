package webauthn

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
)

type Assertion struct {
	ID                string `json:"id"`
	ClientDataJSON    string `json:"clientDataJSON"`
	AuthenticatorData string `json:"authenticatorData"`
	Signature         string `json:"signature"`
	UserHandle        string `json:"userHandle"`
}

// Assert signs for an RP and origin already verified by the browser controller.
// The caller must derive the origin from the execution context, never the request payload.
func (r *Registry) Assert(rpID, origin, challenge string, allowedIDs []string) (Assertion, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var selected *credential
	if len(allowedIDs) == 0 {
		selected = r.find(rpID, "")
	} else {
		for _, id := range allowedIDs {
			if id != "" {
				selected = r.find(rpID, id)
				if selected != nil {
					break
				}
			}
		}
	}
	if selected == nil || selected.count == math.MaxUint32 {
		return Assertion{}, errors.New("no usable virtual WebAuthn credential")
	}
	clientData, err := json.Marshal(struct {
		Type        string `json:"type"`
		Challenge   string `json:"challenge"`
		Origin      string `json:"origin"`
		CrossOrigin bool   `json:"crossOrigin"`
	}{"webauthn.get", challenge, origin, false})
	if err != nil {
		return Assertion{}, err
	}
	rpHash := sha256.Sum256([]byte(rpID))
	clientHash := sha256.Sum256(clientData)
	var signed [37 + sha256.Size]byte
	copy(signed[:32], rpHash[:])
	signed[32] = 0x05 // User present and verified.
	binary.BigEndian.PutUint32(signed[33:37], selected.count+1)
	copy(signed[37:], clientHash[:])
	digest := sha256.Sum256(signed[:])
	signature, err := ecdsa.SignASN1(rand.Reader, selected.key, digest[:])
	if err != nil {
		return Assertion{}, err
	}
	selected.count++
	encode := base64.RawURLEncoding.EncodeToString
	return Assertion{selected.id, encode(clientData), encode(signed[:37]), encode(signature), selected.userHandle}, nil
}

func (r *Registry) find(rpID, id string) *credential {
	for i := range r.credentials {
		c := &r.credentials[i]
		if c.rpID == rpID && (id == "" || c.id == id) {
			return c
		}
	}
	return nil
}
