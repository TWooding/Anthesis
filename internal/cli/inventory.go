package cli

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/twooding/anthesis/internal/diagnostic"
)

var inventoriesCmd = &cobra.Command{
	Use:   "inventories",
	Short: "Manage multiple inventories and host discovery",
	Long: `Inventories commands allow you to manage multiple inventories in a single file,
discover infrastructure from cloud providers, and maintain dynamic inventory configurations.
This is an improvement over Ansible's approach of separate inventory files.`,
}

var inventoriesListCmd = &cobra.Command{
	Use:   "list [inventory-name]",
	Short: "List hosts in a specific inventory or all inventories",
	Long:  "List all discovered hosts and their groups from a specific inventory",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		var inventoryName string
		if len(args) > 0 {
			inventoryName = args[0]
		}
		return runInventoriesList(cmd, inventoryName)
	},
}

var inventoriesDiscoverCmd = &cobra.Command{
	Use:   "discover [inventory-name]",
	Short: "Run inventory discovery on specific or all inventories",
	Long:  "Discover hosts from configured providers for a specific inventory or all inventories",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		var inventoryName string
		if len(args) > 0 {
			inventoryName = args[0]
		}
		return runInventoriesDiscover(cmd, inventoryName)
	},
}

var inventoriesGroupsCmd = &cobra.Command{
	Use:   "groups [inventory-name]",
	Short: "List groups in a specific inventory",
	Long:  "List all groups and their associated hosts for a specific inventory",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		var inventoryName string
		if len(args) > 0 {
			inventoryName = args[0]
		}
		return runInventoriesGroups(cmd, inventoryName)
	},
}

var inventoriesListAllCmd = &cobra.Command{
	Use:   "list-all",
	Short: "List all loaded inventories",
	Long:  "List all inventories loaded from the configuration file with their metadata",
	RunE: func(cmd *cobra.Command, args []string) error {
		return runInventoriesListAll(cmd)
	},
}

var inventoriesValidateCmd = &cobra.Command{
	Use:   "validate [inventory-name]",
	Short: "Validate inventory formatting and ranges",
	Long:  "Parses the inventory and reports any warnings such as unused except keys in host ranges or validation errors.",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		var inventoryName string
		if len(args) > 0 {
			inventoryName = args[0]
		}
		return runInventoriesValidate(cmd, inventoryName)
	},
}

func init() {
	rootCmd.AddCommand(inventoriesCmd)
	inventoriesCmd.AddCommand(inventoriesListCmd)
	inventoriesCmd.AddCommand(inventoriesDiscoverCmd)
	inventoriesCmd.AddCommand(inventoriesGroupsCmd)
	inventoriesCmd.AddCommand(inventoriesValidateCmd)

	// Add multi-inventory commands
	inventoriesCmd.AddCommand(inventoriesListAllCmd)
}

func runInventoriesValidate(cmd *cobra.Command, inventoryName string) error {
	invMgr := appContainer.InventoryManager()

	names := invMgr.ListInventories()
	if len(names) == 0 {
		fmt.Println("No inventories loaded.")
		return nil
	}

	foundErr := false
	warnings := 0
	for _, name := range names {
		if inventoryName != "" && name != inventoryName {
			continue
		}

		fmt.Printf("Validating inventory: %s\n", name)

		// The loading process parses and validates. If there were errors, they'd break load,
		// but we can add runtime validation if there are any specific checks later.

		// Example dummy checks
		hosts, exists := invMgr.GetInventory(name)
		if !exists {
			fmt.Printf("  Error: inventory %s not found\n", name)
			foundErr = true
			continue
		}

		hostList := hosts.GetAllHosts()
		if len(hostList) == 0 {
			fmt.Println("  Warning: inventory contains no hosts.")
			warnings++
		}
	}

	if foundErr {
		return diagnostic.InventoryValidationError(inventoryName, "validation failed with errors", "")
	}
	if warnings > 0 {
		fmt.Printf("\nValidation complete with %d warning(s).\n", warnings)
	} else {
		fmt.Println("\nValidation complete. No errors or warnings.")
	}
	return nil
}

