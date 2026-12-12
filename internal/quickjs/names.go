package quickjs

import "strings"

// ComparableName mirrors pi's lowercase, punctuation-free name comparison.
func ComparableName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if 'a' <= r && r <= 'z' || '0' <= r && r <= '9' {
			b.WriteByte(byte(r))
		}
	}
	return b.String()
}

// PendingNamespaceOf finds the longest declared namespace of a bridge call.
// Calls carry the declared spelling for the prefix, not a guest alias.
func PendingNamespaceOf(name string, namespaces []string) string {
	var found string
	for _, namespace := range namespaces {
		if len(namespace) > len(found) && strings.HasPrefix(name, namespace+"__") {
			found = namespace
		}
	}
	return found
}
