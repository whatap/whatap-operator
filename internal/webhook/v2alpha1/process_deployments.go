package v2alpha1

import (
	"fmt"
	"strings"

	"github.com/go-logr/logr"
	monitoringv2alpha1 "github.com/whatap/whatap-operator/api/v2alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func createAgentInitContainers(target monitoringv2alpha1.TargetSpec, cr monitoringv2alpha1.WhatapAgent, lang, version string, logger logr.Logger) []corev1.Container {
	baseVolumeMount := corev1.VolumeMount{
		Name:      VolumeNameWhatapAgent,
		MountPath: MountPathWhatapAgent,
	}

	// SecurityContext for init containers
	// Default is root (backward-compatible). If CR specifies overrides, apply them.
	var securityContext *corev1.SecurityContext
	// Resolve overrides: Target > Instrumentation > default
	var (
		runAsNonRootOverride *bool
		runAsUserOverride    *int64
	)
	if target.InitContainerSecurity != nil {
		runAsNonRootOverride = target.InitContainerSecurity.RunAsNonRoot
		runAsUserOverride = target.InitContainerSecurity.RunAsUser
	}
	if runAsNonRootOverride == nil && runAsUserOverride == nil {
		if cr.Spec.Features.Apm.Instrumentation.InitContainerSecurity != nil {
			runAsNonRootOverride = cr.Spec.Features.Apm.Instrumentation.InitContainerSecurity.RunAsNonRoot
			runAsUserOverride = cr.Spec.Features.Apm.Instrumentation.InitContainerSecurity.RunAsUser
		}
	}
	if runAsNonRootOverride == nil && runAsUserOverride == nil {
		// No overrides provided: default to non-root.
		// We DO NOT set RunAsUser here to allow OpenShift SCC to assign a random UID (MustRunAsRange).
		// If running on vanilla K8s, it will fallback to the image's USER (1001).
		securityContext = &corev1.SecurityContext{
			RunAsNonRoot: boolPtr(true),
		}
	} else {
		// Use only provided fields. If RunAsNonRoot=true without RunAsUser, leave RunAsUser nil for OpenShift compatibility
		securityContext = &corev1.SecurityContext{}
		if runAsNonRootOverride != nil {
			securityContext.RunAsNonRoot = runAsNonRootOverride
		}
		if runAsUserOverride != nil {
			securityContext.RunAsUser = runAsUserOverride
		}
	}

	// Resolve resource requirements: Target > Instrumentation > default
	// 기본값으로 limits만 설정하여 ResourceQuota가 걸린 namespace에서도 Pod 생성이 가능하도록 함
	defaultResources := corev1.ResourceRequirements{
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("200m"),
			corev1.ResourceMemory: resource.MustParse("256Mi"),
		},
	}
	resources := defaultResources
	if target.InitContainerResources != nil {
		resources = *target.InitContainerResources
	} else if cr.Spec.Features.Apm.Instrumentation.InitContainerResources != nil {
		resources = *cr.Spec.Features.Apm.Instrumentation.InitContainerResources
	}

	if lang == "python" {
		logger.Info("Using Python APM bootstrap init container with new structure", "version", version)

		// Get Python app configuration
		appName, appProcessName, OKIND := getPythonAppConfig(target.Envs)

		// Prepare environment variables for Python InitContainer
		envVars := []corev1.EnvVar{
			getWhatapLicenseEnvVar(cr, target),
			getWhatapHostEnvVar(cr, target),
			getWhatapPortEnvVar(cr, target),
			{Name: EnvAppName, Value: appName},
			{Name: EnvAppProcessName, Value: appProcessName},
			{Name: EnvOkind, Value: OKIND},
		}

		return []corev1.Container{
			{
				Name:            InitContainerName,
				Image:           getAgentImage(target, lang, version),
				ImagePullPolicy: corev1.PullAlways,
				Env:             envVars,
				VolumeMounts:    []corev1.VolumeMount{baseVolumeMount},
				SecurityContext: securityContext,
				Resources:       resources,
			},
		}
	}

	if lang == "java" {
		logger.Info("Using Java APM init container with config generation", "version", version)

		// Java 설정을 위한 환경변수 준비
		envVars := []corev1.EnvVar{
			getWhatapLicenseEnvVar(cr, target),
			getWhatapHostEnvVar(cr, target),
			getWhatapPortEnvVar(cr, target),
		}

		return []corev1.Container{
			{
				Name:            InitContainerName,
				Image:           getAgentImage(target, lang, version),
				ImagePullPolicy: corev1.PullAlways,
				Env:             envVars,
				VolumeMounts:    []corev1.VolumeMount{baseVolumeMount},
				SecurityContext: securityContext,
				Resources:       resources,
			},
		}
	}

	if lang == "nodejs" {
		logger.Info("Using Node.js APM init container", "version", version)

		// Get Node.js app configuration
		appName, appProcessName, OKIND := getNodejsAppConfig(target.Envs)

		// Prepare environment variables for Node.js InitContainer
		envVars := []corev1.EnvVar{
			getWhatapLicenseEnvVar(cr, target),
			getWhatapHostEnvVar(cr, target),
			getWhatapPortEnvVar(cr, target),
			{Name: EnvAppName, Value: appName},
			{Name: EnvAppProcessName, Value: appProcessName},
			{Name: EnvOkind, Value: OKIND},
		}

		return []corev1.Container{
			{
				Name:            InitContainerName,
				Image:           getAgentImage(target, lang, version),
				ImagePullPolicy: corev1.PullAlways,
				Env:             envVars,
				VolumeMounts:    []corev1.VolumeMount{baseVolumeMount},
				SecurityContext: securityContext,
				Resources:       resources,
			},
		}
	}

	// 기존 기타 언어용 InitContainer
	return []corev1.Container{
		{
			Name:            InitContainerName,
			Image:           getAgentImage(target, lang, version),
			ImagePullPolicy: corev1.PullAlways,
			VolumeMounts:    []corev1.VolumeMount{baseVolumeMount},
			SecurityContext: securityContext,
			Resources:       resources,
		},
	}
}

