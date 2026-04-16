package builtin

import (
	"testing"
)

func TestParseSysctlConfigWithSingleEntry(t *testing.T) {
	cfgMap := map[string]interface{}{
		"name":    "vm.swappiness",
		"value":   10,
		"persist": false,
	}

	cfg, err := parseSysctlConfig(cfgMap)
	if err != nil {
		t.Fatalf("expected config parse to succeed, got error: %v", err)
	}

	if got := cfg.Params["vm.swappiness"]; got != "10" {
		t.Fatalf("expected vm.swappiness value 10, got %q", got)
	}

	if cfg.Persist {
		t.Fatalf("expected persist=false")
	}
}

func TestParseSysctlConfigWithParamsMap(t *testing.T) {
	cfgMap := map[string]interface{}{
		"params": map[string]interface{}{
			"net.ipv4.ip_forward": float64(0),
			"kernel.panic":        "10",
		},
		"reload": true,
	}

	cfg, err := parseSysctlConfig(cfgMap)
	if err != nil {
		t.Fatalf("expected config parse to succeed, got error: %v", err)
	}

	if len(cfg.Params) != 2 {
		t.Fatalf("expected 2 params, got %d", len(cfg.Params))
	}

	if cfg.Params["net.ipv4.ip_forward"] != "0" {
		t.Fatalf("unexpected normalized value for net.ipv4.ip_forward: %q", cfg.Params["net.ipv4.ip_forward"])
	}

	if !cfg.Reload {
		t.Fatalf("expected reload=true")
	}
}

func TestParseSysctlConfigRejectsReloadWithoutPersist(t *testing.T) {
	cfgMap := map[string]interface{}{
		"name":    "vm.swappiness",
		"value":   "10",
		"persist": false,
		"reload":  true,
	}

	_, err := parseSysctlConfig(cfgMap)
	if err == nil {
		t.Fatalf("expected error when reload=true and persist=false")
	}
}

func TestParseSysctlLine(t *testing.T) {
	key, value, ok := parseSysctlLine(" net.ipv4.ip_forward = 1 ")
	if !ok {
		t.Fatalf("expected valid sysctl line")
	}
	if key != "net.ipv4.ip_forward" || value != "1" {
		t.Fatalf("unexpected parse result: %q=%q", key, value)
	}

	_, _, ok = parseSysctlLine("# comment")
	if ok {
		t.Fatalf("expected comment line to be ignored")
	}
}

func TestUpsertSysctlValues(t *testing.T) {
	input := "# existing\nvm.swappiness = 60\nnet.ipv4.ip_forward = 0\n"
	params := map[string]string{
		"vm.swappiness":       "10",
		"kernel.panic":        "5",
		"net.ipv4.ip_forward": "0",
	}

	output, changed := upsertSysctlValues(input, params)
	if !changed {
		t.Fatalf("expected changes to be detected")
	}

	if value, ok := findSysctlValue(output, "vm.swappiness"); !ok || value != "10" {
		t.Fatalf("expected vm.swappiness to be updated to 10, got %q (ok=%v)", value, ok)
	}

	if value, ok := findSysctlValue(output, "kernel.panic"); !ok || value != "5" {
		t.Fatalf("expected kernel.panic to be inserted with value 5, got %q (ok=%v)", value, ok)
	}
}
