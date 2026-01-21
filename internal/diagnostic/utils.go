package diagnostic

import (
	"strings"
)

// editDistance computes the edit distance between two strings
func editDistance(s1, s2 string) int {
	s1Lower := strings.ToLower(s1)
	s2Lower := strings.ToLower(s2)

	if len(s1Lower) == 0 {
		return len(s2Lower)
	}
	if len(s2Lower) == 0 {
		return len(s1Lower)
	}

	// Use space-optimized version (only 2 rows)
	prev := make([]int, len(s2Lower)+1)
	curr := make([]int, len(s2Lower)+1)

	// Initialize first row
	for j := 0; j <= len(s2Lower); j++ {
		prev[j] = j
	}

	// Fill matrix row by row
	for i := 1; i <= len(s1Lower); i++ {
		curr[0] = i

		for j := 1; j <= len(s2Lower); j++ {
			cost := 0
			if s1Lower[i-1] != s2Lower[j-1] {
				cost = 1
			}

			curr[j] = min(
				prev[j]+1,      // deletion
				curr[j-1]+1,    // insertion
				prev[j-1]+cost, // substitution
			)
		}

		prev, curr = curr, prev
	}

	return prev[len(s2Lower)]
}

// findClosestMatches finds the closest matches for a given string from a list
func findClosestMatches(target string, candidates []string, maxSuggestions int) []string {
	if len(candidates) == 0 {
		return nil
	}

	type match struct {
		value    string
		distance int
	}

	matches := make([]match, 0, len(candidates))

	// Calculate reasonable max distance based on target length
	maxDist := len(target)/2 + 1
	if maxDist < 2 {
		maxDist = 2
	}

	for _, candidate := range candidates {
		dist := editDistance(target, candidate)

		// Only suggest if distance is reasonable
		if dist <= maxDist {
			matches = append(matches, match{value: candidate, distance: dist})
		}
	}

	// Sort by distance using insertion sort (efficient for small lists)
	for i := 1; i < len(matches); i++ {
		key := matches[i]
		j := i - 1

		for j >= 0 && matches[j].distance > key.distance {
			matches[j+1] = matches[j]
			j--
		}
		matches[j+1] = key
	}

	// Return top matches
	result := make([]string, 0, maxSuggestions)
	for i := 0; i < len(matches) && i < maxSuggestions; i++ {
		result = append(result, matches[i].value)
	}

	return result
}
