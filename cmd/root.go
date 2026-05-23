package cmd

import "github.com/spf13/cobra"

var rootCmd = &cobra.Command{
	Use:   "k8sbackup",
	Short: "Export Kubernetes resources with their dependencies",
	Long: `k8sbackup exports a Kubernetes resource along with all its transitive
dependencies (ConfigMaps, Secrets, ServiceAccounts, Roles, RoleBindings,
PVCs, etc.) into a single YAML or JSON file suitable for backup or migration.`,
}

func Execute() error {
	return rootCmd.Execute()
}

func init() {
	rootCmd.AddCommand(exportCmd)
}
