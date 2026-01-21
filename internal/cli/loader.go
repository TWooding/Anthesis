package cli

import (
	"github.com/twooding/anthesis/internal/playbook"
)

// loadPlaybookWithContext loads a playbook and opportunistically loads any inventories
// defined in the same file. This provides a unified way to handle mixed configuration files.
func loadPlaybookWithContext(playbookPath string) (*playbook.Playbook, error) {
	// 1. Opportunistically load inventories from the playbook file
	// We use the global appContainer as this is a CLI helper
	log := appContainer.Logger()
	invMgr := appContainer.InventoryManager()

	if err := invMgr.LoadInventoriesFromFile(playbookPath); err != nil {
		// Just log debug, as it's common for playbook files not to contain inventories
		// or for the initial parsing to fail if it's not a valid inventory structure
		log.Debug("No inventories loaded from playbook file", "path", playbookPath, "error", err)
	}

	// 2. Load the playbook
	// Any serious errors with the file (like it not existing) will be caught here
	return playbook.LoadFromFile(playbookPath)
}
