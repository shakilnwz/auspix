//go:build webserve

package main

import (
	"errors"
	"fmt"
	"strings"
)

// qrVersionSpec defines ECC Level L layout parameters for ISO/IEC 18004 Versions 1-6.
type qrVersionSpec struct {
	version        int
	size           int
	dataCodewords  int
	eccPerBlock    int
	numBlocks      int
	maxBytePayload int
}

var qrVersionsL = []qrVersionSpec{
	{version: 1, size: 21, dataCodewords: 19, eccPerBlock: 7, numBlocks: 1, maxBytePayload: 17},
	{version: 2, size: 25, dataCodewords: 34, eccPerBlock: 10, numBlocks: 1, maxBytePayload: 32},
	{version: 3, size: 29, dataCodewords: 55, eccPerBlock: 15, numBlocks: 1, maxBytePayload: 53},
	{version: 4, size: 33, dataCodewords: 80, eccPerBlock: 20, numBlocks: 1, maxBytePayload: 78},
	{version: 5, size: 37, dataCodewords: 108, eccPerBlock: 26, numBlocks: 1, maxBytePayload: 106},
	{version: 6, size: 41, dataCodewords: 136, eccPerBlock: 18, numBlocks: 2, maxBytePayload: 134},
}

var (
	gfExp [512]byte
	gfLog [256]byte
)

func init() {
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = byte(x)
		gfLog[x] = byte(i)
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11d
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
}

func gfMul(a, b byte) byte {
	if a == 0 || b == 0 {
		return 0
	}
	return gfExp[int(gfLog[a])+int(gfLog[b])]
}

func rsGeneratorPoly(degree int) []byte {
	gen := make([]byte, degree+1)
	gen[0] = 1
	for i := 0; i < degree; i++ {
		root := gfExp[i]
		// Multiply existing polynomial by (x - alpha^i), keeping leading term first.
		for j := i + 1; j >= 1; j-- {
			gen[j] = gen[j] ^ gfMul(gen[j-1], root)
		}
	}
	return gen
}

func rsComputeECC(data []byte, eccLen int) []byte {
	gen := rsGeneratorPoly(eccLen)
	rem := make([]byte, eccLen)
	for _, b := range data {
		factor := b ^ rem[0]
		copy(rem, rem[1:])
		rem[eccLen-1] = 0
		if factor != 0 {
			for i := 0; i < eccLen; i++ {
				rem[i] ^= gfMul(gen[i+1], factor)
			}
		}
	}
	return rem
}

func selectQRVersion(payloadLen int) (qrVersionSpec, error) {
	for _, spec := range qrVersionsL {
		if payloadLen <= spec.maxBytePayload {
			return spec, nil
		}
	}
	return qrVersionSpec{}, fmt.Errorf("QR payload too long (%d bytes, max %d)", payloadLen, qrVersionsL[len(qrVersionsL)-1].maxBytePayload)
}

func encodeBytePayload(raw []byte, spec qrVersionSpec) []byte {
	bits := make([]byte, 0, spec.dataCodewords*8)
	appendBits := func(val, count int) {
		for i := count - 1; i >= 0; i-- {
			bits = append(bits, byte((val>>i)&1))
		}
	}

	// Byte mode indicator (0100) + 8-bit character count (Versions 1-9).
	appendBits(0b0100, 4)
	appendBits(len(raw), 8)
	for _, b := range raw {
		appendBits(int(b), 8)
	}

	capacityBits := spec.dataCodewords * 8
	termLen := capacityBits - len(bits)
	if termLen > 4 {
		termLen = 4
	}
	appendBits(0, termLen)
	for len(bits)%8 != 0 {
		bits = append(bits, 0)
	}

	codewords := make([]byte, 0, spec.dataCodewords)
	for i := 0; i < len(bits); i += 8 {
		var cw byte
		for b := 0; b < 8; b++ {
			cw = (cw << 1) | bits[i+b]
		}
		codewords = append(codewords, cw)
	}

	padBytes := [2]byte{0xec, 0x11}
	for i := 0; len(codewords) < spec.dataCodewords; i++ {
		codewords = append(codewords, padBytes[i%2])
	}
	return codewords
}

