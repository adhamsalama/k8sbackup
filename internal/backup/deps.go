package backup

import "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

// depRef is a reference to a resource that another resource depends on.
type depRef struct {
	kind      string
	name      string
	namespace string // empty = use the collector's default namespace
}

// extractDeps returns all direct dependencies of res based on its Kind.
func extractDeps(res *unstructured.Unstructured) []depRef {
	switch res.GetKind() {
	case "Deployment", "DaemonSet", "StatefulSet", "ReplicaSet":
		podSpec, _, _ := unstructured.NestedMap(res.Object, "spec", "template", "spec")
		return podSpecDeps(podSpec)

	case "Job":
		podSpec, _, _ := unstructured.NestedMap(res.Object, "spec", "template", "spec")
		return podSpecDeps(podSpec)

	case "CronJob":
		// CronJob wraps a JobTemplate which wraps the PodTemplate.
		podSpec, _, _ := unstructured.NestedMap(res.Object, "spec", "jobTemplate", "spec", "template", "spec")
		return podSpecDeps(podSpec)

	case "RoleBinding", "ClusterRoleBinding":
		return roleBindingDeps(res)

	case "Ingress":
		return ingressDeps(res)

	case "ServiceAccount":
		return serviceAccountDeps(res)
	}
	return nil
}

// podSpecDeps extracts all dependency references from a PodSpec map.
func podSpecDeps(podSpec map[string]interface{}) []depRef {
	if len(podSpec) == 0 {
		return nil
	}
	var deps []depRef

	// ServiceAccount
	if sa, _ := podSpec["serviceAccountName"].(string); sa != "" && sa != "default" {
		deps = append(deps, depRef{kind: "ServiceAccount", name: sa})
	}

	// imagePullSecrets
	for _, item := range coerceSlice(podSpec["imagePullSecrets"]) {
		if name, _ := item["name"].(string); name != "" {
			deps = append(deps, depRef{kind: "Secret", name: name})
		}
	}

	// Volume sources
	for _, item := range coerceSlice(podSpec["volumes"]) {
		deps = append(deps, volumeDeps(item)...)
	}

	// Containers (init, regular, ephemeral)
	for _, field := range []string{"initContainers", "containers", "ephemeralContainers"} {
		for _, item := range coerceSlice(podSpec[field]) {
			deps = append(deps, containerDeps(item)...)
		}
	}

	return deps
}

func volumeDeps(vol map[string]interface{}) []depRef {
	var deps []depRef

	if cm, _ := vol["configMap"].(map[string]interface{}); cm != nil {
		if name, _ := cm["name"].(string); name != "" {
			deps = append(deps, depRef{kind: "ConfigMap", name: name})
		}
	}

	if sec, _ := vol["secret"].(map[string]interface{}); sec != nil {
		if name, _ := sec["secretName"].(string); name != "" {
			deps = append(deps, depRef{kind: "Secret", name: name})
		}
	}

	if pvc, _ := vol["persistentVolumeClaim"].(map[string]interface{}); pvc != nil {
		if name, _ := pvc["claimName"].(string); name != "" {
			deps = append(deps, depRef{kind: "PersistentVolumeClaim", name: name})
		}
	}

	// Projected volumes can bundle multiple sources.
	if proj, _ := vol["projected"].(map[string]interface{}); proj != nil {
		for _, src := range coerceSlice(proj["sources"]) {
			if cm, _ := src["configMap"].(map[string]interface{}); cm != nil {
				if name, _ := cm["name"].(string); name != "" {
					deps = append(deps, depRef{kind: "ConfigMap", name: name})
				}
			}
			if sec, _ := src["secret"].(map[string]interface{}); sec != nil {
				if name, _ := sec["name"].(string); name != "" {
					deps = append(deps, depRef{kind: "Secret", name: name})
				}
			}
		}
	}

	return deps
}

func containerDeps(container map[string]interface{}) []depRef {
	var deps []depRef

	// envFrom: whole ConfigMap or Secret injected as environment
	for _, item := range coerceSlice(container["envFrom"]) {
		if cmRef, _ := item["configMapRef"].(map[string]interface{}); cmRef != nil {
			if name, _ := cmRef["name"].(string); name != "" {
				deps = append(deps, depRef{kind: "ConfigMap", name: name})
			}
		}
		if secRef, _ := item["secretRef"].(map[string]interface{}); secRef != nil {
			if name, _ := secRef["name"].(string); name != "" {
				deps = append(deps, depRef{kind: "Secret", name: name})
			}
		}
	}

	// env: individual keys from ConfigMap or Secret
	for _, item := range coerceSlice(container["env"]) {
		vf, _ := item["valueFrom"].(map[string]interface{})
		if vf == nil {
			continue
		}
		if cmRef, _ := vf["configMapKeyRef"].(map[string]interface{}); cmRef != nil {
			if name, _ := cmRef["name"].(string); name != "" {
				deps = append(deps, depRef{kind: "ConfigMap", name: name})
			}
		}
		if secRef, _ := vf["secretKeyRef"].(map[string]interface{}); secRef != nil {
			if name, _ := secRef["name"].(string); name != "" {
				deps = append(deps, depRef{kind: "Secret", name: name})
			}
		}
	}

	return deps
}

func roleBindingDeps(res *unstructured.Unstructured) []depRef {
	roleRef, _, _ := unstructured.NestedMap(res.Object, "roleRef")
	kind, _ := roleRef["kind"].(string)
	name, _ := roleRef["name"].(string)
	if kind == "" || name == "" {
		return nil
	}
	return []depRef{{kind: kind, name: name}}
}

func ingressDeps(res *unstructured.Unstructured) []depRef {
	var deps []depRef
	tlsList, _, _ := unstructured.NestedSlice(res.Object, "spec", "tls")
	for _, t := range tlsList {
		tls, ok := t.(map[string]interface{})
		if !ok {
			continue
		}
		if name, _ := tls["secretName"].(string); name != "" {
			deps = append(deps, depRef{kind: "Secret", name: name})
		}
	}
	return deps
}

func serviceAccountDeps(res *unstructured.Unstructured) []depRef {
	var deps []depRef
	for _, item := range coerceSlice(res.Object["imagePullSecrets"]) {
		if name, _ := item["name"].(string); name != "" {
			deps = append(deps, depRef{kind: "Secret", name: name})
		}
	}
	return deps
}

// coerceSlice converts an interface{} holding []interface{} into a typed
// []map[string]interface{}, silently dropping any non-map entries.
func coerceSlice(v interface{}) []map[string]interface{} {
	raw, _ := v.([]interface{})
	result := make([]map[string]interface{}, 0, len(raw))
	for _, item := range raw {
		if m, ok := item.(map[string]interface{}); ok {
			result = append(result, m)
		}
	}
	return result
}
