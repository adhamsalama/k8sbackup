package backup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	goyaml "gopkg.in/yaml.v3"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/yaml"
)

// Config holds connection parameters for a Backup instance.
type Config struct {
	Kubeconfig string
	Context    string
	Namespace  string
}

// Backup orchestrates resource collection and export.
type Backup struct {
	client    kubernetes.Interface
	dynamic   dynamic.Interface
	namespace string
}

// New creates a Backup instance connected to the cluster described by cfg.
func New(cfg Config) (*Backup, error) {
	loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
	if cfg.Kubeconfig != "" {
		loadingRules.ExplicitPath = cfg.Kubeconfig
	}

	overrides := &clientcmd.ConfigOverrides{}
	if cfg.Context != "" {
		overrides.CurrentContext = cfg.Context
	}

	restCfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		loadingRules, overrides,
	).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("building client config: %w", err)
	}

	client, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("creating typed client: %w", err)
	}

	dynClient, err := dynamic.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("creating dynamic client: %w", err)
	}

	return &Backup{
		client:    client,
		dynamic:   dynClient,
		namespace: cfg.Namespace,
	}, nil
}

// Export collects the named resource and all its transitive dependencies,
// then writes them to outputFile (or stdout) in the requested format.
// When clean is true, runtime-only fields are stripped before writing.
func (b *Backup) Export(kind, name, outputFile, format string, clean, pretty bool, depOpts DepOptions) error {
	canonicalKind, err := normalizeKind(kind)
	if err != nil {
		return err
	}

	coll := newCollector(b.client, b.dynamic, b.namespace, depOpts)
	resources, err := coll.collect(canonicalKind, name)
	if err != nil {
		return fmt.Errorf("collecting resources: %w", err)
	}
	if len(resources) == 0 {
		return fmt.Errorf("no resources collected")
	}

	var w io.Writer = os.Stdout
	if outputFile != "" {
		f, err := os.Create(outputFile)
		if err != nil {
			return fmt.Errorf("creating output file %q: %w", outputFile, err)
		}
		defer f.Close()
		w = f
		fmt.Fprintf(os.Stderr, "Exporting %d resource(s) to %s\n", len(resources), outputFile)
	} else {
		fmt.Fprintf(os.Stderr, "Exporting %d resource(s)\n", len(resources))
	}

	return writeResources(w, resources, format, clean, pretty)
}

