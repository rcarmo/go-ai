package goai

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var uuidV7PatternV170 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func uuidTimestampV170(t *testing.T, value string) int64 {
	t.Helper()
	parsed, err := strconv.ParseInt(strings.ReplaceAll(value, "-", "")[:12], 16, 64)
	if err != nil {
		t.Fatalf("parse UUID timestamp %q: %v", value, err)
	}
	return parsed
}

// Pinned public UUID contract from packages/ai/test/uuid.test.ts at pi v1.7.0.
// The internal clock/random hooks only make the public UUIDv7 output deterministic.
func TestSourceV170UUIDv7PublicContract(t *testing.T) {
	const timestamp int64 = 0x0123456789ab
	uuidV7State.Lock()
	oldNow, oldRandom := uuidV7State.now, uuidV7State.random
	uuidV7State.lastTimestamp = -1
	uuidV7State.sequence = 0
	uuidV7State.sequenceInitialized = false
	now := timestamp
	randoms := [][]byte{
		{0, 0, 0, 0, 0, 0, 0xff, 0xff, 0xff, 0xfe, 0x01, 0x11, 0x22, 0x33, 0x44, 0x55},
		make([]byte, 16),
		make([]byte, 16),
		make([]byte, 16),
		make([]byte, 16),
		make([]byte, 16),
	}
	next := 0
	uuidV7State.now = func() int64 { return now }
	uuidV7State.random = func(dst []byte) error {
		copy(dst, randoms[next])
		next++
		return nil
	}
	uuidV7State.Unlock()
	t.Cleanup(func() {
		uuidV7State.Lock()
		uuidV7State.now, uuidV7State.random = oldNow, oldRandom
		uuidV7State.lastTimestamp = -1
		uuidV7State.sequence = 0
		uuidV7State.sequenceInitialized = false
		uuidV7State.Unlock()
	})

	ordinary := []string{UUIDv7(), UUIDv7()}
	now--
	ordinary = append(ordinary, UUIDv7())
	now += 2
	ordinary = append(ordinary, UUIDv7())
	followers := []string{UUIDv7(timestamp - 1000), UUIDv7(timestamp - 1000)}

	for _, value := range append(append([]string(nil), ordinary...), followers...) {
		if !uuidV7PatternV170.MatchString(value) {
			t.Fatalf("%q is not an RFC 9562 UUIDv7", value)
		}
	}
	sorted := append([]string(nil), ordinary...)
	sort.Strings(sorted)
	for i := range ordinary {
		if ordinary[i] != sorted[i] {
			t.Fatalf("ordinary UUIDs are not sorted: %v", ordinary)
		}
	}
	wantOrdinary := []string{
		"01234567-89ab-7000-8000-000122334455",
		"01234567-89ab-7000-8000-000200000000",
		"01234567-89ab-7000-8000-000400000000",
		"01234567-89ac-7000-8000-000600000000",
	}
	for i, want := range wantOrdinary {
		if ordinary[i] != want {
			t.Fatalf("ordinary UUID %d=%q, want %q", i, ordinary[i], want)
		}
	}
	if got := uuidTimestampV170(t, followers[0]); got != timestamp-1000 {
		t.Fatalf("first follower timestamp=%d", got)
	}
	if got := uuidTimestampV170(t, followers[1]); got != timestamp-1000 {
		t.Fatalf("second follower timestamp=%d", got)
	}
	if followers[0] == followers[1] {
		t.Fatal("follower UUIDs share a tail")
	}
}

func TestSourceV170UUIDv7TimestampBoundaries(t *testing.T) {
	for _, timestamp := range []int64{0, 0xffffffffffff} {
		if got := uuidTimestampV170(t, UUIDv7(timestamp)); got != timestamp {
			t.Fatalf("timestamp=%d UUID encodes=%d", timestamp, got)
		}
	}
	for _, timestamp := range []int64{-1, 1 << 48} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatalf("timestamp %d did not panic", timestamp)
				}
			}()
			UUIDv7(timestamp)
		}()
	}
}

func TestSourceV170UUIDv7UsesFreshRandomTail(t *testing.T) {
	uuidV7State.Lock()
	oldRandom := uuidV7State.random
	uuidV7State.sequence = 0
	uuidV7State.sequenceInitialized = false
	byteValue := byte(0)
	uuidV7State.random = func(dst []byte) error {
		byteValue++
		for i := range dst {
			dst[i] = byteValue
		}
		return nil
	}
	uuidV7State.Unlock()
	t.Cleanup(func() {
		uuidV7State.Lock()
		uuidV7State.random = oldRandom
		uuidV7State.lastTimestamp = -1
		uuidV7State.sequence = 0
		uuidV7State.sequenceInitialized = false
		uuidV7State.Unlock()
	})

	firstID := UUIDv7(0x0123456789ab)
	secondID := UUIDv7(0x0123456789ab)
	if first, second := firstID[28:], secondID[28:]; first != "01010101" || second != "02020202" {
		t.Fatalf("random tails=%q,%q", first, second)
	}
}
