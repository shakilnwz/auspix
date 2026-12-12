//go:build webserve

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerateQRVersionsAndGeometry(t *testing.T) {
	cases := []struct {
		name     string
		payload  string
		wantSize int
	}{
		{"v1", "http://10.0.0.1", 21},
		{"v2", "http://192.168.1.2/#pin=123456", 25},
		{"v3", "http://192.168.100.123:48211/#pin=482913", 29},
		{"v4", "http://auspix-desktop-host.local:48211/#pin=482913&extra=01234567890123456789", 33},
		{"v5", strings.Repeat("a", 95), 37},
		{"v6", strings.Repeat("b", 134), 41},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := GenerateQR(tc.payload)
			if err != nil {
				t.Fatalf("GenerateQR(%q) failed: %v", tc.payload, err)
			}
			if len(rows) != tc.wantSize {
				t.Fatalf("got size %d, want %d", len(rows), tc.wantSize)
			}
			for r, row := range rows {
				if len(row) != tc.wantSize {
					t.Fatalf("row %d length = %d, want %d", r, len(row), tc.wantSize)
				}
				for c := 0; c < len(row); c++ {
					if row[c] != '0' && row[c] != '1' {
						t.Fatalf("unexpected char %q at (%d,%d)", row[c], r, c)
					}
				}
			}

			// Check 3 finder pattern centers are dark and 1-module separators are light.
			n := tc.wantSize
			if rows[3][3] != '1' || rows[3][n-4] != '1' || rows[n-4][3] != '1' {
				t.Fatal("finder center module not dark")
			}
			for i := 0; i < 8; i++ {
				if rows[7][i] != '0' || rows[i][7] != '0' {
					t.Fatalf("top-left separator not light at i=%d", i)
				}
			}

			// Check timing patterns on row 6 / col 6.
			for i := 8; i < n-8; i++ {
				want := byte('0')
				if i%2 == 0 {
					want = '1'
				}
				if rows[6][i] != want || rows[i][6] != want {
					t.Fatalf("timing pattern mismatch at i=%d", i)
				}
			}

			// Check dark module at (n-8, 8).
			if rows[n-8][8] != '1' {
				t.Fatal("fixed dark module is not dark")
			}

			// Check that both copies of format information match bit-for-bit.
			copy1 := [15]byte{
				rows[8][0], rows[8][1], rows[8][2], rows[8][3], rows[8][4], rows[8][5], rows[8][7], rows[8][8],
				rows[7][8], rows[5][8], rows[4][8], rows[3][8], rows[2][8], rows[1][8], rows[0][8],
			}
			copy2 := [15]byte{
				rows[n-1][8], rows[n-2][8], rows[n-3][8], rows[n-4][8], rows[n-5][8], rows[n-6][8], rows[n-7][8], rows[8][n-8],
				rows[8][n-7], rows[8][n-6], rows[8][n-5], rows[8][n-4], rows[8][n-3], rows[8][n-2], rows[8][n-1],
			}
			if copy1 != copy2 {
				t.Fatalf("format info copies differ: %s vs %s", copy1, copy2)
			}
		})
	}
}

func TestReedSolomonSyndromeZero(t *testing.T) {
	spec := qrVersionsL[5] // Version 6: 2 blocks of 68 data + 18 ECC
	data := encodeBytePayload([]byte(strings.Repeat("x", 120)), spec)
	blockSize := spec.dataCodewords / spec.numBlocks
	for b := 0; b < spec.numBlocks; b++ {
		block := data[b*blockSize : (b+1)*blockSize]
		ecc := rsComputeECC(block, spec.eccPerBlock)
		if len(ecc) != spec.eccPerBlock {
			t.Fatalf("unexpected ecc len %d", len(ecc))
		}
		combined := append(append([]byte(nil), block...), ecc...)
		for i := 0; i < spec.eccPerBlock; i++ {
			root := gfExp[i]
			val := byte(0)
			for _, coeff := range combined {
				val = gfMul(val, root) ^ coeff
			}
			if val != 0 {
				t.Fatalf("block %d syndrome at alpha^%d = %d, want 0", b, i, val)
			}
		}
	}
}

func TestGenerateQRErrorsAndRender(t *testing.T) {
	if _, err := GenerateQR(""); err == nil {
		t.Fatal("expected error for empty payload")
	}
	if _, err := GenerateQR(strings.Repeat("a", 135)); err == nil {
		t.Fatal("expected error for oversized payload")
	}
	if got := RenderQRUnicode(nil); got != "" {
		t.Fatalf("expected empty render for nil rows, got %q", got)
	}

	rows, err := GenerateQR("http://192.168.0.10:48211/#pin=482913")
	if err != nil {
		t.Fatalf("GenerateQR failed: %v", err)
	}
	ascii := RenderQRUnicode(rows)
	lines := strings.Split(strings.TrimSuffix(ascii, "\n"), "\n")
	if len(lines) == 0 {
		t.Fatal("RenderQRUnicode returned no lines")
	}
	wantRunes := len(rows) + 4
	for i, line := range lines {
		if len([]rune(line)) != wantRunes {
			t.Fatalf("line %d rune width = %d, want %d", i, len([]rune(line)), wantRunes)
		}
	}
}

func TestGenerateQRDecodableWithZbarIfPresent(t *testing.T) {
	if _, err := exec.LookPath("zbarimg"); err != nil {
		t.Skip("zbarimg not installed")
	}

	payloads := []string{
		"http://10.0.0.1",
		"http://192.168.100.123:48211/#pin=482913",
		strings.Repeat("Q", 134),
	}

	for _, payload := range payloads {
		rows, err := GenerateQR(payload)
		if err != nil {
			t.Fatalf("GenerateQR(%q) failed: %v", payload, err)
		}

		// Render scaled PBM (4px/module + 4-module white quiet zone) into t.TempDir().
		const scale = 4
		const quiet = 4
		n := len(rows)
		imgSize := (n + quiet*2) * scale
		var pbm strings.Builder
		fmt.Fprintf(&pbm, "P1\n%d %d\n", imgSize, imgSize)
		for py := 0; py < imgSize; py++ {
			mr := py/scale - quiet
			for px := 0; px < imgSize; px++ {
				mc := px/scale - quiet
				if mr >= 0 && mr < n && mc >= 0 && mc < n && rows[mr][mc] == '1' {
					pbm.WriteString("1 ")
				} else {
					pbm.WriteString("0 ")
				}
			}
			pbm.WriteByte('\n')
		}

		pbmPath := filepath.Join(t.TempDir(), "qr.pbm")
		if err := os.WriteFile(pbmPath, []byte(pbm.String()), 0o600); err != nil {
			t.Fatalf("write pbm: %v", err)
		}
		out, err := exec.Command("zbarimg", "-q", "--raw", pbmPath).CombinedOutput()
		if err != nil {
			t.Fatalf("zbarimg failed for %q: %v (%s)", payload, err, string(out))
		}
		got := strings.TrimSpace(string(out))
		if got != payload {
			t.Fatalf("zbarimg decoded %q, want %q", got, payload)
		}
	}
}
