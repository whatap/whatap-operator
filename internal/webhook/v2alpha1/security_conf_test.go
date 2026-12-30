package v2alpha1

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	monitoringv2alpha1 "github.com/whatap/whatap-operator/api/v2alpha1"
	corev1 "k8s.io/api/core/v1"
)

const (
	testWhatapConf   = "license=test\n"
	testSecurityConf = "paramkey=PARAM\nthreadkill=KILL\n"
)

// writeConfigMapMount lays files out the way kubelet mounts a ConfigMap: every key is a symlink through ..data.
func writeConfigMapMount(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "..rev"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("..rev", filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, "..rev", name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("..data", name), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// runCustomConfigInit runs the init command the webhook generates, with the container paths redirected to agentDir.
// The stand-in /init.sh only leaves a marker, so tests can tell whether the agent files would have been laid down.
func runCustomConfigInit(t *testing.T, configMap map[string]string, agentDir string) error {
	t.Helper()
	target := monitoringv2alpha1.TargetSpec{
		Name:     "backend",
		Language: "java",
		Config: monitoringv2alpha1.ConfigSpec{
			Mode:         "custom",
			ConfigMapRef: &monitoringv2alpha1.ConfigMapRef{Name: "apm-config"},
			MountPath:    writeConfigMapMount(t, configMap),
		},
	}
	podSpec := &corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "example:latest"}}}
	patchPodTemplateSpec(podSpec, monitoringv2alpha1.WhatapAgent{}, target, "app", logr.Discard())

	initScript := filepath.Join(t.TempDir(), "agent-init")
	marker := "#!/bin/sh\ntouch " + filepath.Join(agentDir, "agent-installed") + "\n"
	if err := os.WriteFile(initScript, []byte(marker), 0o755); err != nil {
		t.Fatal(err)
	}
	container := podSpec.InitContainers[0]
	script := strings.NewReplacer(MountPathWhatapAgent, agentDir, "/init.sh", initScript).Replace(container.Args[0])
	out, err := exec.Command(container.Command[0], container.Command[1], script).CombinedOutput()
	t.Logf("init output: %s", out)
	return err
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s = %q, want %q", filepath.Base(path), got, want)
	}
}

func TestCustomConfigCopiesSecurityConf(t *testing.T) {
	agentDir := t.TempDir()
	if err := runCustomConfigInit(t, map[string]string{"whatap.conf": testWhatapConf, "security.conf": testSecurityConf}, agentDir); err != nil {
		t.Fatal(err)
	}
	assertFile(t, filepath.Join(agentDir, "whatap.conf"), testWhatapConf)
	assertFile(t, filepath.Join(agentDir, "security.conf"), testSecurityConf)
	assertFile(t, filepath.Join(agentDir, "agent-installed"), "")

	// The application container may run as another user, so the file has to be readable by everyone in the Pod.
	info, err := os.Lstat(filepath.Join(agentDir, "security.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode() != 0o644 {
		t.Fatalf("security.conf mode = %v, want a regular file with 0644", info.Mode())
	}
}

func TestCustomConfigWithoutSecurityConfIsUnchanged(t *testing.T) {
	agentDir := t.TempDir()
	if err := runCustomConfigInit(t, map[string]string{"whatap.conf": testWhatapConf}, agentDir); err != nil {
		t.Fatal(err)
	}
	assertFile(t, filepath.Join(agentDir, "whatap.conf"), testWhatapConf)
	assertFile(t, filepath.Join(agentDir, "agent-installed"), "")
	// The Java agent creates security.conf with default keys only when the file is absent.
	if _, err := os.Lstat(filepath.Join(agentDir, "security.conf")); !os.IsNotExist(err) {
		t.Fatalf("security.conf must stay absent, Lstat error = %v", err)
	}
}

func TestSecurityConfAloneStillRequiresWhatapConf(t *testing.T) {
	agentDir := t.TempDir()
	if err := runCustomConfigInit(t, map[string]string{"security.conf": testSecurityConf}, agentDir); err == nil {
		t.Fatal("init succeeded without whatap.conf")
	}
}

// A silent skip would start the application with the well-known default keys.
func TestSecurityConfCopyFailureStopsInit(t *testing.T) {
	agentDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(agentDir, "security.conf"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := runCustomConfigInit(t, map[string]string{"whatap.conf": testWhatapConf, "security.conf": testSecurityConf}, agentDir); err == nil {
		t.Fatal("init succeeded although security.conf could not be copied")
	}
	if _, err := os.Lstat(filepath.Join(agentDir, "agent-installed")); !os.IsNotExist(err) {
		t.Fatalf("agent init ran after the failed copy, Lstat error = %v", err)
	}
}
