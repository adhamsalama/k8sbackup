# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Goal

A Go CLI tool (`k8sbackup`) that exports a Kubernetes resource (Deployment, DaemonSet, CronJob, etc.) along with all its transitive dependencies — ConfigMaps, Secrets, ServiceAccounts, Roles/ClusterRoles, RoleBindings, PVCs, Ingresses, etc. — into a single portable YAML or JSON file.

## Common Commands

```bash
go build -o k8sbackup .        # build binary
go build ./...                 # verify all packages compile
go test ./...                  # run tests
go test ./... -run TestName    # run a single test

# Example usage (requires a working kubeconfig)
./k8sbackup export deployment my-app -n my-namespace
./k8sbackup export deploy my-app -n staging -o backup.yaml
./k8sbackup export cronjob my-cron -n default --format json
```

## Architecture

```
main.go                         entry point
cmd/
  root.go                       cobra root command + Execute()
  export.go                     "export [kind] [name]" subcommand + flags
internal/backup/
  backup.go                     Backup struct, kubeconfig loading, output writing,
                                 kind normalisation (aliases, plural forms)
  collector.go                  depth-first resource collection using the dynamic
                                 client; GVR map; RBAC discovery for ServiceAccounts
  deps.go                       extractDeps() — extracts depRef list from an
                                 unstructured resource by Kind
```

### Key design decisions

- **Dynamic client only** — all resources are fetched and stored as `unstructured.Unstructured`, avoiding hard dependencies on typed API structs and making serialisation straightforward.
- **Depth-first, dependency-first ordering** — dependencies are appended before the resource that references them, so the output can be applied with a single `kubectl apply -f`.
- **Missing deps are warnings, not errors** — if a referenced ConfigMap/Secret does not exist (e.g. it was deleted), the tool prints a warning to stderr and continues.
- **RBAC discovery** — when a ServiceAccount is collected, the collector lists all RoleBindings (namespaced) and ClusterRoleBindings (cluster-wide) and follows any that reference the SA as a subject, then follows the roleRef to the Role/ClusterRole.
- **cleanResource** strips `resourceVersion`, `uid`, `generation`, `managedFields`, `status`, and known noise annotations before writing so the output is directly re-applicable.
- **Secrets excluded by default** — `DefaultDepOptions()` sets `Secrets: false`; pass `--with-secrets` to include them. The zero value of `DepOptions` (all false) means no dependencies, which is what `--no-deps` produces.
- **`--with-*` flag opt-in mode** — if *any* `--with-*` flag is explicitly set, the tool switches from defaults to fully explicit mode: only the kinds whose flag is set are collected. Passing `--with-secrets` alone therefore disables ConfigMaps, RBAC, and PVCs (see `export.go`).
- **Two YAML libraries** — `sigs.k8s.io/yaml` is used for normal YAML output; `gopkg.in/yaml.v3` is used only for `--pretty` mode, because it supports block scalar style (`|`) for multiline strings. `marshalPrettyYAML` also unescapes literal `\n`/`\t` sequences before encoding so multiline config values render readably.

### Adding support for a new resource kind

1. Add its `GroupVersionResource` to `kindToGVR` in `collector.go`.
2. If it is cluster-scoped, add it to `clusterScopedKinds`.
3. If it has dependencies, add a `case` to `extractDeps()` in `deps.go`.
4. Add singular/plural/alias entries to `normalizeKind()` in `backup.go`.
