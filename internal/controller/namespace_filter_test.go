package controller

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/go-logr/logr"
	monitoringv2alpha1 "github.com/whatap/whatap-operator/api/v2alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	namespaceIncludeEnv = "WHATAP_NAMESPACE_INCLUDE"
	namespaceExcludeEnv = "WHATAP_NAMESPACE_EXCLUDE"
)

// namespaceFilterCR builds a CR from spec.features.k8sAgent JSON, the way the API server delivers it.
func namespaceFilterCR(t *testing.T, k8sAgentJSON string) *monitoringv2alpha1.WhatapAgent {
	t.Helper()
	cr := &monitoringv2alpha1.WhatapAgent{ObjectMeta: metav1.ObjectMeta{Name: "whatap", UID: types.UID("test-whatap")}}
	if err := json.Unmarshal([]byte(k8sAgentJSON), &cr.Spec.Features.K8sAgent); err != nil {
		t.Fatal(err)
	}
	return cr
}

func namespaceFilterSpecs(cr *monitoringv2alpha1.WhatapAgent) (appsv1.DeploymentSpec, appsv1.DaemonSetSpec) {
	res := &corev1.ResourceRequirements{}
	return getMasterAgentDeploymentSpec("test-image", res, cr),
		getNodeAgentDaemonSetSpec("test-image", res, cr, "whatap-node-agent", cr.Spec.Features.K8sAgent.GpuMonitoring.Enabled)
}

func containerEnvs(t *testing.T, containers []corev1.Container, name string) []corev1.EnvVar {
	t.Helper()
	for _, c := range containers {
		if c.Name == name {
			return c.Env
		}
	}
	t.Fatalf("container %s not found", name)
	return nil
}

func masterAndNodeAgentEnvs(t *testing.T, cr *monitoringv2alpha1.WhatapAgent) map[string][]corev1.EnvVar {
	t.Helper()
	master, node := namespaceFilterSpecs(cr)
	return map[string][]corev1.EnvVar{
		"master": containerEnvs(t, master.Template.Spec.Containers, "whatap-master-agent"),
		"node":   containerEnvs(t, node.Template.Spec.Containers, "whatap-node-agent"),
	}
}

// effectiveEnv returns the value the container sees: kubelet lets the last declaration of a name win.
func effectiveEnv(envs []corev1.EnvVar, name string) (value string, found bool) {
	for _, e := range envs {
		if e.Name == name {
			value, found = e.Value, true
		}
	}
	return value, found
}

func envNames(envs []corev1.EnvVar) []string {
	names := make([]string, 0, len(envs))
	for _, e := range envs {
		names = append(names, e.Name)
	}
	return names
}

func TestNamespaceFilterEnvPassedToMasterAndNodeAgent(t *testing.T) {
	const absent = "<absent>"
	tests := []struct {
		name        string
		k8sAgent    string
		wantInclude string
		wantExclude string
	}{
		{name: "include only", k8sAgent: `{"namespaceFilter":{"include":["team-a"]}}`, wantInclude: "team-a", wantExclude: absent},
		{name: "exclude only", k8sAgent: `{"namespaceFilter":{"exclude":["kube-*"]}}`, wantInclude: absent, wantExclude: "kube-*"},
		{name: "include and exclude", k8sAgent: `{"namespaceFilter":{"include":["prod-*"],"exclude":["prod-batch"]}}`, wantInclude: "prod-*", wantExclude: "prod-batch"},
		{name: "sorted without duplicates", k8sAgent: `{"namespaceFilter":{"include":["b","a","b","*-c"],"exclude":["z","y","z"]}}`, wantInclude: "*-c,a,b", wantExclude: "y,z"},
		{name: "gpu monitoring disabled", k8sAgent: `{"gpuMonitoring":{"enabled":false},"namespaceFilter":{"include":["a"],"exclude":["b"]}}`, wantInclude: "a", wantExclude: "b"},
		{name: "gpu monitoring enabled", k8sAgent: `{"gpuMonitoring":{"enabled":true,"groupLabel":"prjId"},"namespaceFilter":{"include":["a"],"exclude":["b"]}}`, wantInclude: "a", wantExclude: "b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cr := namespaceFilterCR(t, tt.k8sAgent)
			before := cr.DeepCopy()
			for agent, envs := range masterAndNodeAgentEnvs(t, cr) {
				for name, want := range map[string]string{namespaceIncludeEnv: tt.wantInclude, namespaceExcludeEnv: tt.wantExclude} {
					got, ok := effectiveEnv(envs, name)
					if !ok {
						got = absent
					}
					if got != want {
						t.Errorf("%s: %s = %q, want %q", agent, name, got, want)
					}
				}
			}
			_, node := namespaceFilterSpecs(cr)
			for _, name := range envNames(containerEnvs(t, node.Template.Spec.Containers, "whatap-node-helper")) {
				if name == namespaceIncludeEnv || name == namespaceExcludeEnv {
					t.Errorf("node helper must not receive %s", name)
				}
			}
			// The CR comes from the shared informer cache, so sorting must not reorder it.
			if !reflect.DeepEqual(before, cr) {
				t.Error("building the agent specs modified the CR")
			}
		})
	}
}

