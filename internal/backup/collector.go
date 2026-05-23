package backup

import (
	"context"
	"fmt"
	"os"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

// resourceKey uniquely identifies a resource to prevent duplicate collection.
type resourceKey struct {
	kind      string
	namespace string
	name      string
}

// DepOptions controls which dependency kinds are followed during collection.
// All fields default to true (include everything) when zero-valued.
type DepOptions struct {
	Secrets    bool // Secrets referenced by volumes, env vars, imagePullSecrets, TLS (defaults to false for security)
	ConfigMaps bool // ConfigMaps referenced by volumes or env vars
	RBAC       bool // ServiceAccounts, Roles, ClusterRoles, RoleBindings, ClusterRoleBindings
	PVCs       bool // PersistentVolumeClaims referenced by volumes
}

// DefaultDepOptions returns a DepOptions with all dependency kinds enabled except Secrets.
// Secrets are excluded by default for security (use --with-secrets to include them).
func DefaultDepOptions() DepOptions {
	return DepOptions{Secrets: false, ConfigMaps: true, RBAC: true, PVCs: true}
}

type collector struct {
	client    kubernetes.Interface
	dynamic   dynamic.Interface
	namespace string
	opts      DepOptions
	visited   map[resourceKey]bool
	ordered   []*unstructured.Unstructured
}

func newCollector(client kubernetes.Interface, dynClient dynamic.Interface, namespace string, opts DepOptions) *collector {
	return &collector{
		client:    client,
		dynamic:   dynClient,
		namespace: namespace,
		opts:      opts,
		visited:   make(map[resourceKey]bool),
	}
}

// depAllowed reports whether a dependency of the given kind should be collected.
func (c *collector) depAllowed(kind string) bool {
	switch kind {
	case "Secret":
		return c.opts.Secrets
	case "ConfigMap":
		return c.opts.ConfigMaps
	case "ServiceAccount", "Role", "ClusterRole", "RoleBinding", "ClusterRoleBinding":
		return c.opts.RBAC
	case "PersistentVolumeClaim", "PersistentVolume":
		return c.opts.PVCs
	default:
		return true
	}
}

// collect fetches the root resource and all its transitive dependencies.
// The returned slice is ordered so every dependency appears before the
// resource that references it (depth-first, dependency-first).
func (c *collector) collect(kind, name string) ([]*unstructured.Unstructured, error) {
	if err := c.fetchResource(kind, name, c.nsFor(kind)); err != nil {
		return nil, err
	}
	return c.ordered, nil
}

func (c *collector) nsFor(kind string) string {
	if clusterScopedKinds[kind] {
		return ""
	}
	return c.namespace
}

func (c *collector) fetchResource(kind, name, namespace string) error {
	key := resourceKey{kind: kind, namespace: namespace, name: name}
	if c.visited[key] {
		return nil
	}
	c.visited[key] = true

	gvr, ok := kindToGVR[kind]
	if !ok {
		fmt.Fprintf(os.Stderr, "warning: skipping unknown kind %q\n", kind)
		return nil
	}

	var (
		res *unstructured.Unstructured
		err error
	)
	if namespace == "" {
		res, err = c.dynamic.Resource(gvr).Get(context.Background(), name, metav1.GetOptions{})
	} else {
		res, err = c.dynamic.Resource(gvr).Namespace(namespace).Get(context.Background(), name, metav1.GetOptions{})
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not fetch %s %q: %v\n", kind, name, err)
		return nil
	}

	// Resolve direct dependencies first (depth-first) so they precede this
	// resource in the final output, enabling ordered kubectl apply.
	for _, dep := range extractDeps(res) {
		if !c.depAllowed(dep.kind) {
			continue
		}
		depNS := dep.namespace
		if depNS == "" {
			depNS = c.nsFor(dep.kind)
		}
		if err := c.fetchResource(dep.kind, dep.name, depNS); err != nil {
			return err
		}
	}

	// For ServiceAccounts, discover RBAC bindings that reference this SA.
	if kind == "ServiceAccount" && c.opts.RBAC {
		if err := c.collectRBACForSA(name, namespace); err != nil {
			return err
		}
	}

	c.ordered = append(c.ordered, res)
	return nil
}

// collectRBACForSA finds and collects RoleBindings and ClusterRoleBindings
// whose subjects include the given ServiceAccount.
func (c *collector) collectRBACForSA(saName, saNamespace string) error {
	rbList, err := c.dynamic.Resource(kindToGVR["RoleBinding"]).
		Namespace(saNamespace).
		List(context.Background(), metav1.ListOptions{})
	if err == nil {
		for i := range rbList.Items {
			rb := &rbList.Items[i]
			if bindingReferencesSA(rb.Object, saName, saNamespace) {
				if err := c.fetchResource("RoleBinding", rb.GetName(), saNamespace); err != nil {
					return err
				}
			}
		}
	}

	crbList, err := c.dynamic.Resource(kindToGVR["ClusterRoleBinding"]).
		List(context.Background(), metav1.ListOptions{})
	if err == nil {
		for i := range crbList.Items {
			crb := &crbList.Items[i]
			if bindingReferencesSA(crb.Object, saName, saNamespace) {
				if err := c.fetchResource("ClusterRoleBinding", crb.GetName(), ""); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

// bindingReferencesSA reports whether a RoleBinding/ClusterRoleBinding
// contains a ServiceAccount subject matching the given name and namespace.
func bindingReferencesSA(obj map[string]interface{}, saName, saNamespace string) bool {
	subjects, _, _ := unstructured.NestedSlice(obj, "subjects")
	for _, s := range subjects {
		subj, ok := s.(map[string]interface{})
		if !ok {
			continue
		}
		subjKind, _ := subj["kind"].(string)
		subjName, _ := subj["name"].(string)
		subjNS, _ := subj["namespace"].(string)
		if subjKind == "ServiceAccount" && subjName == saName &&
			(subjNS == "" || subjNS == saNamespace) {
			return true
		}
	}
	return false
}

// kindToGVR maps canonical Kind names to their GroupVersionResource.
var kindToGVR = map[string]schema.GroupVersionResource{
	"Deployment":              {Group: "apps", Version: "v1", Resource: "deployments"},
	"DaemonSet":               {Group: "apps", Version: "v1", Resource: "daemonsets"},
	"StatefulSet":             {Group: "apps", Version: "v1", Resource: "statefulsets"},
	"ReplicaSet":              {Group: "apps", Version: "v1", Resource: "replicasets"},
	"Job":                     {Group: "batch", Version: "v1", Resource: "jobs"},
	"CronJob":                 {Group: "batch", Version: "v1", Resource: "cronjobs"},
	"ConfigMap":               {Group: "", Version: "v1", Resource: "configmaps"},
	"Secret":                  {Group: "", Version: "v1", Resource: "secrets"},
	"ServiceAccount":          {Group: "", Version: "v1", Resource: "serviceaccounts"},
	"Service":                 {Group: "", Version: "v1", Resource: "services"},
	"PersistentVolumeClaim":   {Group: "", Version: "v1", Resource: "persistentvolumeclaims"},
	"PersistentVolume":        {Group: "", Version: "v1", Resource: "persistentvolumes"},
	"Role":                    {Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "roles"},
	"ClusterRole":             {Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterroles"},
	"RoleBinding":             {Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"},
	"ClusterRoleBinding":      {Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"},
	"Ingress":                 {Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"},
	"HorizontalPodAutoscaler": {Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"},
	"Namespace":               {Group: "", Version: "v1", Resource: "namespaces"},
}

// clusterScopedKinds lists kinds that have no namespace.
var clusterScopedKinds = map[string]bool{
	"ClusterRole":        true,
	"ClusterRoleBinding": true,
	"PersistentVolume":   true,
	"Namespace":          true,
}
