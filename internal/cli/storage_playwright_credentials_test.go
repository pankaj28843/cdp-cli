package cli_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/pankaj28843/cdp-cli/internal/cli"
)

func TestPlaywrightCredentialImportPreview(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	publicDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	privateKey := encode(privateDER)
	record := map[string]any{
		"id": encode([]byte("fixture id")), "rpId": "example.test",
		"userHandle": encode([]byte("fixture user")), "signCount": 41,
		"privateKey": privateKey, "publicKey": encode(publicDER),
	}
	mismatchedKey := maps.Clone(record)
	mismatchedKey["publicKey"] = encode([]byte("not the corresponding SPKI"))

	for _, test := range []struct {
		name    string
		records []map[string]any
		apply   bool
		want    int
	}{
		{"valid", []map[string]any{record}, false, cli.ExitOK},
		{"duplicate", []map[string]any{record, record}, false, cli.ExitUsage},
		{"missing fields", []map[string]any{{"privateKey": privateKey}}, false, cli.ExitUsage},
		{"mismatched key", []map[string]any{mismatchedKey}, false, cli.ExitUsage},
		{"apply rejects malformed credentials before browser startup", []map[string]any{mismatchedKey}, true, cli.ExitUsage},
	} {
		t.Run(test.name, func(t *testing.T) {
			data, err := json.Marshal(map[string]any{"cookies": []any{}, "origins": []any{}, "credentials": test.records})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "state.json")
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			args := []string{"storage", "import", "--new-context", "--from", path, "--json"}
			if test.apply {
				args = append(args, "--apply")
			}
			code := cli.Execute(context.Background(), args, &stdout, &stderr, cli.BuildInfo{})
			if bytes.Contains(stdout.Bytes(), []byte(privateKey)) || bytes.Contains(stderr.Bytes(), []byte(privateKey)) {
				t.Fatal("credential preview disclosed private key material")
			}
			if code != test.want {
				t.Fatalf("preview exit = %d, want %d", code, test.want)
			}
		})
	}
}
