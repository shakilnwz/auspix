package main

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestUnifiedBuildWebSupport(t *testing.T) {
	paths := tempPaths(t)

	if !webServeSupported {
		t.Fatal("expected unified build to have webServeSupported == true")
	}

	b, err := json.Marshal(scanResult{WebSupported: webServeSupported})
	if err != nil {
		t.Fatalf("marshal scanResult: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("unmarshal scanResult: %v", err)
	}
	if decoded["webSupported"] != true {
		t.Fatalf("webSupported = %v, want true", decoded["webSupported"])
	}

	if code := cmdServe(paths, []string{"--pin", "bad"}); code != 1 {
		t.Fatalf("cmdServe invalid pin exit code = %d, want 1", code)
	}

	oldStderr := os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stderr = w
	printUsage()
	_ = w.Close()
	os.Stderr = oldStderr

	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r)
	_ = r.Close()
	if !bytes.Contains(buf.Bytes(), []byte("auspix serve")) {
		t.Fatalf("expected printUsage to contain 'auspix serve', got:\n%s", buf.String())
	}
}
