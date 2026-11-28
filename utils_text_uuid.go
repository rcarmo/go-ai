package goai

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"sync"
	"time"
)

// ContentText extracts and joins text blocks from message content.
func ContentText(content interface{}, separators ...string) string {
	separator := "\n"
	if len(separators) > 0 {
		separator = separators[0]
	}
	switch v := content.(type) {
	case string:
		return v
	case []ContentBlock:
		return contentBlocksText(v, separator)
	case []*ContentBlock:
		blocks := make([]ContentBlock, 0, len(v))
		for _, block := range v {
			if block != nil {
				blocks = append(blocks, *block)
			}
		}
		return contentBlocksText(blocks, separator)
	default:
		return ""
	}
}

func contentBlocksText(blocks []ContentBlock, separator string) string {
	var out strings.Builder
	seen := false
	for _, block := range blocks {
		if block.Type != "text" {
			continue
		}
		if seen {
			out.WriteString(separator)
		}
		seen = true
		out.WriteString(block.Text)
	}
	return out.String()
}

var uuidV7State = struct {
	sync.Mutex
	lastTimestamp       int64
	sequence            uint64
	sequenceInitialized bool
	now                 func() int64
	random              func([]byte) error
}{
	lastTimestamp: -1,
	now:           func() int64 { return time.Now().UnixMilli() },
	random: func(dst []byte) error {
		_, err := rand.Read(dst)
		return err
	},
}

// UUIDv7 generates a time-ordered RFC 9562 UUIDv7 string.
// If timestampMs is provided, it is used as the UUID timestamp; otherwise the
// current time is used. Monotonic sequencing is retained for equal/regressing
// timestamps.
func UUIDv7(timestampMs ...int64) string {
	var random [16]byte
	if err := uuidV7State.random(random[:]); err != nil {
		now := time.Now().UnixNano()
		for i := range random {
			random[i] = byte(now >> (uint(i%8) * 8))
		}
	}
	explicitTimestamp := len(timestampMs) > 0
	timestamp := uuidV7State.now()
	if explicitTimestamp {
		timestamp = timestampMs[0]
	}
	if timestamp < 0 || timestamp > 0xffffffffffff {
		panic("UUIDv7 timestamp must be an integer between 0 and 281474976710655")
	}

	uuidV7State.Lock()
	const maxSequence = uint64(1<<41 - 1)
	if !uuidV7State.sequenceInitialized {
		uuidV7State.sequence = uint64(random[1])<<32 |
			uint64(random[2])<<24 |
			uint64(random[3])<<16 |
			uint64(random[4])<<8 |
			uint64(random[5])
		uuidV7State.sequenceInitialized = true
	} else {
		if uuidV7State.sequence == maxSequence {
			panic("UUIDv7 generator sequence exhausted")
		}
		uuidV7State.sequence++
	}
	if !explicitTimestamp {
		if timestamp > uuidV7State.lastTimestamp {
			uuidV7State.lastTimestamp = timestamp
		}
	}
	lastTimestamp := timestamp
	if !explicitTimestamp {
		lastTimestamp = uuidV7State.lastTimestamp
	}
	sequence := uuidV7State.sequence
	uuidV7State.Unlock()

	var bytes [16]byte
	bytes[0] = byte(lastTimestamp >> 40)
	bytes[1] = byte(lastTimestamp >> 32)
	bytes[2] = byte(lastTimestamp >> 24)
	bytes[3] = byte(lastTimestamp >> 16)
	bytes[4] = byte(lastTimestamp >> 8)
	bytes[5] = byte(lastTimestamp)
	bytes[6] = 0x70 | byte(sequence>>37)&0x0f
	bytes[7] = byte(sequence >> 29)
	bytes[8] = 0x80 | byte(sequence>>23)&0x3f
	bytes[9] = byte(sequence >> 15)
	bytes[10] = byte(sequence >> 7)
	bytes[11] = byte(sequence&0x7f)<<1 | (random[11] & 0x01)
	copy(bytes[12:], random[12:])
	hexBytes := make([]byte, 32)
	hex.Encode(hexBytes, bytes[:])
	return string(hexBytes[0:8]) + "-" + string(hexBytes[8:12]) + "-" + string(hexBytes[12:16]) + "-" + string(hexBytes[16:20]) + "-" + string(hexBytes[20:32])
}
