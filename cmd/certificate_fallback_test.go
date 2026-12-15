package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestLoadOrGenerateWebhookCertificateFallback(t *testing.T) {
	valid := certificateSecret(t)
	other := certificateSecret(t)
	type invalidCase struct {
		name   string
		mutate func(*corev1.Secret)
	}
	cases := []invalidCase{
		{"different CA", func(s *corev1.Secret) {
			s.Data["cert.pem"] = other.Data["cert.pem"]
			s.Data["key.pem"] = other.Data["key.pem"]
		}},
		{"CA key mismatch", func(s *corev1.Secret) { s.Data["key.pem"] = other.Data["key.pem"] }},
		{"server key mismatch", func(s *corev1.Secret) { s.Data["tls.key"] = other.Data["tls.key"] }},
	}
	for _, key := range []string{"cert.pem", "key.pem", "tls.crt", "tls.key"} {
		cases = append(cases, invalidCase{"missing " + key, func(s *corev1.Secret) { delete(s.Data, key) }})
		cases = append(cases, invalidCase{"non-PEM " + key, func(s *corev1.Secret) { s.Data[key] = []byte("not PEM") }})
	}
	for _, dns := range [][]string{{testService + "." + testNamespace + ".svc"}, {testService + "." + testNamespace + ".svc.cluster.local"}, {"*." + testNamespace + ".svc", "*." + testNamespace + ".svc.cluster.local"}} {
		cases = append(cases, invalidCase{"DNS " + dns[0], func(s *corev1.Secret) {
			rewriteServerCertificate(t, s, func(cert *x509.Certificate) { cert.DNSNames = dns })
		}})
	}
	cases = append(cases, invalidCase{"expired", func(s *corev1.Secret) {
		rewriteServerCertificate(t, s, func(cert *x509.Certificate) { cert.NotAfter = time.Now().Add(-time.Minute) })
	}})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			secret := valid.DeepCopy()
			tc.mutate(secret)
			reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret).Build()
			assertGeneratedCertificate(t, reader, valid)
		})
	}
	t.Run("absent", func(t *testing.T) {
		assertGeneratedCertificate(t, fake.NewClientBuilder().WithScheme(scheme).Build(), valid)
	})
	t.Run("wrong namespace", func(t *testing.T) {
		secret := valid.DeepCopy()
		secret.Namespace = "another-operator"
		assertGeneratedCertificate(t, fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret).Build(), valid)
	})
	t.Run("GET error", func(t *testing.T) {
		reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(valid).WithInterceptorFuncs(interceptor.Funcs{
			Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
				return errors.New("lookup failed")
			},
		}).Build()
		assertGeneratedCertificate(t, reader, valid)
	})
	t.Run("no client", func(t *testing.T) { assertGeneratedCertificate(t, nil, valid) })
}

func assertGeneratedCertificate(t *testing.T, reader client.Reader, previous *corev1.Secret) {
	t.Helper()
	ca, caKey, cert, key, err := loadOrGenerateWebhookCertificate(context.Background(), reader, testService, testNamespace)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(ca, previous.Data["cert.pem"]) || bytes.Equal(cert, previous.Data["tls.crt"]) {
		t.Fatal("invalid or unavailable Secret was reused instead of generating a new certificate")
	}
	caPair, err := tls.X509KeyPair(ca, caKey)
	if err != nil {
		t.Fatal(err)
	}
	serverPair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(caPair.Leaf)
	for _, dns := range []string{testService + "." + testNamespace + ".svc", testService + "." + testNamespace + ".svc.cluster.local"} {
		if _, err := serverPair.Leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: dns}); err != nil {
			t.Fatal(err)
		}
	}
}

func rewriteServerCertificate(t *testing.T, secret *corev1.Secret, change func(*x509.Certificate)) {
	t.Helper()
	caPair, err := tls.X509KeyPair(secret.Data["cert.pem"], secret.Data["key.pem"])
	if err != nil {
		t.Fatal(err)
	}
	serverPair, err := tls.X509KeyPair(secret.Data["tls.crt"], secret.Data["tls.key"])
	if err != nil {
		t.Fatal(err)
	}
	change(serverPair.Leaf)
	der, err := x509.CreateCertificate(rand.Reader, serverPair.Leaf, caPair.Leaf, serverPair.Leaf.PublicKey, caPair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	secret.Data["tls.crt"] = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