// Upgrading the operator must not restart agents of a CR that does not use namespaceFilter.
// The names below are the env list generated before the field existed.
func TestNamespaceFilterUnsetKeepsAgentSpecs(t *testing.T) {
	wantMaster := []string{"WHATAP_LICENSE", "WHATAP_HOST", "WHATAP_PORT", "WHATAP_MEM_LIMIT", "collect_custom_resources"}
	wantNode := []string{"NODE_IP", "NODE_NAME", "WHATAP_LICENSE", "WHATAP_HOST", "WHATAP_PORT", "WHATAP_MEM_LIMIT", "HOST_PREFIX", "whatap_server_agent_enabled"}
	baseMaster, baseNode := namespaceFilterSpecs(namespaceFilterCR(t, `{}`))

	for _, k8sAgent := range []string{
		`{}`,
		`{"namespaceFilter":null}`,
		`{"namespaceFilter":{}}`,
		`{"namespaceFilter":{"include":[],"exclude":[]}}`,
	} {
		t.Run(k8sAgent, func(t *testing.T) {
			cr := namespaceFilterCR(t, k8sAgent)
			envs := masterAndNodeAgentEnvs(t, cr)
			if got := envNames(envs["master"]); !reflect.DeepEqual(got, wantMaster) {
				t.Errorf("master envs = %v, want %v", got, wantMaster)
			}
			if got := envNames(envs["node"]); !reflect.DeepEqual(got, wantNode) {
				t.Errorf("node envs = %v, want %v", got, wantNode)
			}
			master, node := namespaceFilterSpecs(cr)
			if !reflect.DeepEqual(master, baseMaster) {
				t.Error("master Deployment spec changed")
			}
			if !reflect.DeepEqual(node, baseNode) {
				t.Error("node DaemonSet spec changed")
			}
		})
	}
}

// Directly configured envs win over namespaceFilter, exactly as they do for gpuMonitoring.groupLabel.
func TestNamespaceFilterUserEnvPrecedenceMatchesGpuGroupLabel(t *testing.T) {
	const (
		filter = `"gpuMonitoring":{"enabled":true,"groupLabel":"cr"},"namespaceFilter":{"include":["cr"],"exclude":["cr"]}`
		envs   = `[{"name":"WHATAP_GPU_GROUP_LABEL","value":"user"},{"name":"WHATAP_NAMESPACE_INCLUDE","value":"user"},{"name":"WHATAP_NAMESPACE_EXCLUDE","value":"user"}]`
		other  = `[{"name":"TZ","value":"Asia/Seoul"}]`
	)
	tests := []struct {
		name       string
		k8sAgent   string
		wantMaster string
		wantNode   string
	}{
		{name: "no user envs", k8sAgent: `{` + filter + `}`, wantMaster: "cr", wantNode: "cr"},
		{name: "masterAgent.envs", k8sAgent: `{` + filter + `,"masterAgent":{"envs":` + envs + `}}`, wantMaster: "user", wantNode: "cr"},
		{name: "nodeAgent.envs", k8sAgent: `{` + filter + `,"nodeAgent":{"envs":` + envs + `}}`, wantMaster: "cr", wantNode: "user"},
		{name: "container envs", k8sAgent: `{` + filter + `,"masterAgent":{"masterAgentContainer":{"envs":` + envs + `}},"nodeAgent":{"nodeAgentContainer":{"envs":` + envs + `}}}`, wantMaster: "user", wantNode: "user"},
		// Container envs replace the component envs as a whole, so the CR field applies again.
		{name: "container envs hide component envs", k8sAgent: `{` + filter + `,"masterAgent":{"envs":` + envs + `,"masterAgentContainer":{"envs":` + other + `}},"nodeAgent":{"envs":` + envs + `,"nodeAgentContainer":{"envs":` + other + `}}}`, wantMaster: "cr", wantNode: "cr"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			agents := masterAndNodeAgentEnvs(t, namespaceFilterCR(t, tt.k8sAgent))
			for agent, want := range map[string]string{"master": tt.wantMaster, "node": tt.wantNode} {
				for _, name := range []string{"WHATAP_GPU_GROUP_LABEL", namespaceIncludeEnv, namespaceExcludeEnv} {
					if got, _ := effectiveEnv(agents[agent], name); got != want {
						t.Errorf("%s: %s = %q, want %q", agent, name, got, want)
					}
				}
			}
		})
	}

	t.Run("each variable is overridden on its own", func(t *testing.T) {
		cr := namespaceFilterCR(t, `{"namespaceFilter":{"include":["cr"],"exclude":["cr"]},"nodeAgent":{"envs":[{"name":"WHATAP_NAMESPACE_EXCLUDE","value":"user"}]}}`)
		envs := masterAndNodeAgentEnvs(t, cr)["node"]
		if got, _ := effectiveEnv(envs, namespaceIncludeEnv); got != "cr" {
			t.Errorf("include = %q, want cr", got)
		}
		if got, _ := effectiveEnv(envs, namespaceExcludeEnv); got != "user" {
			t.Errorf("exclude = %q, want user", got)
		}
	})
}