func interleaveCodewords(dataCodewords []byte, spec qrVersionSpec) []byte {
	blockSize := spec.dataCodewords / spec.numBlocks
	blocks := make([][]byte, spec.numBlocks)
	eccBlocks := make([][]byte, spec.numBlocks)
	for b := 0; b < spec.numBlocks; b++ {
		start := b * blockSize
		blocks[b] = dataCodewords[start : start+blockSize]
		eccBlocks[b] = rsComputeECC(blocks[b], spec.eccPerBlock)
	}

	totalCodewords := spec.dataCodewords + spec.numBlocks*spec.eccPerBlock
	out := make([]byte, 0, totalCodewords)
	for i := 0; i < blockSize; i++ {
		for b := 0; b < spec.numBlocks; b++ {
			out = append(out, blocks[b][i])
		}
	}
	for i := 0; i < spec.eccPerBlock; i++ {
		for b := 0; b < spec.numBlocks; b++ {
			out = append(out, eccBlocks[b][i])
		}
	}
	return out
}

type qrMatrix struct {
	size       int
	modules    [][]bool
	isFunction [][]bool
}

func newQRMatrix(size int) *qrMatrix {
	modules := make([][]bool, size)
	isFunction := make([][]bool, size)
	for i := 0; i < size; i++ {
		modules[i] = make([]bool, size)
		isFunction[i] = make([]bool, size)
	}
	return &qrMatrix{size: size, modules: modules, isFunction: isFunction}
}

func (m *qrMatrix) setFunction(r, c int, dark bool) {
	m.modules[r][c] = dark
	m.isFunction[r][c] = true
}

func (m *qrMatrix) drawFinder(top, left int) {
	// Reserve 1-module white separator around the 7x7 finder.
	for dr := -1; dr <= 7; dr++ {
		for dc := -1; dc <= 7; dc++ {
			r, c := top+dr, left+dc
			if r >= 0 && r < m.size && c >= 0 && c < m.size {
				m.setFunction(r, c, false)
			}
		}
	}
	for dr := 0; dr < 7; dr++ {
		for dc := 0; dc < 7; dc++ {
			dist := absInt(dr-3)
			if dcDist := absInt(dc-3); dcDist > dist {
				dist = dcDist
			}
			m.setFunction(top+dr, left+dc, dist != 2)
		}
	}
}

func (m *qrMatrix) drawAlignment(centerR, centerC int) {
	for dr := -2; dr <= 2; dr++ {
		for dc := -2; dc <= 2; dc++ {
			dist := absInt(dr)
			if dcDist := absInt(dc); dcDist > dist {
				dist = dcDist
			}
			m.setFunction(centerR+dr, centerC+dc, dist != 1)
		}
	}
}

func (m *qrMatrix) drawFunctionPatterns(version int) {
	m.drawFinder(0, 0)
	m.drawFinder(0, m.size-7)
	m.drawFinder(m.size-7, 0)

	// Timing patterns on row 6 and column 6.
	for i := 8; i < m.size-8; i++ {
		dark := i%2 == 0
		m.setFunction(6, i, dark)
		m.setFunction(i, 6, dark)
	}

	// Single alignment pattern for Versions 2-6 at (size-7, size-7).
	if version >= 2 {
		m.drawAlignment(m.size-7, m.size-7)
	}

	// Fixed dark module at (4*version + 9, 8) = (size - 8, 8).
	m.setFunction(m.size-8, 8, true)

	// Reserve format info cells (values filled once best mask is chosen).
	m.drawFormatBits(0)
}

