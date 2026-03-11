package executor

import (
	"fmt"

	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/playbook"
)

// TargetResolver handles resolution of playbook targets to hosts
type TargetResolver struct {
	invMgr *inventory.MultiInventoryManager
	logger logger.Logger
}

// NewTargetResolver creates a new target resolver
func NewTargetResolver(invMgr *inventory.MultiInventoryManager, logger logger.Logger) *TargetResolver {
	return &TargetResolver{
		invMgr: invMgr,
		logger: logger,
	}
}

// Resolve resolves a target string to a list of hosts using the inventory manager
func (tr *TargetResolver) Resolve(pb *playbook.Playbook) ([]*inventory.Host, error) {
	var allHosts []*inventory.Host
	var invalidTargets []string

	// Resolve each target in the playbook
	for _, target := range pb.Targets {
		hosts, err := tr.resolveTarget(target)
		if err != nil {
			tr.logger.Warn("Failed to resolve target", "target", target, "error", err)
			invalidTargets = append(invalidTargets, target)
			continue
		}
		allHosts = append(allHosts, hosts...)
	}

	// If there are invalid targets, return a detailed diagnostic error
	if len(invalidTargets) > 0 {
		filename := "playbook.yaml"
		if pb != nil {
			// Try to get the filename from the playbook if available
			filename = "playbook.yaml"
		}

		// Collect available targets for suggestions
		availableInventories := tr.invMgr.ListInventories()
		availableGroups := tr.collectAllGroups()
		availableHosts := tr.collectAllHostIDs()

		// Get playbook source if available for better error display
		source := ""

		return nil, diagnostic.PlaybookInvalidTargetsError(
			filename,
			invalidTargets,
			availableInventories,
			availableGroups,
			availableHosts,
			source,
		)
	}

	if len(allHosts) == 0 {
		return nil, diagnostic.NewError(diagnostic.ErrCodePlaybookNoTargets, "no valid targets found").
			WithHelp("Check that your inventory contains hosts matching the target groups.\nVerify inventory files are loaded correctly.")
	}

	// Remove duplicates
	allHosts = tr.deduplicateHosts(allHosts)

	return allHosts, nil
}

// resolveTarget resolves a single target
func (tr *TargetResolver) resolveTarget(target string) ([]*inventory.Host, error) {
	// Special case: localhost - first check if it exists in inventory
	if target == "localhost" {
		// Try to find localhost in inventories first
		if host, err := tr.invMgr.GetHost("localhost"); err == nil {
			tr.logger.Debug("Resolved localhost from inventory")
			return []*inventory.Host{host}, nil
		}
		// If not found in inventory, create a default localhost host
		tr.logger.Debug("Creating default localhost host (not found in inventory)")
		return []*inventory.Host{{
			ID:      "localhost",
			Address: "127.0.0.1",
			Port:    22,
			User:    "",
		}}, nil
	}

	// Priority 1: Try as inventory name
	if inv, ok := tr.invMgr.GetInventory(target); ok {
		hosts := inv.GetAllHosts()
		tr.logger.Debug("Resolved target as inventory", "target", target, "hosts", len(hosts))
		return hosts, nil
	}

	// Priority 2: Try as group across inventories (indexed)
	if hosts, ok := tr.invMgr.GetHostsByGroup(target); ok && len(hosts) > 0 {
		tr.logger.Debug("Resolved target as group", "target", target, "hosts", len(hosts))
		return hosts, nil
	}

	// Priority 3: Try as specific host ID across inventories (indexed)
	if host, err := tr.invMgr.GetHost(target); err == nil {
		tr.logger.Debug("Resolved target as host", "target", target)
		return []*inventory.Host{host}, nil
	}

	return nil, fmt.Errorf("target not found: %s", target)
}

// deduplicateHosts removes duplicate hosts based on their ID
func (tr *TargetResolver) deduplicateHosts(hosts []*inventory.Host) []*inventory.Host {
	seen := make(map[string]bool)
	result := make([]*inventory.Host, 0, len(hosts))

	for _, host := range hosts {
		if !seen[host.ID] {
			seen[host.ID] = true
			result = append(result, host)
		}
	}

	return result
}

// collectAllGroups collects all group names from all inventories
func (tr *TargetResolver) collectAllGroups() []string {
	return tr.invMgr.ListGroups()
}

// collectAllHostIDs collects all host IDs from all inventories
func (tr *TargetResolver) collectAllHostIDs() []string {
	return tr.invMgr.ListHostIDs()
}
