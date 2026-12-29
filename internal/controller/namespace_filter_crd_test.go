package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	monitoringv2alpha1 "github.com/whatap/whatap-operator/api/v2alpha1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"
)

var (
	validNamespacePatterns   = []string{"a", "kube-system", "team-1", "0ops", "*", "prod-*", "*-batch", "a*b*c"}
	invalidNamespacePatterns = []string{"", " ", "a,b", "a, b", "a b", " a", "a ", "a\n", "Prod", "a_b", "a.b", "a/b", "team?", "[ab]", "한글"}
)

func TestNamespaceFilterCRD(t *testing.T) {
	for _, path := range []string{
		"../../config/crd/bases/monitoring.whatap.com_whatapagents.yaml",
		"../../manifests/crd.yaml",
	} {
		t.Run(path, func(t *testing.T) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var crd apiextensionsv1.CustomResourceDefinition
			if err := yaml.Unmarshal(data, &crd); err != nil {
				t.Fatal(err)
			}
			if len(crd.Spec.Versions) != 1 || crd.Spec.Versions[0].Name != "v2alpha1" {
				t.Fatalf("unexpected CRD versions: %d", len(crd.Spec.Versions))
			}
			k8sAgent := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties["spec"].Properties["features"].Properties["k8sAgent"]
			filter, ok := k8sAgent.Properties["namespaceFilter"]
			if !ok {
				t.Fatal("namespaceFilter schema missing")
			}
			for _, name := range k8sAgent.Required {
				if name == "namespaceFilter" {
					t.Error("namespaceFilter must stay optional for existing CRs")
				}
			}
			if filter.Type != "object" || len(filter.Required) != 0 || len(filter.Properties) != 2 {
				t.Errorf("unexpected namespaceFilter schema: type %q, required %v, %d properties", filter.Type, filter.Required, len(filter.Properties))
			}
			// A default would be written into every stored CR and restart its agents.
			// CEL rules (x-kubernetes-validations) do not work on Kubernetes 1.19.
			encoded, err := json.Marshal(filter)
			if err != nil {
				t.Fatal(err)
			}
			for _, banned := range []string{`"default":`, `"x-kubernetes-validations":`} {
				if strings.Contains(string(encoded), banned) {
					t.Errorf("namespaceFilter schema contains %s", banned)
				}
			}
			for _, field := range []string{"include", "exclude"} {
				list, ok := filter.Properties[field]
				if !ok || list.Type != "array" || list.Items == nil || list.Items.Schema == nil || list.Items.Schema.Type != "string" {
					t.Errorf("%s is not a string list", field)
					continue
				}
				re, err := regexp.Compile(list.Items.Schema.Pattern)
				if err != nil || list.Items.Schema.Pattern == "" {
					t.Errorf("%s: item pattern %q: %v", field, list.Items.Schema.Pattern, err)
					continue
				}
				for _, value := range validNamespacePatterns {
					if !re.MatchString(value) {
						t.Errorf("%s rejects %q", field, value)
					}
				}
				for _, value := range invalidNamespacePatterns {
					if re.MatchString(value) {
						t.Errorf("%s accepts %q", field, value)
					}
				}
			}
		})
	}
}

// This starts an isolated local API server, never the user's kubeconfig/cluster.
func TestNamespaceFilterAPIServer(t *testing.T) {
	assets := os.Getenv("KUBEBUILDER_ASSETS")
	if assets == "" {
		t.Skip("run make test to supply local envtest binaries")
	}
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := monitoringv2alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	env := &envtest.Environment{
		UseExistingCluster: boolPtr(false), BinaryAssetsDirectory: assets,
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true, Scheme: scheme,
		ControlPlaneStartTimeout: 40 * time.Second, ControlPlaneStopTimeout: 20 * time.Second,
	}
	cfg, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Error(err)
		}
	})
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	created := 0
	create := func(filter map[string]interface{}) (*unstructured.Unstructured, error) {
		created++
		k8sAgent := map[string]interface{}{
			"masterAgent": map[string]interface{}{"enabled": true}, "nodeAgent": map[string]interface{}{"enabled": true},
			"gpuMonitoring": map[string]interface{}{"enabled": false},
		}
		if filter != nil {
			k8sAgent["namespaceFilter"] = filter
		}
		cr := &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "monitoring.whatap.com/v2alpha1", "kind": "WhatapAgent",
			"metadata": map[string]interface{}{"name": fmt.Sprintf("namespace-filter-%d", created)},
			"spec":     map[string]interface{}{"features": map[string]interface{}{"k8sAgent": k8sAgent}},
		}}
		return cr, c.Create(ctx, cr)
	}

	valid := make([]interface{}, 0, len(validNamespacePatterns))
	for _, value := range validNamespacePatterns {
		valid = append(valid, value)
	}
	for _, field := range []string{"include", "exclude"} {
		cr, err := create(map[string]interface{}{field: valid})
		if err != nil {
			t.Fatalf("%s: API server rejected valid patterns: %v", field, err)
		}
		stored, _, _ := unstructured.NestedSlice(cr.Object, "spec", "features", "k8sAgent", "namespaceFilter", field)
		if !reflect.DeepEqual(stored, valid) {
			t.Errorf("%s stored as %v, want %v", field, stored, valid)
		}
		for _, value := range invalidNamespacePatterns {
			if _, err := create(map[string]interface{}{field: []interface{}{value}}); !apierrors.IsInvalid(err) {
				t.Errorf("%s: API server accepted %q: %v", field, value, err)
			}
		}
	}
	cr, err := create(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, _ := unstructured.NestedFieldNoCopy(cr.Object, "spec", "features", "k8sAgent", "namespaceFilter"); found {
		t.Error("API server added namespaceFilter to a CR that omits it")
	}

	// metadata.generation moves only when the spec changes, that is, when the agents roll out again.
	const ns = "namespace-filter-envtest"
	if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatal(err)
	}
	r := &WhatapAgentReconciler{Client: c, Scheme: scheme, DefaultNamespace: ns}
	original := map[string]corev1.PodTemplateSpec{}
	for i, step := range []struct {
		filter         string
		wantGeneration int64
	}{
		{filter: `null`, wantGeneration: 1},
		{filter: `null`, wantGeneration: 1},
		{filter: `{"include":[],"exclude":[]}`, wantGeneration: 1},
		{filter: `{"include":["b","a"],"exclude":["c"]}`, wantGeneration: 2},
		{filter: `{"include":["a","b","a"],"exclude":["c"]}`, wantGeneration: 2},
		{filter: `null`, wantGeneration: 3},
	} {
		objects := reconcileNamespaceFilter(t, r, namespaceFilterCR(t, `{"namespaceFilter":`+step.filter+`}`), []string{"whatap-node-agent"})
		for name, obj := range objects {
			if got := obj.GetGeneration(); got != step.wantGeneration {
				t.Errorf("step %d %s: %s generation = %d, want %d", i, step.filter, name, got, step.wantGeneration)
			}
			if i == 0 {
				original[name] = workloadTemplate(t, obj)
			}
			if step.filter == `null` && !reflect.DeepEqual(workloadTemplate(t, obj), original[name]) {
				t.Errorf("step %d: %s pod template differs from the one without namespaceFilter", i, name)
			}
		}
	}
}