func writeResources(w io.Writer, resources []*unstructured.Unstructured, format string, clean, pretty bool) error {
	for i, res := range resources {
		if clean {
			cleanResource(res)
		}

		switch format {
		case "json":
			data, err := json.MarshalIndent(res.Object, "", "  ")
			if err != nil {
				return fmt.Errorf("marshaling %s/%s: %w", res.GetKind(), res.GetName(), err)
			}
			if _, err := w.Write(data); err != nil {
				return err
			}
			if i < len(resources)-1 {
				if _, err := fmt.Fprintln(w); err != nil {
					return err
				}
			}
		default: // yaml
			var (
				data []byte
				err  error
			)
			if pretty {
				data, err = marshalPrettyYAML(res.Object)
			} else {
				data, err = yaml.Marshal(res.Object)
			}
			if err != nil {
				return fmt.Errorf("marshaling %s/%s: %w", res.GetKind(), res.GetName(), err)
			}
			if _, err := w.Write(data); err != nil {
				return err
			}
			if i < len(resources)-1 {
				if _, err := fmt.Fprintln(w, "---"); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// marshalPrettyYAML marshals obj using gopkg.in/yaml.v3 which renders multiline
// string values as block scalars (|) instead of quoted strings with \n escapes.
// Strings containing literal \n escape sequences are unescaped first.
func marshalPrettyYAML(obj map[string]interface{}) ([]byte, error) {
	processed := unescapeStrings(obj)
	var buf bytes.Buffer
	enc := goyaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(processed); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// unescapeStrings recursively walks a decoded JSON structure and replaces
// literal \n and \t escape sequences with actual newline/tab characters,
// so that multiline strings are rendered as YAML block scalars.
func unescapeStrings(v interface{}) interface{} {
	switch val := v.(type) {
	case map[string]interface{}:
		out := make(map[string]interface{}, len(val))
		for k, v2 := range val {
			out[k] = unescapeStrings(v2)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(val))
		for i, v2 := range val {
			out[i] = unescapeStrings(v2)
		}
		return out
	case string:
		out := val
		// Unescape literal \n / \t sequences stored as two-char escape sequences.
		if strings.Contains(out, `\n`) || strings.Contains(out, `\t`) {
			out = strings.NewReplacer(`\n`, "\n", `\t`, "\t").Replace(out)
		}
		// Strip trailing whitespace from each line so go-yaml can use block scalar (|)
		// style. Lines containing only spaces would otherwise force double-quoted style.
		if strings.Contains(out, "\n") {
			lines := strings.Split(out, "\n")
			for i, line := range lines {
				lines[i] = strings.TrimRight(line, " \t")
			}
			out = strings.Join(lines, "\n")
		}
		return out
	default:
		return val
	}
}

// cleanResource strips server-managed fields so the output is portable.
func cleanResource(res *unstructured.Unstructured) {
	res.SetResourceVersion("")
	res.SetUID("")
	unstructured.RemoveNestedField(res.Object, "metadata", "generation")
	unstructured.RemoveNestedField(res.Object, "metadata", "managedFields")
	unstructured.RemoveNestedField(res.Object, "metadata", "creationTimestamp")
	unstructured.RemoveNestedField(res.Object, "status")

	annotations := res.GetAnnotations()
	for k := range annotations {
		if strings.HasPrefix(k, "kubectl.kubernetes.io/") ||
			strings.HasPrefix(k, "deployment.kubernetes.io/") ||
			k == "kubernetes.io/service-account.uid" {
			delete(annotations, k)
		}
	}
	if len(annotations) == 0 {
		unstructured.RemoveNestedField(res.Object, "metadata", "annotations")
	} else {
		res.SetAnnotations(annotations)
	}
}

// normalizeKind maps CLI input (lowercase, plural, or short alias) to a canonical Kind string.
func normalizeKind(kind string) (string, error) {
	canonicalize := map[string]string{
		// full names – singular and plural
		"deployment": "Deployment", "deployments": "Deployment",
		"daemonset": "DaemonSet", "daemonsets": "DaemonSet",
		"statefulset": "StatefulSet", "statefulsets": "StatefulSet",
		"replicaset": "ReplicaSet", "replicasets": "ReplicaSet",
		"job": "Job", "jobs": "Job",
		"cronjob": "CronJob", "cronjobs": "CronJob",
		"configmap": "ConfigMap", "configmaps": "ConfigMap",
		"secret": "Secret", "secrets": "Secret",
		"serviceaccount": "ServiceAccount", "serviceaccounts": "ServiceAccount",
		"service": "Service", "services": "Service",
		"persistentvolumeclaim": "PersistentVolumeClaim", "persistentvolumeclaims": "PersistentVolumeClaim",
		"persistentvolume": "PersistentVolume", "persistentvolumes": "PersistentVolume",
		"role": "Role", "roles": "Role",
		"clusterrole": "ClusterRole", "clusterroles": "ClusterRole",
		"rolebinding": "RoleBinding", "rolebindings": "RoleBinding",
		"clusterrolebinding": "ClusterRoleBinding", "clusterrolebindings": "ClusterRoleBinding",
		"ingress": "Ingress", "ingresses": "Ingress",
		"horizontalpodautoscaler": "HorizontalPodAutoscaler", "horizontalpodautoscalers": "HorizontalPodAutoscaler",
		"namespace": "Namespace", "namespaces": "Namespace",
		// short aliases
		"deploy": "Deployment",
		"ds":     "DaemonSet",
		"sts":    "StatefulSet",
		"rs":     "ReplicaSet",
		"svc":    "Service",
		"cm":     "ConfigMap",
		"sa":     "ServiceAccount",
		"pvc":    "PersistentVolumeClaim",
		"pv":     "PersistentVolume",
		"rb":     "RoleBinding",
		"crb":    "ClusterRoleBinding",
		"cr":     "ClusterRole",
		"hpa":    "HorizontalPodAutoscaler",
		"ing":    "Ingress",
		"ns":     "Namespace",
	}

	if canonical, ok := canonicalize[strings.ToLower(kind)]; ok {
		return canonical, nil
	}
	return "", fmt.Errorf(
		"unknown resource kind %q\n"+
			"Supported kinds: Deployment, DaemonSet, StatefulSet, Job, CronJob, ConfigMap, Secret,\n"+
			"  ServiceAccount, Service, PersistentVolumeClaim, PersistentVolume, Role, ClusterRole,\n"+
			"  RoleBinding, ClusterRoleBinding, Ingress, HorizontalPodAutoscaler, Namespace\n"+
			"Short aliases: deploy, ds, sts, rs, svc, cm, sa, pvc, pv, rb, crb, cr, hpa, ing, ns",
		kind,
	)
}
