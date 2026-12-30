package condition

import "testing"

// FuzzEvaluateCondition exercises condition tokenization, syntax validation,
// and evaluation against a representative variable environment.
func FuzzEvaluateCondition(f *testing.F) {
	seeds := []string{
		"",
		"   ",
		"true",
		"!false",
		"facts.os == 'Linux'",
		"facts.os=='Linux' && facts.port >= 443",
		"(facts.os == 'Linux' || facts.os == 'Windows') && !facts.disabled",
		"facts.network.eth0.ip == '10.0.0.1'",
		"name contains 'web'",
		"not true or false",
		"facts.os == \"Linux\" and facts.port < 1024",
		"'unterminated",
		"(((",
		"facts.os ==",
		"1.2.3 == 1",
		"999999999999999999999999999999999999 * 1",
		"факты == 'x'",
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	variables := map[string]any{
		"facts": map[string]any{
			"os":       "Linux",
			"port":     443,
			"disabled": false,
			"network": map[string]any{
				"eth0": map[string]any{"ip": "10.0.0.1"},
			},
		},
		"name": "web-01",
	}

	f.Fuzz(func(t *testing.T, expr string) {
		_ = Validate(expr)
		_, _ = EvaluateWithVariables(expr, variables)
	})
}
