package debate

import "regexp"

var citationPattern = regexp.MustCompile(`\[(ev:[a-z0-9_-]+)\]`)

// ExtractCitations returns unique `[ev:...]` keys referenced in text in order of first appearance.
func ExtractCitations(text string) []string {
	matches := citationPattern.FindAllStringSubmatch(text, -1)
	seen := make(map[string]bool, len(matches))
	keys := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		key := m[1]
		if seen[key] {
			continue
		}
		seen[key] = true
		keys = append(keys, key)
	}
	return keys
}

// ExtractAndValidateCitations extracts all `[ev:...]` references from text and partitions them
// into valid keys (present and true in validKeys) and missing/fabricated keys.
func ExtractAndValidateCitations(text string, validKeys map[string]bool) (valid []string, missing []string) {
	keys := ExtractCitations(text)
	valid = make([]string, 0, len(keys))
	missing = make([]string, 0)
	for _, k := range keys {
		if validKeys != nil && validKeys[k] {
			valid = append(valid, k)
		} else {
			missing = append(missing, k)
		}
	}
	return valid, missing
}
