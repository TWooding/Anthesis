package agent

import "testing"

// FuzzImportedMacroPaths exercises YAML scanning for import_macros entries in
// untrusted agent source bundles.
func FuzzImportedMacroPaths(f *testing.F) {
	seeds := [][]byte{
		[]byte("import_macros:\n  - macros/common.yaml\n"),
		[]byte("apiVersion: anthesis/v1\nkind: Inventory\n---\nimport_macros: [a.yaml, b.yaml]\n"),
		[]byte("import_macros:\n  - ! tag value\n"),
		[]byte("import_macros: ! tag value\n"),
		[]byte(""),
		[]byte("[unclosed"),
		{0xff, 0xfe, 0x00},
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		_ = importedMacroPaths(data)
	})
}
