package controller

import (
	"context"
	"reflect"
	"testing"

	monitoringv2alpha1 "github.com/whatap/whatap-operator/api/v2alpha1"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type webhookCountingClient struct {
	client.Client
	updates int
}

func (c *webhookCountingClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if _, ok := obj.(*admissionregistrationv1.MutatingWebhookConfiguration); ok {
		c.updates++
	}
	return c.Client.Update(ctx, obj, opts...)
}

func webhookReconcileFixture(t *testing.T) (*WhatapAgentReconciler, *monitoringv2alpha1.WhatapAgent, *webhookCountingClient) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := monitoringv2alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := admissionregistrationv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := &webhookCountingClient{Client: fake.NewClientBuilder().WithScheme(scheme).Build()}
	r := &WhatapAgentReconciler{Client: c, Scheme: scheme, DefaultNamespace: "whatap-monitoring", WebhookCABundle: []byte("test-ca")}
	cr := &monitoringv2alpha1.WhatapAgent{ObjectMeta: metav1.ObjectMeta{Name: "whatap", UID: "policy-uid"}}
	cr.Spec.Features.KubeVirt.Enabled = true
	if err := r.ensureMutatingWebhookConfiguration(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	return r, cr, c
}

func readWebhookConfiguration(t *testing.T, c client.Client) *admissionregistrationv1.MutatingWebhookConfiguration {
	t.Helper()
	mwc := &admissionregistrationv1.MutatingWebhookConfiguration{}
	if err := c.Get(context.Background(), client.ObjectKey{Name: webhookConfigurationName}, mwc); err != nil {
		t.Fatal(err)
	}
	return mwc
}

// applyWebhookDefaults models the API defaults, including rule scope and the
// empty object selector in addition to the commonly visible webhook defaults.
func applyWebhookDefaults(mwc *admissionregistrationv1.MutatingWebhookConfiguration) {
	for i := range mwc.Webhooks {
		wh := &mwc.Webhooks[i]
		match := admissionregistrationv1.Equivalent
		reinvoke := admissionregistrationv1.NeverReinvocationPolicy
		port, timeout := int32(443), int32(10)
		wh.MatchPolicy = &match
		wh.ReinvocationPolicy = &reinvoke
		wh.ClientConfig.Service.Port = &port
		if wh.NamespaceSelector == nil {
			wh.NamespaceSelector = &metav1.LabelSelector{}
		}
		if wh.ObjectSelector == nil {
			wh.ObjectSelector = &metav1.LabelSelector{}
		}
		if wh.TimeoutSeconds == nil {
			wh.TimeoutSeconds = &timeout
		}
		for j := range wh.Rules {
			if wh.Rules[j].Scope == nil {
				scope := admissionregistrationv1.AllScopes
				wh.Rules[j].Scope = &scope
			}
		}
	}
}

func TestWebhookReconcileUpdatesCABundle(t *testing.T) {
	r, cr, c := webhookReconcileFixture(t)
	r.WebhookCABundle = []byte("rotated-test-ca")
	if err := r.ensureMutatingWebhookConfiguration(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if c.updates != 1 {
		t.Errorf("CA rotation issued %d updates, want 1", c.updates)
	}
	got := readWebhookConfiguration(t, c)
	if len(got.Webhooks) != 4 {
		t.Fatalf("got %d webhooks, want 4", len(got.Webhooks))
	}
	for _, wh := range got.Webhooks {
		if string(wh.ClientConfig.CABundle) != "rotated-test-ca" {
			t.Errorf("%s: stale CA bundle", wh.Name)
		}
	}
}

func TestWebhookReconcileRepairsManagedFields(t *testing.T) {
	r, cr, c := webhookReconcileFixture(t)
	want := readWebhookConfiguration(t, c)
	mwc := want.DeepCopy()
	for i := range mwc.Webhooks {
		wh := &mwc.Webhooks[i]
		wh.ClientConfig = admissionregistrationv1.WebhookClientConfig{URL: strPtr("https://example.invalid/stale")}
		wh.Rules = nil
		wh.FailurePolicy = nil
		wh.SideEffects = nil
		wh.AdmissionReviewVersions = []string{"v1beta1"}
		if i >= 2 {
			timeout := int32(30)
			wh.TimeoutSeconds = &timeout
			wh.ObjectSelector = &metav1.LabelSelector{}
		}
	}
	if err := c.Update(context.Background(), mwc); err != nil {
		t.Fatal(err)
	}
	c.updates = 0
	if err := r.ensureMutatingWebhookConfiguration(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if c.updates != 1 {
		t.Errorf("managed field repair issued %d updates, want 1", c.updates)
	}
	got := readWebhookConfiguration(t, c)
	if !reflect.DeepEqual(want.Webhooks, got.Webhooks) {
		t.Error("managed webhook fields or ordering were not restored")
	}
}

func TestWebhookReconcileDefaultedObjectDoesNotUpdate(t *testing.T) {
	r, cr, c := webhookReconcileFixture(t)
	mwc := readWebhookConfiguration(t, c)
	applyWebhookDefaults(mwc)
	if err := c.Update(context.Background(), mwc); err != nil {
		t.Fatal(err)
	}
	c.updates = 0
	for range 2 {
		if err := r.ensureMutatingWebhookConfiguration(context.Background(), cr); err != nil {
			t.Fatal(err)
		}
	}
	if c.updates != 0 {
		t.Errorf("defaulted object issued %d updates, want 0", c.updates)
	}
	got := readWebhookConfiguration(t, c)
	for i := range mwc.Webhooks {
		if !reflect.DeepEqual(mwc.Webhooks[i], got.Webhooks[i]) {
			t.Errorf("%s: API defaults changed", mwc.Webhooks[i].Name)
		}
	}
}

func TestWebhookReconcilePreservesNamespaceSelectors(t *testing.T) {
	r, cr, c := webhookReconcileFixture(t)
	mwc := readWebhookConfiguration(t, c)
	selector := &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{Key: "control-plane", Operator: metav1.LabelSelectorOpNotIn, Values: []string{"true"}}}}
	for i := range mwc.Webhooks {
		mwc.Webhooks[i].NamespaceSelector = selector.DeepCopy()
	}
	if err := c.Update(context.Background(), mwc); err != nil {
		t.Fatal(err)
	}
	if err := r.ensureMutatingWebhookConfiguration(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	got := readWebhookConfiguration(t, c)
	if len(got.Webhooks) != 4 {
		t.Fatalf("got %d webhooks, want 4", len(got.Webhooks))
	}
	for _, wh := range got.Webhooks {
		if !reflect.DeepEqual(wh.NamespaceSelector, selector) {
			t.Errorf("%s: namespaceSelector lost: %#v", wh.Name, wh.NamespaceSelector)
		}
	}
	c.updates = 0
	if err := r.ensureMutatingWebhookConfiguration(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if c.updates != 0 {
		t.Errorf("unchanged reconcile issued %d updates", c.updates)
	}
}
