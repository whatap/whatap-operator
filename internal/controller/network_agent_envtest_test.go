package controller

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	monitoringv2alpha1 "github.com/whatap/whatap-operator/api/v2alpha1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/yaml"
)

// This starts an isolated local API server, never the user's kubeconfig/cluster.
// make test supplies the pinned envtest binaries through KUBEBUILDER_ASSETS.
func TestNetworkAgentAPIServerLifecycle(t *testing.T) {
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
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ns := "network-agent-envtest"
	if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatal(err)
	}
	cr := &monitoringv2alpha1.WhatapAgent{ObjectMeta: metav1.ObjectMeta{Name: "network-envtest"}}
	cr.Spec.Features.NetworkAgent = monitoringv2alpha1.NetworkAgentSpec{Enabled: true, Image: "example.invalid/network:v1", Stdout: "none", LogLevel: "info", LogInterval: "1m"}
	cr.Spec.Features.NetworkAgent.Tolerations = []corev1.Toleration{{Key: "canary", Value: "true", Effect: corev1.TaintEffectNoSchedule}}
	if err := json.Unmarshal([]byte(networkEnvFeature), &cr.Spec.Features.NetworkAgent); err != nil {
		t.Fatal(err)
	}
	var wantedFields map[string]json.RawMessage
	_ = json.Unmarshal([]byte(networkEnvFeature), &wantedFields)
	if err := c.Create(ctx, cr); err != nil {
		t.Fatal(err)
	}
	stored := &monitoringv2alpha1.WhatapAgent{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(cr), stored); err != nil {
		t.Fatal(err)
	}
	logging := stored.Spec.Features.NetworkAgent
	persistedEnv, _ := json.Marshal(logging)
	var persistedFields map[string]json.RawMessage
	_ = json.Unmarshal(persistedEnv, &persistedFields)
	for _, field := range []string{"env", "envFrom"} {
		if !reflect.DeepEqual(persistedFields[field], wantedFields[field]) {
			t.Fatalf("API server pruned or changed networkAgent.%s", field)
		}
	}

	if logging.Stdout != "none" || logging.LogLevel != "info" || logging.LogInterval != "1m" {
		t.Fatal("API server pruned or changed networkAgent logging fields")
	}
	for _, field := range []string{"stdout", "logLevel"} {
		invalid := stored.DeepCopy()
		invalid.ObjectMeta = metav1.ObjectMeta{Name: "network-invalid-" + strings.ToLower(field)}
		if field == "stdout" {
			invalid.Spec.Features.NetworkAgent.Stdout = "off"
		} else {
			invalid.Spec.Features.NetworkAgent.LogLevel = "verbose"
		}
		if err := c.Create(ctx, invalid); !apierrors.IsInvalid(err) {
			t.Fatalf("API server accepted invalid logging %s: %v", field, err)
		}
	}
	r := &WhatapAgentReconciler{Client: c, Scheme: scheme, DefaultNamespace: ns}
	if err := r.reconcileNetworkAgent(ctx, cr); err != nil {
		t.Fatal(err)
	}
	first := networkDS(t, r)
	role := &rbacv1.ClusterRole{}
	roleKey := client.ObjectKey{Name: networkAgentName + "-" + string(cr.UID)}
	if err := c.Get(ctx, roleKey, role); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(role.Rules, wantNetworkAgentRules) {
		t.Fatalf("API server stored network agent rules %+v", role.Rules)
	}
	for i := 0; i < 3; i++ {
		if err := r.reconcileNetworkAgent(ctx, cr); err != nil {
			t.Fatal(err)
		}
	}
	storedRole := &rbacv1.ClusterRole{}
	if err := c.Get(ctx, roleKey, storedRole); err != nil {
		t.Fatal(err)
	}
	if storedRole.ResourceVersion != role.ResourceVersion {
		t.Fatal("API normalization caused repeated ClusterRole writes")
	}
	after := networkDS(t, r)
	if first.ResourceVersion != after.ResourceVersion || !reflect.DeepEqual(first.Spec, after.Spec) {
		beforeJSON, _ := json.Marshal(first.Spec)
		afterJSON, _ := json.Marshal(after.Spec)
		t.Fatalf("API defaulting caused repeated DaemonSet writes: rv %s -> %s\nbefore=%s\nafter=%s", first.ResourceVersion, after.ResourceVersion, beforeJSON, afterJSON)
	}
	checkNetworkAgentSummaryUpgrade(ctx, t, r, cr)
	cr.Spec.Features.NetworkAgent.Image = "example.invalid/network:v2"
	if err := r.reconcileNetworkAgent(ctx, cr); err != nil {
		t.Fatal(err)
	}
	if networkDS(t, r).Spec.Template.Spec.Containers[0].Image != "example.invalid/network:v2" {
		t.Fatal("image update was not persisted")
	}
	cr.Spec.Features.NetworkAgent.Enabled = false
	if err := r.reconcileNetworkAgent(ctx, cr); err != nil {
		t.Fatal(err)
	}
	for _, obj := range r.networkAgentResources(cr) {
		if err := c.Get(ctx, client.ObjectKeyFromObject(obj), obj); !apierrors.IsNotFound(err) {
			t.Fatalf("owned resource remains after disabling: %T %v", obj, err)
		}
	}
	cr.Spec.Features.NetworkAgent.Enabled = true
	if err := r.reconcileNetworkAgent(ctx, cr); err != nil {
		t.Fatal(err)
	}
	if networkDS(t, r).UID == first.UID {
		t.Fatal("reenable did not recreate the deleted DaemonSet")
	}
	// The envtest has no kubelet or DaemonSet controller, so this asserts API
	// lifecycle/defaulting, not real-kernel collection or live Pod readiness.
	checkNetworkAgentRBACEscalation(ctx, t, env, c, scheme)
}

