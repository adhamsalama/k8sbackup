# k8sbackup

A Go CLI tool that exports a Kubernetes resource (Deployment, DaemonSet, CronJob, etc.) along with all its transitive dependencies — ConfigMaps, Secrets, ServiceAccounts, Roles/ClusterRoles, RoleBindings, PVCs, Ingresses — into a single portable YAML or JSON file that can be re-applied with `kubectl apply -f`.

## Installation

```bash
go build -o k8sbackup .
```

## Usage

```bash
k8sbackup export [kind] [name] [flags]
```

### Examples

```bash
# Export a deployment and its dependencies to stdout
k8sbackup export deployment my-app -n my-namespace

# Export to a file
k8sbackup export deployment my-app -n staging -o backup.yaml

# Export as JSON
k8sbackup export cronjob my-cron -n default --format json

# Export using a specific kubeconfig context
k8sbackup export daemonset node-agent -n kube-system --context prod

# Include secrets (excluded by default)
k8sbackup export deployment my-app -n my-namespace --with-secrets

# Export only the resource itself, no dependencies
k8sbackup export deployment my-app -n my-namespace --no-deps

# Render multiline config values as YAML block scalars
k8sbackup export configmap my-config -n default --pretty
```

### Flags

| Flag                | Default                           | Description                                                                                   |
| ------------------- | --------------------------------- | --------------------------------------------------------------------------------------------- |
| `-n, --namespace`   | `default`                         | Kubernetes namespace of the resource                                                          |
| `-o, --output`      | stdout                            | Write output to a file                                                                        |
| `--format`          | `yaml`                            | Output format: `yaml` or `json`                                                               |
| `--kubeconfig`      | `$KUBECONFIG` or `~/.kube/config` | Path to kubeconfig file                                                                       |
| `--context`         | current context                   | Kubeconfig context to use                                                                     |
| `--clean`           | `true`                            | Strip runtime-only fields (`uid`, `resourceVersion`, `status`, `managedFields`, `generation`) |
| `--pretty`          | `false`                           | Render multiline strings as YAML block scalars (`\|`) instead of quoted strings               |
| `--with-secrets`    | `false`                           | Include Secret dependencies                                                                   |
| `--with-configmaps` | `false`                           | Include ConfigMap dependencies (when used with other `--with-*` flags)                        |
| `--with-rbac`       | `false`                           | Include ServiceAccount, Role, ClusterRole, RoleBinding, ClusterRoleBinding                    |
| `--with-pvcs`       | `false`                           | Include PersistentVolumeClaim and PersistentVolume dependencies                               |
| `--no-deps`         | `false`                           | Export only the specified resource, skipping all dependencies                                 |

### Dependency defaults

When no `--with-*` flags are set, the tool uses these defaults: ConfigMaps ✓, RBAC ✓, PVCs ✓, Secrets ✗.

Secrets are excluded by default to avoid accidentally exporting sensitive data. Use `--with-secrets` to include them.

**Note:** If _any_ `--with-*` flag is explicitly set, the tool switches to fully explicit mode — only the kinds whose flag was passed are collected. For example, `--with-secrets` alone will collect Secrets but skip ConfigMaps, RBAC, and PVCs.

## Supported resource kinds

| Kind                    | Short alias |
| ----------------------- | ----------- |
| Deployment              | `deploy`    |
| DaemonSet               | `ds`        |
| StatefulSet             | `sts`       |
| ReplicaSet              | `rs`        |
| Job                     | —           |
| CronJob                 | —           |
| ConfigMap               | `cm`        |
| Secret                  | —           |
| ServiceAccount          | `sa`        |
| Service                 | `svc`       |
| PersistentVolumeClaim   | `pvc`       |
| PersistentVolume        | `pv`        |
| Role                    | —           |
| ClusterRole             | `cr`        |
| RoleBinding             | `rb`        |
| ClusterRoleBinding      | `crb`       |
| Ingress                 | `ing`       |
| HorizontalPodAutoscaler | `hpa`       |
| Namespace               | `ns`        |

## How it works

1. Fetches the root resource via the Kubernetes dynamic client.
2. Recursively resolves dependencies (ConfigMaps, Secrets, ServiceAccounts, PVCs, RBAC) from the resource's spec.
3. For ServiceAccounts, discovers all RoleBindings and ClusterRoleBindings that reference the SA as a subject, then follows each `roleRef` to its Role or ClusterRole.
4. Outputs resources in dependency-first order so `kubectl apply -f output.yaml` works without manual ordering.
5. Strips server-managed metadata (`resourceVersion`, `uid`, `status`, etc.) by default so the output is directly re-applicable to another cluster.
