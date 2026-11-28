package firefox

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestExtensionProofLive(t *testing.T) {
	driver := os.Getenv("CDP_PROBE_GECKODRIVER")
	if driver == "" {
		t.Skip("set CDP_PROBE_GECKODRIVER to run isolated Firefox proof")
	}
	root := t.TempDir()
	extension := filepath.Join(root, "extension")
	if err := os.Mkdir(extension, 0700); err != nil {
		t.Fatal(err)
	}
	for name, source := range map[string]string{
		"manifest.json": `{"manifest_version":3,"name":"Firefox proof","version":"1.0","browser_specific_settings":{"gecko":{"id":"cdp-proof@example.invalid"}},"permissions":["activeTab","scripting"],"action":{},"background":{"scripts":["background.js"]}}`,
		"background.js": `browser.action.onClicked.addListener(tab => browser.scripting.executeScript({target:{tabId:tab.id},func:() => {
			document.querySelector('#proof').dataset.activated = 'yes';
			console.log('cdp-firefox-active-tab-proof');
		}}));`,
	} {
		if err := os.WriteFile(filepath.Join(extension, name), []byte(source), 0600); err != nil {
			t.Fatal(err)
		}
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<title>Firefox proof</title><main id='proof'>Synthetic fixture</main>")
	}))
	defer site.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	request := ExtensionProofRequest{
		Geckodriver: driver, Firefox: os.Getenv("CDP_PROBE_FIREFOX"), Extension: extension,
		URL: site.URL, Expect: "document.querySelector('#proof').dataset.activated === 'yes'",
		Console: "cdp-firefox-active-tab-proof", Screenshot: filepath.Join(root, "proof.png"),
	}
	var result ExtensionProofResult
	var err error
	if binary := os.Getenv("CDP_PROBE_BINARY"); binary != "" {
		command := exec.CommandContext(ctx, binary, "browser", "firefox-extension-proof",
			"--geckodriver", driver, "--firefox", request.Firefox, "--extension", extension,
			"--url", request.URL, "--expect", request.Expect, "--console", request.Console,
			"--screenshot", request.Screenshot, "--json")
		runtimeTemp := t.TempDir()
		command.Env = append(os.Environ(), "TMPDIR="+runtimeTemp)
		output, runErr := command.CombinedOutput()
		if runErr != nil {
			t.Fatalf("installed Firefox proof failed: %v: %s", runErr, output)
		}
		profiles, globErr := filepath.Glob(filepath.Join(runtimeTemp, "cdp-firefox-*"))
		if globErr != nil || len(profiles) != 0 {
			t.Fatalf("temporary Firefox profile remained after proof: %v, %v", profiles, globErr)
		}
		err = json.Unmarshal(output, &result)
	} else {
		result, err = ProveExtension(ctx, request)
	}
	if err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.ExtensionID != "cdp-proof@example.invalid" ||
		!result.NativeActionVerified || !result.ConsoleMatched || !result.ExtensionRemoved {
		t.Fatalf("incomplete Firefox proof: %+v", result)
	}
	info, err := os.Stat(request.Screenshot)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("screenshot must be owner-only: %v, %v", info, err)
	}
	image, err := os.ReadFile(request.Screenshot)
	if err != nil || !bytes.HasPrefix(image, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("screenshot must contain the exported PNG: %v", err)
	}
}
