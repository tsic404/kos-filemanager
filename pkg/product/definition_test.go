package product

import (
	"testing"

	"github.com/tsic404/kosd/pkg/app"
)

// TestDefinitionRendersTheBackendAndService pins the package's install shape
// (KOSD-C-129, FILE-C-1): the definition is valid, renders a dedicated
// ServiceAccount, a workload and a Service named after the application with
// the named port "http" the ingress backend targets.
func TestDefinitionRendersTheBackendAndService(t *testing.T) {
	entry, err := Entry(DefaultEntryOrigin)
	if err != nil {
		t.Fatalf("entry: %v", err)
	}
	definition, err := Definition(entry)
	if err != nil {
		t.Fatalf("definition: %v", err)
	}
	if err := app.ValidateDefinition(definition); err != nil {
		t.Fatalf("validate the definition: %v", err)
	}
	objects, err := app.Render(definition, app.RenderInput{Name: AppID, Namespace: "team"})
	if err != nil {
		t.Fatalf("render the definition: %v", err)
	}
	byKind := map[string]map[string]any{}
	for _, object := range objects {
		byKind[object.GetKind()] = object.Object
	}
	for _, kind := range []string{"ServiceAccount", "Deployment", "Service", "Role", "RoleBinding"} {
		if _, found := byKind[kind]; !found {
			t.Fatalf("rendered kinds = %v, want %s", keysOf(byKind), kind)
		}
	}
	role := byKind["Role"]
	roleMetadata, _ := role["metadata"].(map[string]any)
	if roleMetadata["name"] != AppID || roleMetadata["namespace"] != "team" {
		t.Fatalf("role metadata = %v, want %s in team", roleMetadata, AppID)
	}
	roleRules, _ := role["rules"].([]any)
	foundVolumeAccess := false
	for _, raw := range roleRules {
		rule, _ := raw.(map[string]any)
		if hasAllStrings(rule["apiGroups"], "kos.tsic.top") && hasAllStrings(rule["resources"], "volumes") &&
			hasAllStrings(rule["verbs"], "get", "list") {
			foundVolumeAccess = true
		}
	}
	if !foundVolumeAccess {
		t.Fatalf("role rules = %v, want get and list on kos.tsic.top volumes", roleRules)
	}
	roleBinding := byKind["RoleBinding"]
	roleRef, _ := roleBinding["roleRef"].(map[string]any)
	if roleRef["kind"] != "Role" || roleRef["name"] != AppID {
		t.Fatalf("roleRef = %v, want Role %s", roleRef, AppID)
	}
	subjects, _ := roleBinding["subjects"].([]any)
	foundSubject := false
	for _, raw := range subjects {
		subject, _ := raw.(map[string]any)
		if subject["kind"] == "ServiceAccount" && subject["name"] == AppID && subject["namespace"] == "team" {
			foundSubject = true
		}
	}
	if !foundSubject {
		t.Fatalf("role binding subjects = %v, want ServiceAccount %s in team", subjects, AppID)
	}
	service := byKind["Service"]
	metadata, _ := service["metadata"].(map[string]any)
	if metadata["name"] != AppID || metadata["namespace"] != "team" {
		t.Fatalf("service metadata = %v, want %s in team", metadata, AppID)
	}
	spec, _ := service["spec"].(map[string]any)
	ports, _ := spec["ports"].([]any)
	foundHTTP := false
	for _, raw := range ports {
		port, _ := raw.(map[string]any)
		if port["name"] == "http" {
			foundHTTP = true
		}
	}
	if !foundHTTP {
		t.Fatalf("service ports = %v, want the named port http", ports)
	}
	deployment := byKind["Deployment"]
	deploymentSpec, _ := deployment["spec"].(map[string]any)
	template, _ := deploymentSpec["template"].(map[string]any)
	templateMetadata, _ := template["metadata"].(map[string]any)
	annotations, _ := templateMetadata["annotations"].(map[string]any)
	if annotations["kos.tsic.top/app-assets-splitter"] != "dataplane" {
		t.Fatalf("pod template annotations = %v, want the dataplane splitter marker", annotations)
	}
	podSpec, _ := template["spec"].(map[string]any)
	if podSpec["serviceAccountName"] != AppID {
		t.Fatalf("deployment serviceAccountName = %v, want the dedicated %s", podSpec["serviceAccountName"], AppID)
	}
	containers, _ := podSpec["containers"].([]any)
	container, _ := containers[0].(map[string]any)
	env, _ := container["env"].([]any)
	foundVolumeNamespace := false
	foundAssetStatusPort := false
	foundAssetStatusAddr := false
	containerPorts, _ := container["ports"].([]any)
	for _, raw := range containerPorts {
		port, _ := raw.(map[string]any)
		if port["name"] == "asset-status" {
			foundAssetStatusPort = true
		}
	}
	for _, raw := range env {
		entry, _ := raw.(map[string]any)
		if entry["name"] == "KOS_FILEMANAGER_VOLUME_NAMESPACE" && entry["value"] == "team" {
			foundVolumeNamespace = true
		}
		if entry["name"] == "KOS_FILEMANAGER_ASSET_STATUS_ADDR" && entry["value"] == ":"+"8081" {
			foundAssetStatusAddr = true
		}
	}
	if !foundAssetStatusPort {
		t.Fatalf("container ports = %v, want the asset-status port", containerPorts)
	}
	if !foundAssetStatusAddr {
		t.Fatalf("deployment env = %v, want the private asset status address", env)
	}
	if !foundVolumeNamespace {
		t.Fatalf("deployment env = %v, want KOS_FILEMANAGER_VOLUME_NAMESPACE=team", env)
	}
	for _, raw := range ports {
		port, _ := raw.(map[string]any)
		if port["name"] == "asset-status" {
			t.Fatalf("service ports = %v, want no asset-status backend", ports)
		}
	}
	if definition.Package.Digest == "" {
		t.Fatal("definition carries no package digest")
	}
}

// hasAllStrings reports whether value carries every wanted string.
func hasAllStrings(value any, wanted ...string) bool {
	items, _ := value.([]any)
	seen := map[string]bool{}
	for _, item := range items {
		if text, ok := item.(string); ok {
			seen[text] = true
		}
	}
	for _, text := range wanted {
		if !seen[text] {
			return false
		}
	}
	return true
}

// keysOf lists rendered kinds for a readable failure message.
func keysOf(values map[string]map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	return keys
}
