package inventory

import (
	"testing"

	"github.com/twooding/anthesis/internal/logger"
)

// FuzzParseInventoryConfigs exercises multi-document inventory YAML decoding,
// host range expansion, group selectors, and inventory construction.
func FuzzParseInventoryConfigs(f *testing.F) {
	seeds := [][]byte{
		[]byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: prod
  labels:
    env: prod
hosts:
  - hostname: web1
    address: 10.0.0.1
    port: 22
    user: admin
    groups: [web]
    tags:
      role: web
    metadata:
      region: us-east
    vars:
      http_port: 8080
groups:
  web:
    selector: role=web
    scaling:
      min: 1
      max: 10
      auto: true
    vars:
      app: frontend
`),
		[]byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: ranged
hosts:
  web-[01..03]:
    user: deploy
  - hostname: db-[01..02:1]
    except: [db-02]
groups:
  all:
    selector:
      - role=web
      - group=web
---
apiVersion: anthesis/v1
kind: Playbook
metadata:
  name: ignored
`),
		[]byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: bad-range
hosts:
  - hostname: web-[1..999999999]
`),
		[]byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: invalid-hosts
hosts: 42
`),
		[]byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: tagged-scalar
groups:
  web:
    selector: role=web
    constraints: ! tag value
`),
		[]byte(`apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: tagged-host-slice
hosts:
  - hostname: web1
    groups: ! tag value
`),
		[]byte("hosts:\n  - [unclosed\n"),
		[]byte("   \n"),
		[]byte{0xff, 0xfe, 0x00, ':', '\n'},
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	log := logger.NewWithLevel("error")

	f.Fuzz(func(t *testing.T, data []byte) {
		configs, err := ParseInventoryConfigs(data, "fuzz.yaml")
		if err != nil {
			return
		}
		for _, cfg := range configs {
			if cfg == nil {
				t.Fatal("ParseInventoryConfigs returned a nil config without error")
			}
			if cfg.Kind != "Inventory" {
				t.Fatalf("ParseInventoryConfigs returned kind %q", cfg.Kind)
			}
			inv, invErr := newInventoryFromConfig(cfg, log)
			if invErr == nil && inv == nil {
				t.Fatal("newInventoryFromConfig returned nil inventory without error")
			}
		}
	})
}

// FuzzParseSelector exercises selector parsing and host matching against
// arbitrary selector strings.
func FuzzParseSelector(f *testing.F) {
	seeds := []string{
		"role=web",
		"role!=web",
		" group = prod ",
		"id=web-01",
		"address!=10.0.0.1",
		"user=admin",
		"auth_method=ssh",
		"",
		"==",
		"a==b",
		"key=",
		"!=value",
		"key=value=extra",
		"ключ=значение",
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	host := &Host{
		ID:       "web-01",
		Address:  "10.0.0.1",
		User:     "admin",
		Groups:   []string{"web"},
		Tags:     map[string]string{"role": "web"},
		Metadata: map[string]string{"region": "us-east"},
	}

	f.Fuzz(func(t *testing.T, selectorStr string) {
		selector, err := ParseSelector(selectorStr)
		if err != nil {
			if selector != nil {
				t.Fatal("ParseSelector returned both a selector and an error")
			}
			return
		}
		if selector == nil {
			t.Fatal("ParseSelector returned nil selector without error")
		}
		if selector.Key == "" {
			t.Fatal("ParseSelector accepted a selector with an empty key")
		}
		if selector.Operator != "=" && selector.Operator != "!=" {
			t.Fatalf("ParseSelector returned unsupported operator %q", selector.Operator)
		}
		_ = host.MatchesSelector(selector)
	})
}