func injectLanguageSpecificEnvVars(container corev1.Container, target monitoringv2alpha1.TargetSpec, cr monitoringv2alpha1.WhatapAgent, lang, version string, logger logr.Logger) []corev1.EnvVar {
	var envs []corev1.EnvVar

	switch lang {
	case "java":
		envs = injectJavaEnvVars(container, target, cr, logger)
	case "python":
		envs = injectPythonEnvVars(container, target, cr, version, logger)
	case "nodejs":
		envs = injectNodejsEnvVars(container, target, cr, version, logger)
	default:
		// Other languages might just need basic Kubernetes envs + standard whatap envs if implemented
		// For now, if not specialized, just return original + basic
		envs = container.Env
	}
	// 사용자가 CR(target.Envs)로 명시한 값은 파드에 이미 있던 충돌 값(예: 타 솔루션이 남긴 whatap.name)을
	// override 한다(KAZAA-641). 단 operator가 직접 관리하는 키(연결정보/agent path/*_OPTIONS 등)는 operator
	// 값이 우선이며, 그 키들의 정식 override 경로는 getWhatap*EnvVar(WHATAP_HOST 등)이다.
	if len(target.Envs) > 0 {
		envs = combineEnvVars(envs, target.Envs, func(name string) bool {
			_, managed := operatorManagedEnvNames[name]
			return !managed
		})
	}
	return envs
}

func injectBasicKubernetesEnvVars(container corev1.Container) []corev1.EnvVar {
	// Common envs if needed (NODE_IP, etc)
	// Currently handled inside language specific functions
	return container.Env
}

// Deployment 처리

