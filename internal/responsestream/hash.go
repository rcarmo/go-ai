package responsestream

import (
	"strconv"
	"strings"
)

// ShortHash mirrors the source transport's compact base-36 identifier hash.
func ShortHash(value string) string {
	h1, h2 := uint32(0xdeadbeef), uint32(0x41c6ce57)
	for _, r := range value {
		ch := uint32(r)
		h1 = multiply32(h1^ch, 2654435761)
		h2 = multiply32(h2^ch, 1597334677)
	}
	h1 = multiply32(h1^(h1>>16), 2246822507) ^ multiply32(h2^(h2>>13), 3266489909)
	h2 = multiply32(h2^(h2>>16), 2246822507) ^ multiply32(h1^(h1>>13), 3266489909)
	return strings.ToLower(strconv.FormatUint(uint64(h2), 36) + strconv.FormatUint(uint64(h1), 36))
}

func multiply32(a, b uint32) uint32 { return uint32(uint64(a) * uint64(b)) }
