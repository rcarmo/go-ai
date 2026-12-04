package durable

import (
	"strings"
	"unicode/utf8"
)

// Indexed identities must survive the plain-text storage boundary unchanged.
// Keep the diagnostics independent of the potentially sensitive identity text.
func indexedIdentityProblem(what, value string) string {
	if value == "" && (what == "Request ID" || what == "Document key") {
		return what + " must not be empty"
	}
	if !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
		return what + " contains invalid UTF-8 (including lone surrogates) or NUL"
	}
	return ""
}

// A document kind is indexed text, not an extension or handler name. Keep the
// existing Go length and nonempty constraints while allowing literal quotes.
func validDocumentKind(kind string) bool {
	return len(kind) > 0 && len(kind) <= 128 && indexedIdentityProblem("Document kind", kind) == ""
}

// Document family keys use the upstream toWellFormed policy: a lone UTF-16
// surrogate carried as WTF-8 becomes one replacement character. Other invalid
// byte sequences are still refused, and valid Unicode is copied as-is.
func documentIdentityKey(key string) string {
	if utf8.ValidString(key) {
		return key
	}
	var b strings.Builder
	for i := 0; i < len(key); {
		if i+2 < len(key) && key[i] == 0xed && key[i+1] >= 0xa0 && key[i+1] <= 0xbf && key[i+2]&0xc0 == 0x80 {
			b.WriteRune(utf8.RuneError)
			i += 3
			continue
		}
		b.WriteByte(key[i])
		i++
	}
	return b.String()
}