// PodSpec 수정 (자동 주입 핵심 로직)
func patchPodTemplateSpec(podSpec *corev1.PodSpec, cr monitoringv2alpha1.WhatapAgent, target monitoringv2alpha1.TargetSpec, namespace string, logger logr.Logger) {
	lang := target.Language
	version := target.WhatapApmVersions[lang]
	if version == "" {
		version = "latest"
		logger.Info("No explicit version specified; defaulting to 'latest'", "language", lang, "target", target.Name)
	}

	logger.Info("Starting APM agent injection", "language", lang, "version", version, "target", target.Name)

	// 0️⃣ Ensure imagePullSecrets for pulling APM initContainer image (append only target-provided secrets; do not merge global)
	{
		// Build a set of existing secret names to avoid duplicates
		existing := map[string]struct{}{}
		for _, s := range podSpec.ImagePullSecrets {
			existing[s.Name] = struct{}{}
		}
		added := 0
		// Append target-level secrets only (per new policy)
		if len(target.ImagePullSecrets) > 0 {
			for _, s := range target.ImagePullSecrets {
				if _, ok := existing[s.Name]; !ok {
					podSpec.ImagePullSecrets = append(podSpec.ImagePullSecrets, corev1.LocalObjectReference{Name: s.Name})
					existing[s.Name] = struct{}{}
					added++
				}
			}
		}
		if added > 0 {
			logger.Info("Appended target-level imagePullSecrets for APM initContainer image pulls", "addedSecrets", added)
		}
	}

	// 1️⃣ InitContainer - 에이전트 복사
	initContainers := createAgentInitContainers(target, cr, lang, version, logger)

	// Merge custom-config and/or plugin file copies into the agent init container
	// (avoids spawning a separate alpine init container). Both inputs are optional and
	// may be combined. The init command runs in order:
	//   1) copy custom whatap.conf into $WHATAP_HOME   (pre-init)
	//   2) the agent image's own /init.sh              (lays down the agent files)
	//   3) copy plugin files into $WHATAP_HOME/plugin/ (post-init, so they are not
	//      clobbered by the agent layout produced in step 2)
	if (target.Config.Mode == "custom" && target.Config.ConfigMapRef != nil) || target.Config.PluginConfigMapRef != nil {
		var preInitSteps, postInitSteps []string

		// volumeExists reports whether the Pod already defines a volume with the
		// given name. We use this to avoid colliding with a user-defined volume:
		// silently reusing the name would mount the wrong source and make
		// whatap.conf / plugin files missing in the init container.
		volumeExists := func(name string) bool {
			for _, v := range podSpec.Volumes {
				if v.Name == name {
					return true
				}
			}
			return false
		}

		// 1) Custom whatap.conf via ConfigMap (expects key "whatap.conf", copies "security.conf" too if present).
		//    Volume name / mount path default to "config-volume" / "/config-volume"
		//    but can be overridden via the CR to avoid collisions with a Pod that
		//    already defines a volume of the same name.
		if target.Config.Mode == "custom" && target.Config.ConfigMapRef != nil {
			volName := target.Config.VolumeName
			if volName == "" {
				volName = "config-volume"
			}
			mountPath := target.Config.MountPath
			if mountPath == "" {
				mountPath = "/config-volume"
			}
			if volumeExists(volName) {
				// Do NOT silently skip-and-reuse: log a clear error so operators can
				// rename their volume or set config.volumeName to a unique value.
				logger.Error(nil,
					"APM custom-config volume name collides with an existing Pod volume; "+
						"set spec.features.apm.instrumentation.targets[].config.volumeName "+
						"(and optionally mountPath) to a unique value to enable custom config injection",
					"volumeName", volName,
					"target", target.Name,
					"configMap", target.Config.ConfigMapRef.Name,
				)
			} else {
				podSpec.Volumes = append(podSpec.Volumes, corev1.Volume{
					Name: volName,
					VolumeSource: corev1.VolumeSource{
						ConfigMap: &corev1.ConfigMapVolumeSource{
							LocalObjectReference: corev1.LocalObjectReference{
								Name: target.Config.ConfigMapRef.Name,
							},
						},
					},
				})
				if len(initContainers) > 0 {
					initContainers[0].VolumeMounts = append(initContainers[0].VolumeMounts, corev1.VolumeMount{
						Name:      volName,
						MountPath: mountPath,
					})
				}
				preInitSteps = append(preInitSteps,
					fmt.Sprintf("cp %s/whatap.conf %s/", mountPath, MountPathWhatapAgent),
					fmt.Sprintf("chmod 644 %s/whatap.conf", MountPathWhatapAgent),
					// security.conf (Java agent paramkey/threadkill) is optional. When the key exists, a failed
					// copy must stop the init container: the agent would otherwise run with its default keys.
					fmt.Sprintf("if [ -f %[1]s/security.conf ]; then cp %[1]s/security.conf %[2]s/ && chmod 644 %[2]s/security.conf; fi",
						mountPath, MountPathWhatapAgent),
				)
			}
		}

		// 2) Agent plugin files via ConfigMap. Every entry is copied into
		//    $WHATAP_HOME/plugin/ (e.g. TraceHelperEnd.x).
		if target.Config.PluginConfigMapRef != nil {
			const pluginVolume = "whatap-plugin-volume"
			const pluginMountPath = "/whatap-plugin"
			pluginDir := MountPathWhatapAgent + "/plugin"
			if volumeExists(pluginVolume) {
				logger.Error(nil,
					"APM plugin volume name collides with an existing Pod volume; "+
						"rename the conflicting volume to enable plugin injection",
					"volumeName", pluginVolume,
					"target", target.Name,
					"configMap", target.Config.PluginConfigMapRef.Name,
				)
			} else {
				podSpec.Volumes = append(podSpec.Volumes, corev1.Volume{
					Name: pluginVolume,
					VolumeSource: corev1.VolumeSource{
						ConfigMap: &corev1.ConfigMapVolumeSource{
							LocalObjectReference: corev1.LocalObjectReference{
								Name: target.Config.PluginConfigMapRef.Name,
							},
						},
					},
				})
				if len(initContainers) > 0 {
					initContainers[0].VolumeMounts = append(initContainers[0].VolumeMounts, corev1.VolumeMount{
						Name:      pluginVolume,
						MountPath: pluginMountPath,
					})
				}
				postInitSteps = append(postInitSteps,
					fmt.Sprintf("mkdir -p %s", pluginDir),
					// -L dereferences the ConfigMap mount's ..data symlinks so real file
					// content is copied. Guarded with "|| true" so an empty/partial
					// ConfigMap does not block the Pod from starting.
					fmt.Sprintf("cp -L %s/* %s/ 2>/dev/null || true", pluginMountPath, pluginDir),
					fmt.Sprintf("chmod 644 %s/* 2>/dev/null || true", pluginDir),
				)
			}
		}

		// Assemble the init container command: pre-init copies → agent /init.sh → post-init copies.
		// Only override the init command when we actually have copy steps; on a pure
		// collision (nothing injected) the init container keeps its default command.
		if len(initContainers) > 0 && (len(preInitSteps) > 0 || len(postInitSteps) > 0) {
			steps := append([]string{}, preInitSteps...)
			steps = append(steps, "if [ -x /init.sh ]; then /init.sh; fi")
			steps = append(steps, postInitSteps...)
			initContainers[0].Command = []string{"sh", "-c"}
			initContainers[0].Args = []string{strings.Join(steps, " && ")}
		}
	}

	podSpec.InitContainers = append(podSpec.InitContainers, initContainers...)

	// 3️⃣ 공유 볼륨 추가 (에이전트용)
	podSpec.Volumes = appendIfNotExists(podSpec.Volumes, corev1.Volume{
		Name: VolumeNameWhatapAgent,
		VolumeSource: corev1.VolumeSource{
			EmptyDir: &corev1.EmptyDirVolumeSource{},
		},
	})

	// 컨테이너별 환경변수 & 볼륨 마운트
	for i, container := range podSpec.Containers {
		podSpec.Containers[i].Env = injectLanguageSpecificEnvVars(container, target, cr, lang, version, logger)

		// Python 전용: 새로운 구조에서는 sitecustomize.py를 통한 자동 활성화 사용
		// wrapPythonCommand는 더 이상 필요하지 않음 (OpenTelemetry 방식)
		if lang == "python" {
			logger.Info("Using sitecustomize.py for automatic Python APM activation, no command wrapping needed")
		}

		// 공통 볼륨 마운트
		podSpec.Containers[i].VolumeMounts = append(container.VolumeMounts, corev1.VolumeMount{
			Name:      VolumeNameWhatapAgent,
			MountPath: MountPathWhatapAgent,
		})
	}
}