// Exercise an in-place upgrade, not just the creation of a new DaemonSet.
func checkNetworkAgentSummaryUpgrade(ctx context.Context, t *testing.T, r *WhatapAgentReconciler, cr *monitoringv2alpha1.WhatapAgent) {
	t.Helper()
	const name = "WHATAP_TOPOLOGY_SUMMARY"
	legacy := networkDS(t, r)
	container := &legacy.Spec.Template.Spec.Containers[0]
	isSummary := func(v corev1.EnvVar) bool { return v.Name == name }
	container.Env = slices.DeleteFunc(container.Env, isSummary)
	if err := r.Update(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(networkDS(t, r).Spec.Template.Spec.Containers[0].Env, isSummary) {
		t.Fatal("legacy DaemonSet still contains the summary setting")
	}
	for _, want := range []string{"true", "false"} {
		if want == "false" {
			cr.Spec.Features.NetworkAgent.Env = append(cr.Spec.Features.NetworkAgent.Env, corev1.EnvVar{Name: name, Value: "false"})
			if err := r.Update(ctx, cr); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.reconcileNetworkAgent(ctx, cr); err != nil {
			t.Fatal(err)
		}
		updated := networkDS(t, r)
		var entries []corev1.EnvVar
		for _, v := range updated.Spec.Template.Spec.Containers[0].Env {
			if isSummary(v) {
				entries = append(entries, v)
			}
		}
		if updated.UID != legacy.UID || !reflect.DeepEqual(entries, []corev1.EnvVar{{Name: name, Value: want}}) {
			t.Fatalf("expected one %s=%s on the same DaemonSet; got %d matching entries", name, want, len(entries))
		}
		if err := r.reconcileNetworkAgent(ctx, cr); err != nil {
			t.Fatal(err)
		}
		if networkDS(t, r).ResourceVersion != updated.ResourceVersion {
			t.Fatalf("repeated DaemonSet write for %s=%s", name, want)
		}
	}
}

// A user holding only the generated manager role plus SA/RBAC writes must be
// able to create the network agent role; without the manager role the API
// server's escalation check must reject it (proving the check is active).
func checkNetworkAgentRBACEscalation(ctx context.Context, t *testing.T, env *envtest.Environment, admin client.Client, scheme *runtime.Scheme) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "config", "rbac", "role.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	manager := &rbacv1.ClusterRole{}
	if err := yaml.Unmarshal(data, manager); err != nil {
		t.Fatal(err)
	}
	manager.ObjectMeta = metav1.ObjectMeta{Name: "network-envtest-manager"}
	write := []string{"get", "create", "update", "patch"}
	writer := &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: "network-envtest-writer"}, Rules: []rbacv1.PolicyRule{
		{APIGroups: []string{""}, Resources: []string{"serviceaccounts"}, Verbs: write},
		{APIGroups: []string{rbacv1.GroupName}, Resources: []string{"clusterroles", "clusterrolebindings"}, Verbs: write},
	}}
	const user = "network-envtest-operator"
	bind := func(role *rbacv1.ClusterRole) {
		if err := admin.Create(ctx, role); err != nil {
			t.Fatal(err)
		}
		binding := &rbacv1.ClusterRoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: role.Name},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role.Name},
			Subjects:   []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: rbacv1.UserKind, Name: user}},
		}
		if err := admin.Create(ctx, binding); err != nil {
			t.Fatal(err)
		}
	}
	ns := "network-agent-escalation"
	if err := admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatal(err)
	}
	owner := &monitoringv2alpha1.WhatapAgent{ObjectMeta: metav1.ObjectMeta{Name: "network-escalation"}}
	if err := admin.Create(ctx, owner); err != nil {
		t.Fatal(err)
	}
	authn, err := env.AddUser(envtest.User{Name: user}, nil)
	if err != nil {
		t.Fatal(err)
	}
	restricted, err := client.New(authn.Config(), client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	r := &WhatapAgentReconciler{Client: restricted, Scheme: scheme, DefaultNamespace: ns}
	// RBAC changes reach the authorizer asynchronously, so poll each phase.
	poll := func(done func(error) bool) error {
		deadline := time.Now().Add(15 * time.Second)
		for {
			err := r.ensureNetworkAgentRBAC(ctx, owner)
			if done(err) || time.Now().After(deadline) {
				return err
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	bind(writer)
	escalation := func(err error) bool {
		return apierrors.IsForbidden(err) && strings.Contains(err.Error(), "not currently held")
	}
	if err := poll(func(err error) bool { return err == nil || escalation(err) }); !escalation(err) {
		t.Fatalf("escalation check not exercised without the manager role: %v", err)
	}
	bind(manager)
	if err := poll(func(err error) bool { return err == nil }); err != nil {
		t.Fatalf("generated manager role cannot grant the network agent role: %v", err)
	}
	role := &rbacv1.ClusterRole{}
	if err := admin.Get(ctx, client.ObjectKey{Name: networkAgentName + "-" + string(owner.UID)}, role); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(role.Rules, wantNetworkAgentRules) {
		t.Fatalf("restricted operator stored rules %+v", role.Rules)
	}
}
