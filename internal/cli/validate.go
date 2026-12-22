package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/twooding/anthesis/internal/diagnostic"
	"github.com/twooding/anthesis/internal/executor"
	"github.com/twooding/anthesis/internal/playbook"
)

var validateCmd = &cobra.Command{
	Use:   "validate [playbook]",
	Short: "Parse and validate an Anthesis playbook without connecting to hosts",
	Long: `Validate parses a playbook YAML file with the Anthesis AST parser and checks
its syntax, schema, macro expansion, module names/configs, step dependencies,
and inventory targets without connecting to target hosts.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runValidate(args[0])
	},
}

func init() {
	rootCmd.AddCommand(validateCmd)
}

func runValidate(playbookPath string) error {
	log := appContainer.Logger()
	invMgr := appContainer.InventoryManager()
	exec := appContainer.Executor()

	// Opportunistically load any inventories bundled in the same YAML file.
	if err := invMgr.LoadInventoriesFromFile(playbookPath); err != nil {
		log.Debug("No inventories loaded from playbook file", "path", playbookPath, "error", err)
	}

	data, err := os.ReadFile(playbookPath)
	if err != nil {
		return fmt.Errorf("failed to read file %s: %w", playbookPath, err)
	}

	sourceName := playbookPath
	if absPath, absErr := filepath.Abs(playbookPath); absErr == nil {
		sourceName = absPath
	}

	res := playbook.ParseBytes(data, playbook.ParseOptions{
		SourceName:       sourceName,
		AllowFileImports: true,
		Registry:         exec.Registry(),
	})

	for _, w := range res.Warnings {
		fmt.Fprint(os.Stderr, w.Render(true))
	}

	if !res.Valid() {
		for _, d := range res.Diagnostics {
			log.ErrorDiagnostic(d)
		}
		return fmt.Errorf("playbook validation failed with %d error(s)", len(res.Diagnostics))
	}

	// Validate targets against loaded inventories.
	resolver := executor.NewTargetResolver(invMgr, log, appContainer.Config().Get().DisallowLocal)
	hosts, err := resolver.Resolve(res.Playbook)
	if err != nil {
		if diag, ok := diagnostic.As(err); ok {
			log.ErrorDiagnostic(diag)
		} else {
			log.Error("Target resolution failed", "error", err)
		}
		return err
	}

	fmt.Printf("Playbook '%s' (v%s) is valid (%d step(s), %d target host(s)).\n",
		res.Playbook.Metadata.Name,
		res.Playbook.Metadata.Version,
		len(res.Playbook.Steps),
		len(hosts),
	)
	return nil
}
