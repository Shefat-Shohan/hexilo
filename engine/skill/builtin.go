package skill

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// builtins are deterministic in-process skills: fast and almost free
// ("rules before AI"). They also make the engine testable without Docker.
func builtins() []*Skill {
	return []*Skill{
		{
			Name:        "double-words",
			Description: "Repeated words such as \"the the\"",
			Runner:      RunnerBuiltin,
			CellTypes:   []string{"text"},
			Timeout:     5 * time.Second,
			fn:          doubleWords,
		},
		{
			Name:        "empty-text",
			Description: "Cell has no text content",
			Runner:      RunnerBuiltin,
			CellTypes:   []string{"text"},
			Timeout:     5 * time.Second,
			fn:          emptyText,
		},
	}
}

var wordRe = regexp.MustCompile(`[\p{L}\p{N}']+`)

func doubleWords(_ context.Context, _ Cell, content []byte) ([]Finding, error) {
	var evidence []string
	for n, line := range strings.Split(string(content), "\n") {
		words := wordRe.FindAllString(line, -1)
		for i := 1; i < len(words); i++ {
			if strings.EqualFold(words[i], words[i-1]) && !isNumber(words[i]) {
				evidence = append(evidence, fmt.Sprintf("line %d: %q", n+1, words[i-1]+" "+words[i]))
			}
		}
	}
	if len(evidence) == 0 {
		return nil, nil
	}
	return []Finding{{
		Severity:     "low",
		Title:        fmt.Sprintf("%d repeated word(s)", len(evidence)),
		Evidence:     evidence,
		SuggestedFix: "Remove the duplicated word",
		Confidence:   0.95,
	}}, nil
}

func isNumber(s string) bool {
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func emptyText(_ context.Context, _ Cell, content []byte) ([]Finding, error) {
	if strings.TrimSpace(string(content)) != "" {
		return nil, nil
	}
	return []Finding{{
		Severity:     "high",
		Title:        "Text is empty",
		Evidence:     []string{},
		SuggestedFix: "Add content or remove this entry",
		Confidence:   1,
	}}, nil
}
