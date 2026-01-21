package diagnostic

import (
	"testing"
)

func TestEditDistance(t *testing.T) {
	tests := []struct {
		name     string
		s1       string
		s2       string
		expected int
	}{
		{
			name:     "identical strings",
			s1:       "debug",
			s2:       "debug",
			expected: 0,
		},
		{
			name:     "typo correction",
			s1:       "fle",
			s2:       "file",
			expected: 1,
		},
		{
			name:     "multiple edits",
			s1:       "debg",
			s2:       "debug",
			expected: 1,
		},
		{
			name:     "transposition",
			s1:       "pakage",
			s2:       "package",
			expected: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := editDistance(tt.s1, tt.s2)
			if result != tt.expected {
				t.Errorf("editDistance(%q, %q) = %d; want %d",
					tt.s1, tt.s2, result, tt.expected)
			}
		})
	}
}

func TestFindClosestMatches(t *testing.T) {
	availableModules := []string{"debug", "file", "package", "service", "shell", "transfer"}

	tests := []struct {
		name            string
		target          string
		candidates      []string
		maxSuggestions  int
		expectedFirst   string
		shouldHaveMatch bool
	}{
		{
			name:            "typo in file",
			target:          "fle",
			candidates:      availableModules,
			maxSuggestions:  3,
			expectedFirst:   "file",
			shouldHaveMatch: true,
		},
		{
			name:            "typo in debug",
			target:          "debg",
			candidates:      availableModules,
			maxSuggestions:  3,
			expectedFirst:   "debug",
			shouldHaveMatch: true,
		},
		{
			name:            "typo in package",
			target:          "pakage",
			candidates:      availableModules,
			maxSuggestions:  3,
			expectedFirst:   "package",
			shouldHaveMatch: true,
		},
		{
			name:            "typo in transfer",
			target:          "transfe",
			candidates:      availableModules,
			maxSuggestions:  3,
			expectedFirst:   "transfer",
			shouldHaveMatch: true,
		},
		{
			name:            "completely different word",
			target:          "copy",
			candidates:      availableModules,
			maxSuggestions:  3,
			expectedFirst:   "",
			shouldHaveMatch: false,
		},
		{
			name:            "empty candidates",
			target:          "test",
			candidates:      []string{},
			maxSuggestions:  3,
			expectedFirst:   "",
			shouldHaveMatch: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			matches := findClosestMatches(tt.target, tt.candidates, tt.maxSuggestions)

			if !tt.shouldHaveMatch {
				if len(matches) > 0 {
					t.Errorf("findClosestMatches(%q, ...) expected no matches, got %v",
						tt.target, matches)
				}
				return
			}

			if len(matches) == 0 {
				t.Errorf("findClosestMatches(%q, ...) expected matches, got none",
					tt.target)
				return
			}

			if matches[0] != tt.expectedFirst {
				t.Errorf("findClosestMatches(%q, ...) first match = %q; want %q",
					tt.target, matches[0], tt.expectedFirst)
			}
		})
	}
}

func BenchmarkEditDistance(b *testing.B) {
	for i := 0; i < b.N; i++ {
		editDistance("fle", "file")
	}
}

func BenchmarkFindClosestMatches(b *testing.B) {
	candidates := []string{"debug", "file", "package", "service", "shell", "transfer"}
	for i := 0; i < b.N; i++ {
		findClosestMatches("fle", candidates, 3)
	}
}