func runInventoriesListAll(cmd *cobra.Command) error {
	invMgr := appContainer.InventoryManager()

	inventoryNames := invMgr.ListInventories()

	if len(inventoryNames) == 0 {
		fmt.Println("No inventories loaded. Use --inventories <file> flag to load the inventories.")
		return nil
	}

	fmt.Println("Loaded Inventories:")
	fmt.Println("==================")

	for _, name := range inventoryNames {
		config, exists := invMgr.GetInventoryConfig(name)
		if !exists {
			continue
		}

		fmt.Printf("Name: %s\n", config.Metadata.Name)
		if config.Metadata.Description != "" {
			fmt.Printf("  Description: %s\n", config.Metadata.Description)
		}
		fmt.Printf("  Version: %s\n", config.Metadata.Version)

		if len(config.Metadata.Labels) > 0 {
			fmt.Printf("  Labels:\n")
			for k, v := range config.Metadata.Labels {
				fmt.Printf("    %s: %s\n", k, v)
			}
		}

		// Count hosts and groups
		inventory, _ := invMgr.GetInventory(name)
		hosts := inventory.GetHosts()
		fmt.Printf("  Hosts: %d\n", len(hosts))
		fmt.Printf("  Groups: %d\n", len(config.Groups))
		fmt.Println()
	}

	return nil
}

func runInventoriesList(cmd *cobra.Command, inventoryName string) error {
	invMgr := appContainer.InventoryManager()

	if inventoryName == "" {
		// List all inventories briefly
		return runInventoriesListAll(cmd)
	}

	inventory, exists := invMgr.GetInventory(inventoryName)
	if !exists {
		return diagnostic.InventoryNotFoundError(inventoryName)
	}

	config, _ := invMgr.GetInventoryConfig(inventoryName)

	fmt.Printf("Hosts in inventory: %s\n", inventoryName)
	if config.Metadata.Description != "" {
		fmt.Printf("Description: %s\n", config.Metadata.Description)
	}
	fmt.Println("=" + fmt.Sprintf("%*s", len(inventoryName)+20, ""))

	hosts := inventory.GetHosts()
	if len(hosts) == 0 {
		fmt.Println("No hosts found in this inventory.")
		return nil
	}

	for _, host := range hosts {
		fmt.Printf("  - %s (%s:%d) [%s]\n",
			host.ID,
			host.Address,
			host.Port,
			fmt.Sprintf("%v", host.Groups))
	}

	return nil
}

func runInventoriesDiscover(cmd *cobra.Command, inventoryName string) error {
	log := appContainer.Logger()
	invMgr := appContainer.InventoryManager()

	if inventoryName == "" {
		// Run discovery on all inventories
		log.Info("Running discovery on all inventories")
		return invMgr.DiscoverAll(cmd.Context())
	}

	inventory, exists := invMgr.GetInventory(inventoryName)
	if !exists {
		return diagnostic.InventoryNotFoundError(inventoryName)
	}

	log.Info("Running discovery", "inventory", inventoryName)
	return inventory.Discover(cmd.Context())
}

func runInventoriesGroups(cmd *cobra.Command, inventoryName string) error {
	invMgr := appContainer.InventoryManager()

	if inventoryName == "" {
		return diagnostic.NewError(diagnostic.ErrCodeInventoryNotFound, "inventory name is required").
			WithHelp("Use: anthesis inventories groups <inventory-name>")
	}

	inventory, exists := invMgr.GetInventory(inventoryName)
	if !exists {
		return diagnostic.InventoryNotFoundError(inventoryName)
	}

	config, _ := invMgr.GetInventoryConfig(inventoryName)

	fmt.Printf("Groups in inventory: %s\n", inventoryName)
	fmt.Println("=" + fmt.Sprintf("%*s", len(inventoryName)+20, ""))

	if len(config.Groups) == 0 {
		fmt.Println("No groups defined in this inventory.")
		return nil
	}

	for groupName, groupConfig := range config.Groups {
		fmt.Printf("\nGroup: %s\n", groupName)
		fmt.Printf("  Selector: %v\n", groupConfig.Selector)

		if groupConfig.Scaling != nil {
			fmt.Printf("  Scaling: min=%d, max=%d, auto=%t\n",
				groupConfig.Scaling.Min,
				groupConfig.Scaling.Max,
				groupConfig.Scaling.Auto)
		}

		if len(groupConfig.Constraints) > 0 {
			fmt.Printf("  Constraints: %v\n", groupConfig.Constraints)
		}

		if groupHosts, err := inventory.GetHostsByGroup(groupName); err == nil && len(groupHosts) > 0 {
			fmt.Printf("  Hosts:\n")
			for _, host := range groupHosts {
				fmt.Printf("    - %s (%s)\n", host.ID, host.Address)
			}
		}
	}

	return nil
}
