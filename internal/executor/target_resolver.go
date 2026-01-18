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

	// Resolve each target in the playbook
	for _, target := range pb.Targets {
		hosts, err := tr.resolveTarget(target)
		if err != nil {
			tr.logger.Warn("Failed to resolve target", "target", target, "error", err)
			continue
		}
		allHosts = append(allHosts, hosts...)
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
		// Try to find localhost in any inventory first
		for _, invName := range tr.invMgr.ListInventories() {
			inv, _ := tr.invMgr.GetInventory(invName)
			if host, ok := inv.GetHost("localhost"); ok {
				tr.logger.Debug("Resolved localhost from inventory", "inventory", invName)
				return []*inventory.Host{host}, nil
			}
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

	// Priority 2: Try as group in any inventory
	for _, invName := range tr.invMgr.ListInventories() {
		inv, _ := tr.invMgr.GetInventory(invName)
		if group, ok := inv.GetGroup(target); ok {
			hosts, err := inv.GetHostsByGroup(group.Name)
			if err == nil && len(hosts) > 0 {
				tr.logger.Debug("Resolved target as group", "target", target, "inventory", invName, "hosts", len(hosts))
				return hosts, nil
			}
		}
	}

	// Priority 3: Try as specific host ID in any inventory
	for _, invName := range tr.invMgr.ListInventories() {
		inv, _ := tr.invMgr.GetInventory(invName)
		if host, ok := inv.GetHost(target); ok {
			tr.logger.Debug("Resolved target as host", "target", target, "inventory", invName)
			return []*inventory.Host{host}, nil
		}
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
