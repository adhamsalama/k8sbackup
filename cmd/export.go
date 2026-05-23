package cmd

import (
	"fmt"
	"k8sbackup/internal/backup"

	"github.com/spf13/cobra"
)

var (
	namespace      string
	outputFile     string
	format         string
	kubeconfig     string
	kubecontext    string
	clean          bool
	pretty         bool
	withSecrets    *bool
	withConfigMaps *bool
	withRBAC       *bool
	withPVCs       *bool
	noDeps         bool
)

var exportCmd = &cobra.Command{
	Use:   "export [kind] [name]",
	Short: "Export a resource and all its dependencies",
	Example: `  k8sbackup export deployment my-app -n my-namespace
  k8sbackup export deploy my-app -n staging -o backup.yaml
  k8sbackup export cronjob my-cron -n default --format json
  k8sbackup export daemonset node-agent -n kube-system --context prod`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		kind := args[0]
		name := args[1]

		b, err := backup.New(backup.Config{
			Kubeconfig: kubeconfig,
			Context:    kubecontext,
			Namespace:  namespace,
		})
		if err != nil {
			return fmt.Errorf("initializing backup client: %w", err)
		}

		var depOpts backup.DepOptions
		switch {
		case noDeps:
			// all fields false — no deps collected
		case cmd.Flags().Changed("with-secrets") ||
			cmd.Flags().Changed("with-configmaps") ||
			cmd.Flags().Changed("with-rbac") ||
			cmd.Flags().Changed("with-pvcs"):
			depOpts = backup.DepOptions{
				Secrets:    withSecrets != nil && *withSecrets,
				ConfigMaps: withConfigMaps != nil && *withConfigMaps,
				RBAC:       withRBAC != nil && *withRBAC,
				PVCs:       withPVCs != nil && *withPVCs,
			}
		default:
			depOpts = backup.DefaultDepOptions()
		}

		return b.Export(kind, name, outputFile, format, clean, pretty, depOpts)
	},
}

func init() {
	exportCmd.Flags().StringVarP(&namespace, "namespace", "n", "default", "Kubernetes namespace of the resource")
	exportCmd.Flags().StringVarP(&outputFile, "output", "o", "", "Write output to file instead of stdout")
	exportCmd.Flags().StringVar(&format, "format", "yaml", "Output format: yaml or json")
	exportCmd.Flags().StringVar(&kubeconfig, "kubeconfig", "", "Path to kubeconfig (defaults to $KUBECONFIG or ~/.kube/config)")
	exportCmd.Flags().StringVar(&kubecontext, "context", "", "Kubeconfig context to use")
	exportCmd.Flags().BoolVar(&clean, "clean", true, "Strip runtime-only metadata (uid, resourceVersion, status, managedFields, generation)")
	exportCmd.Flags().BoolVar(&pretty, "pretty", false, "Render multiline string values as YAML block scalars instead of quoted strings")

	withSecrets = exportCmd.Flags().Bool("with-secrets", false, "Include Secret dependencies (excluded by default for security)")
	withConfigMaps = exportCmd.Flags().Bool("with-configmaps", false, "Include ConfigMap dependencies (default: true when no --with-* flags are set)")
	withRBAC = exportCmd.Flags().Bool("with-rbac", false, "Include RBAC dependencies (ServiceAccount, Role, ClusterRole, RoleBinding, ClusterRoleBinding)")
	withPVCs = exportCmd.Flags().Bool("with-pvcs", false, "Include PersistentVolumeClaim/PersistentVolume dependencies")
	exportCmd.Flags().BoolVar(&noDeps, "no-deps", false, "Export only the specified resource, skipping all dependencies")
}
