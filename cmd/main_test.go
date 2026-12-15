package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const testService = "whatap-admission-controller"
const testNamespace = "operator-test"

func certificateSecret(t *testing.T) *corev1.Secret {
	t.Helper()
	ca, caKey, cert, key, err := generateSelfSignedCert(testService, testNamespace)
	if err != nil {
		t.Fatal(err)
	}
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "whatap-webhook-certificate", Namespace: testNamespace}, Data: map[string][]byte{
		"cert.pem": ca, "key.pem": caKey, "tls.crt": cert, "tls.key": key,
	}}
}

func TestLoadOrGenerateWebhookCertificateReusesSecret(t *testing.T) {
	secret := certificateSecret(t)
	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret).Build()
	ca, caKey, cert, key, err := loadOrGenerateWebhookCertificate(context.Background(), reader, testService, testNamespace)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string][]byte{"cert.pem": ca, "key.pem": caKey, "tls.crt": cert, "tls.key": key} {
		if !bytes.Equal(got, secret.Data[name]) {
			t.Errorf("%s was regenerated instead of reused", name)
		}
	}
	if _, err := tls.X509KeyPair(cert, key); err != nil {
		t.Fatal(err)
	}
}
