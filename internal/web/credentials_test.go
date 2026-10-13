package web

import "testing"

// Stored credentials must not follow a host to a new destination.
func TestCredentialsBoundToTarget(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef"
	enc, err := encryptCredential(secret, "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	stored := func() *credentialRecord {
		r := &credentialRecord{
			Target:   hostTarget{ID: "web1", Address: "10.0.0.5", Port: 22, ConnectorType: "", SSHJump: ""},
			Password: enc,
		}
		r.SudoPassword.String, r.SudoPassword.Valid = enc, true
		return r
	}
	base := hostTarget{ID: "web1", Address: "10.0.0.5", Port: 22}

	cases := []struct {
		name     string
		target   hostTarget
		password string
		keep     bool // stored ciphertext kept as-is
		cleared  bool
	}{
		{"unchanged", base, "", true, false},
		{"equivalent forms", hostTarget{ID: "web1", Address: " 10.0.0.5 ", Port: 22, ConnectorType: "SSH", SSHJump: "[]"}, "", true, false},
		{"address changed", hostTarget{ID: "web1", Address: "203.0.113.9", Port: 22}, "", false, true},
		{"port changed", hostTarget{ID: "web1", Address: "10.0.0.5", Port: 2222}, "", false, true},
		{"id renamed", hostTarget{ID: "evil.example.com", Address: "10.0.0.5", Port: 22}, "", false, true},
		{"connector changed", hostTarget{ID: "web1", Address: "10.0.0.5", Port: 22, ConnectorType: "winrm"}, "", false, true},
		{"jump host added", hostTarget{ID: "web1", Address: "10.0.0.5", Port: 22, SSHJump: `[{"host":"bastion"}]`}, "", false, true},
		{"address changed with new password", hostTarget{ID: "web1", Address: "203.0.113.9", Port: 22}, "new", false, false},
	}

	for _, tc := range cases {
		out, err := resolveCredentialWriteValues(nil, secret, tc.password, "", stored(), tc.target)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if kept := out.Password == enc; kept != tc.keep {
			t.Errorf("%s: password kept=%v, want %v", tc.name, kept, tc.keep)
		}
		if out.Cleared != tc.cleared {
			t.Errorf("%s: Cleared=%v, want %v", tc.name, out.Cleared, tc.cleared)
		}
		if tc.cleared && (out.Password != "" || out.SudoPassword.Valid) {
			t.Errorf("%s: credentials not cleared: %+v", tc.name, out)
		}
		if tc.password != "" {
			if got, _ := decryptCredential(secret, out.Password); got != tc.password {
				t.Errorf("%s: new password not stored, got %q", tc.name, got)
			}
		}
	}
}
