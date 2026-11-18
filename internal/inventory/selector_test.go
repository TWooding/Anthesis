package inventory

import (
	"errors"
	"testing"

	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/logger"
)

func TestParseSelector(t *testing.T) {
	tests := []struct {
		name        string
		selector    string
		wantKey     string
		wantOp      string
		wantValue   string
		expectError bool
	}{
		{
			name:      "simple equality",
			selector:  "id=dietpi",
			wantKey:   "id",
			wantOp:    "=",
			wantValue: "dietpi",
		},
		{
			name:      "role equality",
			selector:  "role=web",
			wantKey:   "role",
			wantOp:    "=",
			wantValue: "web",
		},
		{
			name:      "with spaces",
			selector:  "  id = dietpi  ",
			wantKey:   "id",
			wantOp:    "=",
			wantValue: "dietpi",
		},
		{
			name:      "not equal",
			selector:  "id!=production",
			wantKey:   "id",
			wantOp:    "!=",
			wantValue: "production",
		},
		{
			name:        "empty selector",
			selector:    "",
			expectError: true,
		},
		{
			name:        "invalid format",
			selector:    "just-a-string",
			expectError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			selector, err := ParseSelector(tt.selector)

			if tt.expectError {
				if err == nil {
					t.Errorf("expected error but got none")
				}
				var diag *diagnostic.Diagnostic
				if !errors.As(err, &diag) {
					t.Errorf("expected diagnostic error but got %T", err)
				}
				if diag.Code != diagnostic.ErrCodeInventoryValidation {
					t.Errorf("expected diagnostic code %s, got %s", diagnostic.ErrCodeInventoryValidation, diag.Code)
				}
				return
			}

			if err != nil {
				t.Errorf("unexpected error: %v", err)
				return
			}

			if selector.Key != tt.wantKey {
				t.Errorf("Key = %v, want %v", selector.Key, tt.wantKey)
			}
			if selector.Operator != tt.wantOp {
				t.Errorf("Operator = %v, want %v", selector.Operator, tt.wantOp)
			}
			if selector.Value != tt.wantValue {
				t.Errorf("Value = %v, want %v", selector.Value, tt.wantValue)
			}
		})
	}
}

