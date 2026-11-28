package webauthn

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"slices"
	"sync"
	"testing"
)

func TestConcurrentAssertionsShareCounter(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	public, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	id := encode([]byte("fixture ID"))
	record, err := json.Marshal(map[string]any{
		"id": id, "rpId": "example.test", "userHandle": encode([]byte("user")),
		"privateKey": encode(private), "publicKey": encode(public), "signCount": 41,
	})
	if err != nil {
		t.Fatal(err)
	}
	registry, err := ParsePlaywright([]json.RawMessage{record})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Assert("other.test", "https://other.test", "YQ", []string{id}); err == nil {
		t.Fatal("credential available to a different RP")
	}
	const requests = 8
	results := make([]Assertion, requests)
	var group sync.WaitGroup
	group.Add(len(results))
	for i := range results {
		go func() {
			defer group.Done()
			result, err := registry.Assert("example.test", "https://example.test", "YQ", []string{id})
			if err != nil {
				t.Error(err)
				return
			}
			results[i] = result
		}()
	}
	group.Wait()

	decode := func(field string) []byte {
		t.Helper()
		data, err := base64.RawURLEncoding.DecodeString(field)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	var counts []uint32
	rpHash := sha256.Sum256([]byte("example.test"))
	for _, result := range results {
		authData := decode(result.AuthenticatorData)
		clientData := decode(result.ClientDataJSON)
		if len(authData) != 37 || string(authData[:32]) != string(rpHash[:]) ||
			authData[32] != 5 || result.ID != id || result.UserHandle != "dXNlcg" ||
			string(clientData) != `{"type":"webauthn.get","challenge":"YQ","origin":"https://example.test","crossOrigin":false}` {
			t.Fatal("invalid assertion data")
		}
		counts = append(counts, binary.BigEndian.Uint32(authData[33:]))
		clientHash := sha256.Sum256(clientData)
		digest := sha256.Sum256(append(authData, clientHash[:]...))
		if !ecdsa.VerifyASN1(&key.PublicKey, digest[:], decode(result.Signature)) {
			t.Fatal("invalid assertion signature")
		}
	}
	slices.Sort(counts)
	if !slices.Equal(counts, []uint32{42, 43, 44, 45, 46, 47, 48, 49}) {
		t.Fatalf("unexpected counters %v", counts)
	}
	exported, err := registry.ExportPlaywright()
	if err != nil {
		t.Fatal(err)
	}
	if len(exported) != 1 || exported[0].SignCount == nil || *exported[0].SignCount != 49 {
		t.Fatal("snapshot lost the current assertion counter")
	}
	encoded, err := json.Marshal(exported[0])
	if err != nil {
		t.Fatal(err)
	}
	restored, err := ParsePlaywright([]json.RawMessage{encoded})
	if err != nil {
		t.Fatal(err)
	}
	next, err := restored.Assert("example.test", "https://example.test", "YQ", []string{id})
	if err != nil || binary.BigEndian.Uint32(decode(next.AuthenticatorData)[33:]) != 50 {
		t.Fatal("restored credential did not advance the exported counter")
	}
}
