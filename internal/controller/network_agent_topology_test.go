package controller

import (
	"context"
	"os"
	"reflect"
	"testing"

	monitoringv2alpha1 "github.com/whatap/whatap-operator/api/v2alpha1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/yaml"
)

// Literal on purpose: the production helper must not define its own expectation.
var wantNetworkAgentRules = []rbacv1.PolicyRule{
	{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list", "watch"}},
	{APIGroups: []string{"apps"}, Resources: []string{"replicasets"}, Verbs: []string{"get", "list", "watch"}},
	{APIGroups: []string{"batch"}, Resources: []string{"jobs"}, Verbs: []string{"get", "list", "watch"}},
}

func networkAgentRole(t *testing.T, r *WhatapAgentReconciler, cr *monitoringv2alpha1.WhatapAgent) *rbacv1.ClusterRole {
	t.Helper()
	role := &rbacv1.ClusterRole{}
	if err := r.Get(context.Background(), client.ObjectKey{Name: networkAgentName + "-" + string(cr.UID)}, role); err != nil {
		t.Fatal(err)
	}
	return role
}

func TestNetworkAgentRoleAllowsTopologyOwners(t *testing.T) {
	r, cr := networkFixture(t, `{"enabled":true,"image":"example.invalid/network:v1"}`)
	if err := r.reconcileNetworkAgent(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	role := networkAgentRole(t, r, cr)
	if !reflect.DeepEqual(role.Rules, wantNetworkAgentRules) || role.AggregationRule != nil {
		t.Fatalf("network agent role rules = %+v", role.Rules)
	}
	before := role.ResourceVersion
	if err := r.reconcileNetworkAgent(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if networkAgentRole(t, r, cr).ResourceVersion != before {
		t.Fatal("role rules are not deterministic across reconciles")
	}
}

func TestNetworkAgentRoleUpgradeReplacesPodOnlyRules(t *testing.T) {
	r, cr := networkFixture(t, `{"enabled":true,"image":"example.invalid/network:v1"}`)
	old := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: networkAgentName + "-" + string(cr.UID)},
		Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list", "watch"}},
		},
		AggregationRule: &rbacv1.AggregationRule{ClusterRoleSelectors: []metav1.LabelSelector{{MatchLabels: map[string]string{"stale": "true"}}}},
	}
	if err := controllerutil.SetControllerReference(cr, old, r.Scheme); err != nil {
		t.Fatal(err)
	}
	if err := r.Create(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileNetworkAgent(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	role := networkAgentRole(t, r, cr)
	if !reflect.DeepEqual(role.Rules, wantNetworkAgentRules) || role.AggregationRule != nil {
		t.Fatalf("existing Pod-only role not upgraded: %+v", role.Rules)
	}
}

// The API server rejects a role that grants more than the operator holds, so
// the generated manager role must cover every network agent rule.
func TestNetworkAgentRoleWithinGeneratedManagerRole(t *testing.T) {
	data, err := os.ReadFile("../../config/rbac/role.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var manager rbacv1.ClusterRole
	if err := yaml.Unmarshal(data, &manager); err != nil {
		t.Fatal(err)
	}
	has := func(group, resource, verb string) bool {
		for _, rule := range manager.Rules {
			if reflect.DeepEqual(rule.APIGroups, []string{group}) && contains(rule.Resources, resource) && contains(rule.Verbs, verb) {
				return true
			}
		}
		return false
	}
	for _, rule := range wantNetworkAgentRules {
		for _, verb := range rule.Verbs {
			if !has(rule.APIGroups[0], rule.Resources[0], verb) {
				t.Errorf("manager role lacks %s %q/%s, so it cannot grant it", verb, rule.APIGroups[0], rule.Resources[0])
			}
		}
	}
}

func TestNetworkAgentTopologySummaryDefault(t *testing.T) {
	const name = "WHATAP_TOPOLOGY_SUMMARY"
	cases := []struct {
		name, env string
		want      []corev1.EnvVar // every entry named WHATAP_TOPOLOGY_SUMMARY, in order
		index     int             // position of the first such entry
	}{
		{"omitted", ``, []corev1.EnvVar{{Name: name, Value: "true"}}, 7},
		{"other-user-env-after-default", `,"env":[{"name":"CUSTOM","value":"1"}]`, []corev1.EnvVar{{Name: name, Value: "true"}}, 7},
		{"user-false-wins", `,"env":[{"name":"CUSTOM","value":"1"},{"name":"WHATAP_TOPOLOGY_SUMMARY","value":"false"}]`, []corev1.EnvVar{{Name: name, Value: "false"}}, 8},
		{"user-true-once", `,"env":[{"name":"WHATAP_TOPOLOGY_SUMMARY","value":"true"}]`, []corev1.EnvVar{{Name: name, Value: "true"}}, 7},
		{"user-empty-wins", `,"env":[{"name":"WHATAP_TOPOLOGY_SUMMARY"}]`, []corev1.EnvVar{{Name: name}}, 7},
		{"user-source-wins", `,"env":[{"name":"WHATAP_TOPOLOGY_SUMMARY","valueFrom":{"configMapKeyRef":{"name":"network","key":"topology"}}}]`,
			[]corev1.EnvVar{{Name: name, ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "network"}, Key: "topology"}}}}, 7},
		{"user-duplicates-kept", `,"env":[{"name":"WHATAP_TOPOLOGY_SUMMARY","value":"true"},{"name":"WHATAP_TOPOLOGY_SUMMARY","value":"false"}]`,
			[]corev1.EnvVar{{Name: name, Value: "true"}, {Name: name, Value: "false"}}, 7},
		// envFrom values cannot be inspected; the explicit default takes precedence.
		{"envfrom-only", `,"envFrom":[{"configMapRef":{"name":"network"}}]`, []corev1.EnvVar{{Name: name, Value: "true"}}, 7},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, cr := networkFixture(t, `{"enabled":true,"image":"example.invalid/network:v1"`+tc.env+`}`)
			if err := r.reconcileNetworkAgent(context.Background(), cr); err != nil {
				t.Fatal(err)
			}
			env := networkDS(t, r).Spec.Template.Spec.Containers[0].Env
			var got []corev1.EnvVar
			first := -1
			for i, entry := range env {
				if entry.Name == name {
					got = append(got, entry)
					if first < 0 {
						first = i
					}
				}
			}
			if !reflect.DeepEqual(got, tc.want) || first != tc.index {
				t.Fatalf("topology env = %+v at %d, want %+v at %d", got, first, tc.want, tc.index)
			}
			if env[6].Name != "GOMEMLIMIT" {
				t.Fatal("managed env order changed")
			}
		})
	}
}
