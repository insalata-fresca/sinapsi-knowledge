package canoncheck

import (
	"regexp"
	"strings"

	"github.com/insalata-fresca/sinapsi-knowledge/internal/source"
)

// RuleBlock is a rule definition and its 1-based, inclusive source span.
type RuleBlock struct {
	ID          string
	First, Last int
	Text, Hash  string
}

var definition = regexp.MustCompile("^(?:\\*\\*|## )`(CANON-\\p{Nd}{4})` · \\p{Nd}+\\.")

func normalize(text string) string { return strings.ReplaceAll(text, "\r\n", "\n") }

// ExtractRules includes continuation lines through the next definition or level-two heading.
func ExtractRules(text string) []RuleBlock {
	lines := strings.Split(strings.TrimSuffix(normalize(text), "\n"), "\n")
	var blocks []RuleBlock
	start, id := 0, ""
	for i := 0; i <= len(lines); i++ {
		var match []string
		if i < len(lines) {
			match = definition.FindStringSubmatch(lines[i])
			if match == nil && !strings.HasPrefix(lines[i], "## ") {
				continue
			}
		}
		if id != "" {
			body := strings.Join(lines[start:i], "\n") + "\n"
			blocks = append(blocks, RuleBlock{id, start + 1, i, body, source.Digest([]byte(body))})
			id = ""
		}
		if match != nil {
			start, id = i, match[1]
		}
	}
	return blocks
}
