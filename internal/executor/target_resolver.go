package executor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/twooding/anthesis/internal/connector"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/inventory"
	"github.com/twooding/anthesis/internal/logger"
	"github.com/twooding/anthesis/internal/playbook"
)

// errDisallowedLocal is a sentinel identifying hosts and targets rejected by
// the security.disallow_local policy. Producers wrap it with %w; callers use
// errors.Is instead of matching on the error message.
var errDisallowedLocal = errors.New("security.disallow_local")

// TargetResolver handles resolution of playbook targets to hosts
type TargetResolver struct {
	invMgr        *inventory.MultiInventoryManager
	logger        logger.Logger
	disallowLocal bool

	localHostName    string
	localIPs         map[string]struct{}
	localNetworkOnce sync.Once
}

// NewTargetResolver creates a new target resolver
func NewTargetResolver(invMgr *inventory.MultiInventoryManager, logger logger.Logger, disallowLocal bool) *TargetResolver {
	return &TargetResolver{
		invMgr:        invMgr,
		logger:        logger,
		disallowLocal: disallowLocal,
		localIPs:      make(map[string]struct{}),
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
			if errors.Is(err, errDisallowedLocal) {
				return nil, err
			}
			invalidTargets = append(invalidTargets, target)
			continue
		}
		allHosts = append(allHosts, hosts...)
	}

	// If there are invalid targets, return a detailed diagnostic error
	if len(invalidTargets) > 0 {
		filename := "playbook.yaml"
		if pb != nil && pb.Filename != "" {
			filename = pb.Filename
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

	if tr.disallowLocal {
		for _, host := range allHosts {
			if tr.isHostLocal(host) {
				return nil, fmt.Errorf("local host '%s' denied by %w", host.ID, errDisallowedLocal)
			}
		}
	}

	// Remove duplicates
	allHosts = tr.deduplicateHosts(allHosts)

	return allHosts, nil
}

// resolveTarget resolves a single target
func (tr *TargetResolver) resolveTarget(target string) ([]*inventory.Host, error) {
	// Disallow local target in disallow_local mode
	if tr.disallowLocal && (strings.EqualFold(target, "localhost") || strings.EqualFold(target, "127.0.0.1") || strings.EqualFold(target, "::1")) {
		return nil, fmt.Errorf("local target '%s' denied by %w", target, errDisallowedLocal)
	}

	// Special case: localhost - first check if it exists in inventory
	if target == "localhost" {
		// Try to find localhost in inventories first
		if host, err := tr.invMgr.GetHost("localhost"); err == nil {
			tr.logger.Debug("Resolved localhost from inventory")
			if tr.disallowLocal && tr.isHostLocal(host) {
				return nil, fmt.Errorf("local host '%s' denied by %w", host.ID, errDisallowedLocal)
			}
			return []*inventory.Host{host}, nil
		}
		// If not found in inventory, create a default localhost host
		tr.logger.Debug("Creating default localhost host (not found in inventory)")
		if tr.disallowLocal {
			return nil, fmt.Errorf("local target 'localhost' denied by %w", errDisallowedLocal)
		}
		return []*inventory.Host{{
			ID:            "localhost",
			Address:       "127.0.0.1",
			ConnectorType: string(connector.ConnectionTypeLocal),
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

// IsHostLocal reports whether host targets the local controller machine.
func (tr *TargetResolver) IsHostLocal(host *inventory.Host) bool {
	return tr.isHostLocal(host)
}

func (tr *TargetResolver) isHostLocal(host *inventory.Host) bool {
	if host == nil {
		return false
	}

	if strings.EqualFold(host.ID, "localhost") {
		return true
	}

	if strings.EqualFold(host.Address, "localhost") || strings.EqualFold(host.Address, "127.0.0.1") || strings.EqualFold(host.Address, "::1") {
		return true
	}

	if strings.EqualFold(host.ConnectorType, string(connector.ConnectionTypeLocal)) {
		return true
	}

	if host.Address != "" {
		if tr.isLocalAddress(host.Address) {
			return true
		}
	} else if host.ID != "" {
		if tr.isLocalAddress(host.ID) {
			return true
		}
	}

	if host.ID != "" {
		if tr.isLocalHostName(host.ID) {
			return true
		}
	}

	return false
}

func (tr *TargetResolver) ensureLocalNetworkInfo() {
	tr.localNetworkOnce.Do(func() {
		tr.localIPs = make(map[string]struct{})

		localName, err := os.Hostname()
		if err == nil {
			tr.localHostName = localName
			tr.localIPs[strings.ToLower(localName)] = struct{}{}
			tr.localIPs[strings.ToLower(localName+".")] = struct{}{}
		}

		ifaces, err := net.Interfaces()
		if err != nil {
			return
		}

		for _, iface := range ifaces {
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, addr := range addrs {
				switch v := addr.(type) {
				case *net.IPNet:
					if v.IP != nil {
						tr.localIPs[v.IP.String()] = struct{}{}
					}
				case *net.IPAddr:
					if v.IP != nil {
						tr.localIPs[v.IP.String()] = struct{}{}
					}
				}
			}
		}
	})
}

func (tr *TargetResolver) isLocalAddress(addr string) bool {
	if addr == "" {
		return false
	}

	tr.ensureLocalNetworkInfo()

	if ip := net.ParseIP(addr); ip != nil {
		if ip.IsLoopback() {
			return true
		}
		_, found := tr.localIPs[ip.String()]
		return found
	}

	if _, found := tr.localIPs[strings.ToLower(addr)]; found {
		return true
	}

	// Bound the DNS lookup so an unreachable resolver cannot stall execution.
	resolveCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIP(resolveCtx, "ip", addr)
	if err != nil {
		return false
	}
	for _, ip := range ips {
		if ip.IsLoopback() {
			return true
		}
		if _, found := tr.localIPs[ip.String()]; found {
			return true
		}
	}
	return false
}

func (tr *TargetResolver) isLocalHostName(name string) bool {
	if name == "" {
		return false
	}

	if strings.EqualFold(name, "localhost") {
		return true
	}

	tr.ensureLocalNetworkInfo()

	if tr.localHostName != "" {
		if strings.EqualFold(name, tr.localHostName) || strings.EqualFold(name, tr.localHostName+".") {
			return true
		}
	}

	return false
}

func (tr *TargetResolver) isLocalInterfaceIP(ip net.IP) bool {
	tr.ensureLocalNetworkInfo()
	_, found := tr.localIPs[ip.String()]
	return found
}
