package main

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestBuildVariantWebSupport(t *testing.T) {
	paths := tempPaths(t)

	// Verify scanResult JSON encodes webSupported consistently with the active build tag.
	b, err := json.Marshal(scanResult{WebSupported: webServeSupported})
	if err != nil {
		t.Fatalf("marshal scanResult: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("unmarshal scanResult: %v", err)
	}
	if decoded["webSupported"] != webServeSupported {
		t.Fatalf("webSupported = %v, want %v", decoded["webSupported"], webServeSupported)
	}

	// Verify lean builds reject serve/RunWebDaemon gracefully with a clear state error.
	if !webServeSupported {
		if code := cmdServe(paths, nil); code != 1 {
			t.Fatalf("lean cmdServe exit code = %d, want 1", code)
		}
		if code := RunWebDaemon(paths, "123456", DefaultWebPort); code != 1 {
			t.Fatalf("lean RunWebDaemon exit code = %d, want 1", code)
		}
		st := ReadState(paths)
		if st.Status != StatusError || !bytes.Contains([]byte(st.Error), []byte("--webserve")) {
			t.Fatalf("expected lean RunWebDaemon error mentioning --webserve, got: %+v", st)
		}
	} else {
		if code := cmdServe(paths, []string{"--pin", "bad"}); code != 1 {
			t.Fatalf("webserve cmdServe invalid pin exit code = %d, want 1", code)
		}
	}

	// Verify printUsage returns cleanly in both variants (no panic, valid stderr output).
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
	hasServe := bytes.Contains(buf.Bytes(), []byte("auspix serve"))
	if hasServe != webServeSupported {
		t.Fatalf("printUsage contains 'auspix serve' = %v, want %v", hasServe, webServeSupported)
	}
}