func TestNamespaceFilterReconciliation(t *testing.T) {
	for name, gpu := range map[string]string{
		"gpu disabled":        `{"enabled":false}`,
		"separate gpu agents": `{"enabled":true,"nodeSelector":{"accelerator":"nvidia"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, monitoringv2alpha1.AddToScheme} {
				if err := add(scheme); err != nil {
					t.Fatal(err)
				}
			}
			r := &WhatapAgentReconciler{Client: fake.NewClientBuilder().WithScheme(scheme).Build(), Scheme: scheme, DefaultNamespace: "whatap-monitoring"}
			daemonSets := []string{"whatap-node-agent"}
			if name == "separate gpu agents" {
				daemonSets = append(daemonSets, "whatap-node-agent-gpu")
			}
			apply := func(filter string) map[string]client.Object {
				return reconcileNamespaceFilter(t, r, namespaceFilterCR(t, `{"gpuMonitoring":`+gpu+`,"namespaceFilter":`+filter+`}`), daemonSets)
			}

			original := apply(`null`)
			filtered := apply(`{"include":["b","a"],"exclude":["c"]}`)
			for workload, obj := range filtered {
				envs := workloadAgentEnvs(t, obj)
				include, _ := effectiveEnv(envs, namespaceIncludeEnv)
				exclude, _ := effectiveEnv(envs, namespaceExcludeEnv)
				if include != "a,b" || exclude != "c" {
					t.Errorf("%s: include = %q, exclude = %q", workload, include, exclude)
				}
			}
			for workload, obj := range apply(`{"include":["a","b","a"],"exclude":["c"]}`) {
				if obj.GetResourceVersion() != filtered[workload].GetResourceVersion() {
					t.Errorf("%s: reordering the list updated the workload", workload)
				}
			}
			for workload, obj := range apply(`null`) {
				if got, want := workloadTemplate(t, obj), workloadTemplate(t, original[workload]); !reflect.DeepEqual(got, want) {
					t.Errorf("%s: removing namespaceFilter did not restore the pod template\ngot  %v\nwant %v", workload, envNames(workloadAgentEnvs(t, obj)), envNames(workloadAgentEnvs(t, original[workload])))
				}
			}
		})
	}
}

func reconcileNamespaceFilter(t *testing.T, r *WhatapAgentReconciler, cr *monitoringv2alpha1.WhatapAgent, daemonSets []string) map[string]client.Object {
	t.Helper()
	ctx := context.Background()
	if err := createOrUpdateMasterAgent(ctx, r, logr.Discard(), cr); err != nil {
		t.Fatal(err)
	}
	if err := createOrUpdateNodeAgent(ctx, r, logr.Discard(), cr); err != nil {
		t.Fatal(err)
	}
	objects := map[string]client.Object{"whatap-master-agent": &appsv1.Deployment{}}
	for _, name := range daemonSets {
		objects[name] = &appsv1.DaemonSet{}
	}
	for name, obj := range objects {
		if err := r.Get(ctx, types.NamespacedName{Namespace: r.DefaultNamespace, Name: name}, obj); err != nil {
			t.Fatal(err)
		}
	}
	return objects
}

func workloadTemplate(t *testing.T, obj client.Object) corev1.PodTemplateSpec {
	t.Helper()
	switch workload := obj.(type) {
	case *appsv1.Deployment:
		return workload.Spec.Template
	case *appsv1.DaemonSet:
		return workload.Spec.Template
	}
	t.Fatalf("unexpected workload %T", obj)
	return corev1.PodTemplateSpec{}
}

func workloadAgentEnvs(t *testing.T, obj client.Object) []corev1.EnvVar {
	t.Helper()
	container := "whatap-node-agent"
	if _, ok := obj.(*appsv1.Deployment); ok {
		container = "whatap-master-agent"
	}
	return containerEnvs(t, workloadTemplate(t, obj).Spec.Containers, container)
}
