package product

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tsic404/kosd/api/v1beta1"
	"github.com/tsic404/kosd/pkg/app"
)

// definitionTemplate renders the file manager's backend and the Service the
// entry routes to (KOSD-C-129, FILE-C-1). The Service carries the named port
// "http" the ingress backend requires, and its selector matches the workload
// the same template renders. The window-verification secret is delivered by
// the installation after it approves this backend (KOSD-C-131).
const definitionTemplate = `apiVersion: v1
kind: ServiceAccount
metadata:
  name: {{ .Name }}
  namespace: {{ .Namespace }}
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{ .Name }}
  namespace: {{ .Namespace }}
  labels:
    app: {{ .Name }}
spec:
  replicas: 1
  selector:
    matchLabels:
      app: {{ .Name }}
  template:
    metadata:
      labels:
        app: {{ .Name }}
      annotations:
        kos.tsic.top/app-assets-splitter: dataplane
    spec:
      serviceAccountName: {{ .Name }}
      containers:
        - name: dataplane
          image: kos-filemanager-dataplane:1.0.0
          ports:
            - name: http
              containerPort: 8080
            - name: asset-status
              containerPort: 8081
          env:
            - name: KOS_FILEMANAGER_ADDR
              value: ":8080"
            - name: KOS_FILEMANAGER_ASSET_STATUS_ADDR
              value: ":8081"
            - name: KOS_FILEMANAGER_VOLUME_ROOT
              value: /volumes
            - name: KOS_FILEMANAGER_VOLUME_NAMESPACE
              value: {{ .Namespace }}
            - name: KOS_FILEMANAGER_ENTRY_ORIGIN
              value: __ENTRY_ORIGIN__
            - name: KOS_FILEMANAGER_WINDOW_VERIFICATION_DIR
              value: /var/run/kos/window-verification
          volumeMounts:
            - name: volumes
              mountPath: /volumes
            - name: window-verification
              mountPath: /var/run/kos/window-verification
              readOnly: true
      volumes:
        - name: volumes
          hostPath:
            path: /var/lib/kos/volumes
            type: Directory
        - name: window-verification
          secret:
            secretName: {{ .Name }}-window-verification
---
apiVersion: v1
kind: Service
metadata:
  name: {{ .Name }}
  namespace: {{ .Namespace }}
  labels:
    app: {{ .Name }}
spec:
  selector:
    app: {{ .Name }}
  ports:
    - name: http
      port: 80
      targetPort: http
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: {{ .Name }}
  namespace: {{ .Namespace }}
rules:
  - apiGroups: ["kos.tsic.top"]
    resources: ["volumes"]
    verbs: ["get", "list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: {{ .Name }}
  namespace: {{ .Namespace }}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: {{ .Name }}
subjects:
  - kind: ServiceAccount
    name: {{ .Name }}
    namespace: {{ .Namespace }}
`

// Definition builds the ApplicationDefinition the package contributes: the
// template renders the data plane, its dedicated ServiceAccount and the Service
// the entry targets. The package digest covers the rendered definition content
// as the kernel's catalogue computes it.
func Definition(entry string) (v1beta1.ApplicationDefinitionSpec, error) {
	origin, err := Origin(entry)
	if err != nil {
		return v1beta1.ApplicationDefinitionSpec{}, err
	}
	spec := v1beta1.ApplicationDefinitionSpec{
		Package:  v1beta1.PackageIdentity{Version: Version},
		Template: strings.ReplaceAll(definitionTemplate, "__ENTRY_ORIGIN__", origin),
	}
	digest, err := app.DefinitionDigest(spec)
	if err != nil {
		return v1beta1.ApplicationDefinitionSpec{}, fmt.Errorf("product: digest the application definition: %w", err)
	}
	spec.Package.Digest = digest
	if err := app.ValidateDefinition(spec); err != nil {
		return v1beta1.ApplicationDefinitionSpec{}, fmt.Errorf("product: validate the application definition: %w", err)
	}
	return spec, nil
}

// CatalogueSource renders the catalogueSources contribution that offers this
// product's application definition. It is the package's own source, so the
// definition is installed from the same bytes the package carries.
func CatalogueSource(entry string) (map[string]any, error) {
	definition, err := Definition(entry)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(definition)
	if err != nil {
		return nil, fmt.Errorf("product: encode the application definition: %w", err)
	}
	payload := map[string]any{}
	if err := json.Unmarshal(encoded, &payload); err != nil {
		return nil, fmt.Errorf("product: decode the application definition: %w", err)
	}
	return map[string]any{
		"id":   Identifier,
		"sync": "pull",
		"entries": []any{
			map[string]any{
				"id": AppID,
				"display": map[string]any{
					"name": AppName,
					"icon": IconAsset,
				},
				"definition": payload,
			},
		},
	}, nil
}