func TestHostMatchesSelector(t *testing.T) {
	tests := []struct {
		name     string
		host     *Host
		selector string
		want     bool
	}{
		{
			name: "matches by id",
			host: &Host{
				ID:      "dietpi-linux",
				Address: "192.168.2.2",
			},
			selector: "id=dietpi-linux",
			want:     true,
		},
		{
			name: "does not match by id",
			host: &Host{
				ID:      "dietpi-linux",
				Address: "192.168.2.2",
			},
			selector: "id=other-host",
			want:     false,
		},
		{
			name: "matches by tag",
			host: &Host{
				ID:   "web-01",
				Tags: map[string]string{"role": "web"},
			},
			selector: "role=web",
			want:     true,
		},
		{
			name: "matches by metadata",
			host: &Host{
				ID:       "db-01",
				Metadata: map[string]string{"environment": "production"},
			},
			selector: "environment=production",
			want:     true,
		},
		{
			name: "matches by address",
			host: &Host{
				ID:      "host-01",
				Address: "192.168.1.10",
			},
			selector: "address=192.168.1.10",
			want:     true,
		},
		{
			name: "not equal operator matches",
			host: &Host{
				ID: "staging-host",
			},
			selector: "id!=production-host",
			want:     true,
		},
		{
			name: "not equal operator does not match",
			host: &Host{
				ID: "production-host",
			},
			selector: "id!=production-host",
			want:     false,
		},
		{
			name: "partial id match should not match",
			host: &Host{
				ID: "dietpi-linux",
			},
			selector: "id=dietpi",
			want:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			selector, err := ParseSelector(tt.selector)
			if err != nil {
				t.Fatalf("failed to parse selector: %v", err)
			}

			got := tt.host.MatchesSelector(selector)
			if got != tt.want {
				t.Errorf("MatchesSelector() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestApplySelectors(t *testing.T) {
	log := logger.New()
	inv := NewInventory(log)

	// Add hosts
	inv.AddHost(&Host{
		ID:      "dietpi-linux",
		Address: "192.168.2.2",
	})
	inv.AddHost(&Host{
		ID:   "web-01",
		Tags: map[string]string{"role": "web"},
	})
	inv.AddHost(&Host{
		ID:   "web-02",
		Tags: map[string]string{"role": "web"},
	})
	inv.AddHost(&Host{
		ID:   "db-01",
		Tags: map[string]string{"role": "db"},
	})

	// Add groups with selectors
	inv.groups["dietpi-group"] = &Group{
		Name:  "dietpi-group",
		Hosts: []string{},
		Vars: map[string]interface{}{
			"_selector": []string{"id=dietpi-linux"},
		},
	}
	inv.groups["webservers"] = &Group{
		Name:  "webservers",
		Hosts: []string{},
		Vars: map[string]interface{}{
			"_selector": []string{"role=web"},
		},
	}
	inv.groups["databases"] = &Group{
		Name:  "databases",
		Hosts: []string{},
		Vars: map[string]interface{}{
			"_selector": []string{"role=db"},
		},
	}

	// Apply selectors
	err := inv.ApplySelectors()
	if err != nil {
		t.Fatalf("ApplySelectors failed: %v", err)
	}

	// Test dietpi-group
	dietpiGroup, exists := inv.GetGroup("dietpi-group")
	if !exists {
		t.Fatal("dietpi-group not found")
	}
	if len(dietpiGroup.Hosts) != 1 || dietpiGroup.Hosts[0] != "dietpi-linux" {
		t.Errorf("dietpi-group hosts = %v, want [dietpi-linux]", dietpiGroup.Hosts)
	}

	// Test webservers group
	webGroup, exists := inv.GetGroup("webservers")
	if !exists {
		t.Fatal("webservers group not found")
	}
	if len(webGroup.Hosts) != 2 {
		t.Errorf("webservers group has %d hosts, want 2", len(webGroup.Hosts))
	}

	// Test databases group
	dbGroup, exists := inv.GetGroup("databases")
	if !exists {
		t.Fatal("databases group not found")
	}
	if len(dbGroup.Hosts) != 1 || dbGroup.Hosts[0] != "db-01" {
		t.Errorf("databases group hosts = %v, want [db-01]", dbGroup.Hosts)
	}
}

func TestParseSelector_RejectsDoubleEqualsAndEmptyKey(t *testing.T) {
	for _, bad := range []string{"role==web", "=web", "!=web", "a>=1"} {
		if _, err := ParseSelector(bad); err == nil {
			t.Errorf("expected ParseSelector(%q) to return an error", bad)
		}
	}
}

func TestScalarSelectorAndVarsForHost(t *testing.T) {
	log := logger.New()
	mgr := NewMultiInventoryManager(log)
	yamlData := `apiVersion: anthesis/v1
kind: Inventory
metadata:
  name: inv
hosts:
  - hostname: h1
    address: 10.0.0.1
    groups: [static_and_sel]
    tags:
      role: web
    metadata:
      dc: eu-west
      override_me: from_meta
    vars:
      override_me: from_host_var
      host_port: 9090
groups:
  web:
    selector: "role=web"
    vars:
      nginx_port: 80
      override_me: from_group
  static_and_sel:
    selector: "role=db"
    vars:
      static_var: kept
`
	if err := mgr.LoadInventoriesFromBytes([]byte(yamlData), "test"); err != nil {
		t.Fatalf("unexpected load error: %v", err)
	}
	h1, err := mgr.GetHost("h1")
	if err != nil {
		t.Fatalf("GetHost(h1): %v", err)
	}
	merged := mgr.VarsForHost(h1)
	if merged["nginx_port"] != uint64(80) || merged["static_var"] != "kept" || merged["dc"] != "eu-west" || merged["override_me"] != "from_host_var" || merged["host_port"] != uint64(9090) {
		t.Fatalf("unexpected merged host vars: %#v", merged)
	}
}
