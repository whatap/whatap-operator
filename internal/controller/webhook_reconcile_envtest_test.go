package controller

import (
	"context"
	"os"
	"testing"
	"time"

	monitoringv2alpha1 "github.com/whatap/whatap-operator/api/v2alpha1"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

func TestWebhookReconcileAPIServerDefaults(t *testing.T) {
	assets := os.Getenv("KUBEBUILDER_ASSETS")
	if assets == "" {
		t.Skip("run make test to supply local envtest binaries")
	}
	scheme := runtime.NewScheme()
	if err := monitoringv2alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := admissionregistrationv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	env := &envtest.Environment{
		UseExistingCluster: boolPtr(false), BinaryAssetsDirectory: assets,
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
	raw, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	c := &webhookCountingClient{Client: raw}
	r := &WhatapAgentReconciler{Client: c, Scheme: scheme, DefaultNamespace: "whatap-monitoring"}
	cr := &monitoringv2alpha1.WhatapAgent{ObjectMeta: metav1.ObjectMeta{Name: "whatap", UID: "policy-uid"}}
	cr.Spec.Features.KubeVirt.Enabled = true
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := r.ensureMutatingWebhookConfiguration(ctx, cr); err != nil {
		t.Fatal(err)
	}
	initial := readWebhookConfiguration(t, c)
	for _, wh := range initial.Webhooks {
		if wh.ClientConfig.Service.Port == nil || *wh.ClientConfig.Service.Port != 443 || wh.MatchPolicy == nil || wh.ReinvocationPolicy == nil || wh.NamespaceSelector == nil {
			t.Fatalf("%s: API defaults missing", wh.Name)
		}
	}
	for range 2 {
		if err := r.ensureMutatingWebhookConfiguration(ctx, cr); err != nil {
			t.Fatal(err)
		}
	}
	if c.updates != 0 {
		t.Fatalf("API-defaulted object issued %d updates", c.updates)
	}
	if got := readWebhookConfiguration(t, c); got.ResourceVersion != initial.ResourceVersion {
		t.Error("unchanged reconcile changed resourceVersion")
	}
}