func (m *qrMatrix) drawFormatBits(mask int) {
	// ECC Level L indicator = 01.
	data := (0b01 << 3) | (mask & 0b111)
	rem := data << 10
	for i := 14; i >= 10; i-- {
		if (rem>>i)&1 != 0 {
			rem ^= 0x537 << (i - 10)
		}
	}
	format := ((data << 10) | rem) ^ 0x5412

	// ISO 18004 places MSB (bit 14) at (8,0)/(size-1,8) and LSB (bit 0) at (0,8)/(8,size-1).
	for i := 0; i <= 5; i++ {
		bit := ((format >> (14 - i)) & 1) != 0
		m.setFunction(8, i, bit)
		m.setFunction(m.size-1-i, 8, bit)
	}
	bit8 := ((format >> 8) & 1) != 0
	m.setFunction(8, 7, bit8)
	m.setFunction(m.size-7, 8, bit8)

	bit7 := ((format >> 7) & 1) != 0
	m.setFunction(8, 8, bit7)
	m.setFunction(8, m.size-8, bit7)

	bit6 := ((format >> 6) & 1) != 0
	m.setFunction(7, 8, bit6)
	m.setFunction(8, m.size-7, bit6)

	for i := 0; i < 6; i++ {
		bit := ((format >> (5 - i)) & 1) != 0
		m.setFunction(5-i, 8, bit)
		m.setFunction(8, m.size-6+i, bit)
	}
}

func (m *qrMatrix) drawCodewords(codewords []byte) {
	bitIdx := 0
	totalBits := len(codewords) * 8

	for right := m.size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < m.size; vert++ {
			for dx := 0; dx < 2; dx++ {
				col := right - dx
				upward := ((right + 1) & 2) == 0
				row := vert
				if upward {
					row = m.size - 1 - vert
				}
				if m.isFunction[row][col] {
					continue
				}
				dark := false
				if bitIdx < totalBits {
					cw := codewords[bitIdx>>3]
					dark = ((cw >> (7 - (bitIdx & 7))) & 1) != 0
					bitIdx++
				}
				m.modules[row][col] = dark
			}
		}
	}
}

func maskBit(mask, r, c int) bool {
	switch mask {
	case 0:
		return (r+c)%2 == 0
	case 1:
		return r%2 == 0
	case 2:
		return c%3 == 0
	case 3:
		return (r+c)%3 == 0
	case 4:
		return (r/2+c/3)%2 == 0
	case 5:
		return (r*c)%2+(r*c)%3 == 0
	case 6:
		return ((r*c)%2+(r*c)%3)%2 == 0
	case 7:
		return ((r+c)%2+(r*c)%3)%2 == 0
	default:
		return false
	}
}

func (m *qrMatrix) applyMask(mask int) {
	for r := 0; r < m.size; r++ {
		for c := 0; c < m.size; c++ {
			if !m.isFunction[r][c] && maskBit(mask, r, c) {
				m.modules[r][c] = !m.modules[r][c]
			}
		}
	}
}

