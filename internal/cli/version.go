package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print the version number of Anthesis",
	Long:  "All software has versions. This is Anthesis's",
	Run: func(cmd *cobra.Command, args []string) {
		fmt.Println("Anthesis v1.0.0 -- next-generation infrastructure automation")
	},
}

func init() {
	rootCmd.AddCommand(versionCmd)
}
