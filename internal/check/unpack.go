package check

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"io"
	"slices"
	"strconv"
	"strings"
)

// unpackedLimit is the most that the binary files of one patch may hold together.
const unpackedLimit = 512 << 20

// Fills says whether a patch that is small makes git write gigabytes: binary files packed very well, and copies of files,
// which herdctrl never sends. No line of a text file starts like these, because it has a sign before it.
func Fills(patch []byte) bool {
	total := uint64(0)
	add := func(size uint64) bool {
		total += min(size, unpackedLimit+1)
		return total <= unpackedLimit
	}
	for rest := patch; len(rest) > 0; {
		line, after, _ := bytes.Cut(rest, []byte("\n"))
		rest = after
		kind, size, _ := bytes.Cut(line, []byte(" "))
		switch string(kind) {
		case "copy":
			return true
		case "literal", "delta":
			n, err := strconv.ParseUint(string(bytes.TrimSpace(size)), 10, 64) // the whole number, as git reads it
			if err != nil || !add(n) {
				return true
			}
			if string(kind) == "delta" {
				if n, ok := deltaMakes(rest); !ok || !add(n) {
					return true
				}
			}
		}
	}
	return false
}

const gitDigits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz!#$%&()*+-;<=>?@^_`{|}~"

// deltaMakes reads from the start of a packed delta how large the file is that it makes, its second number. Each line says
// first how many bytes it holds, and then has five digits for every four of them.
func deltaMakes(lines []byte) (uint64, bool) {
	var packed []byte
	for line := range bytes.Lines(lines) {
		line = bytes.TrimRight(line, "\r\n")
		if len(line) == 0 || len(packed) > 4<<10 {
			break
		}
		holds := int(line[0]) - 'A' + 1
		if line[0] >= 'a' {
			holds = int(line[0]) - 'a' + 27
		}
		var part []byte
		for five := range slices.Chunk(line[1:], 5) {
			v := uint32(0)
			for _, digit := range five {
				v = v*85 + uint32(strings.IndexByte(gitDigits, digit))
			}
			part = binary.BigEndian.AppendUint32(part, v)
		}
		if holds < 1 || holds > len(part) {
			return 0, false
		}
		packed = append(packed, part[:holds]...)
	}
	z, err := zlib.NewReader(bytes.NewReader(packed))
	if err != nil {
		return 0, false
	}
	head, _ := io.ReadAll(io.LimitReader(z, 2*binary.MaxVarintLen64))
	_, first := binary.Uvarint(head)
	if first <= 0 {
		return 0, false
	}
	size, second := binary.Uvarint(head[first:])
	return size, second > 0
}
