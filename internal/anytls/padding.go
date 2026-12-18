package anytls

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The scheme clients ship with; serving it unchanged means no update frame on a fresh client.
const defaultPaddingScheme = "stop=8\n" +
	"0=30-30\n" +
	"1=100-400\n" +
	"2=400-500,c,500-1000,c,500-1000,c,500-1000,c,500-1000\n" +
	"3=9-9,500-1000\n" +
	"4=500-1000\n" +
	"5=500-1000\n" +
	"6=500-1000\n" +
	"7=500-1000"

type paddingScheme struct {
	raw []byte
	md5 string
}

// ParsePaddingScheme validates the text an operator typed; empty selects the default.
func ParsePaddingScheme(text string) error {
	_, err := parsePaddingScheme(text)
	return err
}

func parsePaddingScheme(text string) (paddingScheme, error) {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		text = defaultPaddingScheme
	}
	if len(text) > maxFrameData {
		return paddingScheme{}, fmt.Errorf("anytls: padding scheme is longer than one frame (%d bytes)", maxFrameData)
	}
	hasStop := false
	for _, line := range strings.Split(text, "\n") {
		key, value, found := strings.Cut(line, "=")
		if !found {
			return paddingScheme{}, fmt.Errorf("anytls: padding scheme line %q is not key=value", line)
		}
		if key == "stop" {
			if _, ok := packetCount(value); !ok {
				return paddingScheme{}, fmt.Errorf("anytls: padding scheme stop %q is not a packet count", value)
			}
			hasStop = true
			continue
		}
		if _, ok := packetCount(key); !ok {
			return paddingScheme{}, fmt.Errorf("anytls: padding scheme key %q is not a packet index", key)
		}
		for _, part := range strings.Split(value, ",") {
			if part != "c" && !validSizeRange(part) {
				return paddingScheme{}, fmt.Errorf("anytls: padding scheme size %q is not min-max of at most %d", part, maxFrameData)
			}
		}
	}
	if !hasStop {
		return paddingScheme{}, errors.New("anytls: padding scheme has no stop line")
	}
	sum := md5.Sum([]byte(text))
	return paddingScheme{raw: []byte(text), md5: hex.EncodeToString(sum[:])}, nil
}

// Clients write padding0 and a padding frame's length as uint16, so a larger size desyncs them.
func validSizeRange(part string) bool {
	low, high, found := strings.Cut(part, "-")
	if !found {
		return false
	}
	minimum, okLow := packetCount(low)
	maximum, okHigh := packetCount(high)
	return okLow && okHigh && maximum >= minimum && maximum <= maxFrameData
}

// packetCount accepts plain digits only; Atoi alone would also take a sign.
func packetCount(text string) (int, bool) {
	if text == "" || strings.Trim(text, "0123456789") != "" {
		return 0, false
	}
	value, err := strconv.Atoi(text)
	return value, err == nil
}