func (m *qrMatrix) penaltyScore() int {
	score := 0

	// Rule 1: 5+ consecutive same-color modules in rows and columns.
	for r := 0; r < m.size; r++ {
		runColor := false
		runLen := 0
		for c := 0; c < m.size; c++ {
			if m.modules[r][c] == runColor {
				runLen++
			} else {
				if runLen >= 5 {
					score += 3 + (runLen - 5)
				}
				runColor = m.modules[r][c]
				runLen = 1
			}
		}
		if runLen >= 5 {
			score += 3 + (runLen - 5)
		}
	}
	for c := 0; c < m.size; c++ {
		runColor := false
		runLen := 0
		for r := 0; r < m.size; r++ {
			if m.modules[r][c] == runColor {
				runLen++
			} else {
				if runLen >= 5 {
					score += 3 + (runLen - 5)
				}
				runColor = m.modules[r][c]
				runLen = 1
			}
		}
		if runLen >= 5 {
			score += 3 + (runLen - 5)
		}
	}

	// Rule 2: 2x2 blocks of same color.
	for r := 0; r < m.size-1; r++ {
		for c := 0; c < m.size-1; c++ {
			col := m.modules[r][c]
			if m.modules[r][c+1] == col && m.modules[r+1][c] == col && m.modules[r+1][c+1] == col {
				score += 3
			}
		}
	}

	// Rule 3: finder-like 1:1:3:1:1 patterns with 4-module light padding on either side.
	scoreFinderRuns := func(get func(i int) bool) int {
		pts := 0
		for i := 0; i <= m.size-11; i++ {
			// Match 10111010000 or 00001011101.
			if get(i) && !get(i+1) && get(i+2) && get(i+3) && get(i+4) && !get(i+5) && get(i+6) &&
				!get(i+7) && !get(i+8) && !get(i+9) && !get(i+10) {
				pts += 40
			}
			if !get(i) && !get(i+1) && !get(i+2) && !get(i+3) &&
				get(i+4) && !get(i+5) && get(i+6) && get(i+7) && get(i+8) && !get(i+9) && get(i+10) {
				pts += 40
			}
		}
		return pts
	}
	for r := 0; r < m.size; r++ {
		score += scoreFinderRuns(func(c int) bool { return m.modules[r][c] })
	}
	for c := 0; c < m.size; c++ {
		score += scoreFinderRuns(func(r int) bool { return m.modules[r][c] })
	}

	// Rule 4: balance of dark modules vs 50%.
	darkCount := 0
	for r := 0; r < m.size; r++ {
		for c := 0; c < m.size; c++ {
			if m.modules[r][c] {
				darkCount++
			}
		}
	}
	total := m.size * m.size
	k := absInt(darkCount*20-total*10) / total
	score += k * 10

	return score
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// GenerateQR encodes data as a QR Code (Byte mode, ECC Level L, Versions 1-6) and returns
// N rows of "0"/"1" strings ("1" = dark module).
func GenerateQR(data string) ([]string, error) {
	if data == "" {
		return nil, errors.New("QR payload is empty")
	}
	raw := []byte(data)
	spec, err := selectQRVersion(len(raw))
	if err != nil {
		return nil, err
	}

	dataCodewords := encodeBytePayload(raw, spec)
	stream := interleaveCodewords(dataCodewords, spec)

	m := newQRMatrix(spec.size)
	m.drawFunctionPatterns(spec.version)
	m.drawCodewords(stream)

	bestMask := 0
	bestScore := int(^uint(0) >> 1)
	for mask := 0; mask < 8; mask++ {
		m.applyMask(mask)
		m.drawFormatBits(mask)
		score := m.penaltyScore()
		if score < bestScore {
			bestScore = score
			bestMask = mask
		}
		m.applyMask(mask)
	}

	m.applyMask(bestMask)
	m.drawFormatBits(bestMask)

	rows := make([]string, spec.size)
	for r := 0; r < spec.size; r++ {
		var b strings.Builder
		b.Grow(spec.size)
		for c := 0; c < spec.size; c++ {
			if m.modules[r][c] {
				b.WriteByte('1')
			} else {
				b.WriteByte('0')
			}
		}
		rows[r] = b.String()
	}
	return rows, nil
}

// RenderQRUnicode renders a QR matrix using half-block Unicode characters with a 2-module light quiet zone.
func RenderQRUnicode(rows []string) string {
	if len(rows) == 0 {
		return ""
	}
	const quiet = 2
	n := len(rows)
	total := n + quiet*2

	isDark := func(r, c int) bool {
		mr := r - quiet
		mc := c - quiet
		if mr < 0 || mr >= n || mc < 0 || mc >= len(rows[mr]) {
			return false
		}
		return rows[mr][mc] == '1'
	}

	// Use white-on-black cell mapping so dark modules stay visible on dark terminal backgrounds:
	// light module = filled block (white foreground), dark module = space (dark background).
	var out strings.Builder
	for r := 0; r < total; r += 2 {
		for c := 0; c < total; c++ {
			topLight := !isDark(r, c)
			botLight := true
			if r+1 < total {
				botLight = !isDark(r+1, c)
			}
			switch {
			case topLight && botLight:
				out.WriteRune('█')
			case topLight && !botLight:
				out.WriteRune('▀')
			case !topLight && botLight:
				out.WriteRune('▄')
			default:
				out.WriteByte(' ')
			}
		}
		out.WriteByte('\n')
	}
	return out.String()
}
