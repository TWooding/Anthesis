package builtin

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/twooding/anthesis/internal/logger"
)

func TestHostnameModule_Validate(t *testing.T) {
	log := logger.New()
	mod := NewHostnameModule(nil, log)

	tests := []struct {
		name    string
		config  any
		wantErr bool
	}{
		{
			name: "Valid string name",
			config: map[string]interface{}{
				"name": "my-host",
			},
			wantErr: false,
		},
		{
			name:    "Not a map",
			config:  "not-a-map",
			wantErr: true,
		},
		{
			name: "Missing name",
			config: map[string]interface{}{
				"wrong": "key",
			},
			wantErr: true,
		},
		{
			name: "Empty name",
			config: map[string]interface{}{
				"name": "",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := mod.Validate(tt.config)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
