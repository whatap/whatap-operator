package controller

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v2"

	"github.com/go-logr/logr"
	monitoringv2alpha1 "github.com/whatap/whatap-operator/api/v2alpha1"
	"github.com/whatap/whatap-operator/internal/gpu"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

var invalidPromLabelCharRE = regexp.MustCompile(`[^a-zA-Z0-9_]`)

func sanitizePromLabelName(s string) string {
	return invalidPromLabelCharRE.ReplaceAllString(s, "_")
}

// toOrderedYAML converts Go maps (which have random iteration order) into yaml.MapSlice
// with sorted keys, recursively. This makes YAML output deterministic so that
// ConfigMap data doesn't change on every reconcile.
func toOrderedYAML(v interface{}) interface{} {
	switch x := v.(type) {
	case map[string]interface{}:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		ms := yaml.MapSlice{}
		for _, k := range keys {
			ms = append(ms, yaml.MapItem{Key: k, Value: toOrderedYAML(x[k])})
		}
		return ms
	case map[string]string:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		ms := yaml.MapSlice{}
		for _, k := range keys {
			ms = append(ms, yaml.MapItem{Key: k, Value: x[k]})
		}
		return ms
	case map[string][]string:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		ms := yaml.MapSlice{}
		for _, k := range keys {
			ms = append(ms, yaml.MapItem{Key: k, Value: x[k]})
		}
		return ms
	case []interface{}:
		out := make([]interface{}, 0, len(x))
		for _, it := range x {
			out = append(out, toOrderedYAML(it))
		}
		return out
	default:
		return v
	}
}

// ---------- 유틸 함수 ----------

func int32Ptr(i int32) *int32 { return &i }
func int64Ptr(i int64) *int64 { return &i }
func boolPtr(b bool) *bool    { return &b }

func boolValueOrDefault(v *bool, def bool) bool {
	if v == nil {
		return def
	}
	return *v
}
func resourceMustParse(q string) resource.Quantity {
	qty, _ := resource.ParseQuantity(q)
	return qty
}

// 리소스 기본값 세팅
func setDefaultResource(res *corev1.ResourceRequirements, defReq, defLim corev1.ResourceList) {
	if res.Requests == nil {
		res.Requests = corev1.ResourceList{}
	}
	if res.Limits == nil {
		res.Limits = corev1.ResourceList{}
	}
	for k, v := range defReq {
		if _, ok := res.Requests[k]; !ok {
			res.Requests[k] = v
		}
	}
	for k, v := range defLim {
		if _, ok := res.Limits[k]; !ok {
			res.Limits[k] = v
		}
	}
}

func applyContainerDefaults(c *corev1.Container) {
	if c.TerminationMessagePath == "" {
		c.TerminationMessagePath = "/dev/termination-log"
	}
	if c.TerminationMessagePolicy == "" {
		c.TerminationMessagePolicy = corev1.TerminationMessageReadFile
	}
	if c.ImagePullPolicy == "" {
		c.ImagePullPolicy = corev1.PullIfNotPresent
	}
}

func isResourceEmpty(res corev1.ResourceRequirements) bool {
	return len(res.Limits) == 0 && len(res.Requests) == 0
}

// 결과 메시지 helper
func logResult(logger logr.Logger, what, target string, op controllerutil.OperationResult) {
	var verb string
	switch op {
	case controllerutil.OperationResultCreated:
		verb = "created"
	case controllerutil.OperationResultUpdated:
		verb = "updated"
	default:
		verb = "unchanged"
	}

	msg := fmt.Sprintf("%s %s has been %s.", what, target, verb)
	if op == controllerutil.OperationResultNone {
		logger.V(1).Info(msg)
	} else {
		logger.Info(msg)
	}
}

// ---------- 주요 리소스 배포 함수 ----------

func createOrUpdateMasterAgent(ctx context.Context, r *WhatapAgentReconciler, logger logr.Logger, cr *monitoringv2alpha1.WhatapAgent) error {
	var img string

	// Resolve image: prefer new CustomImageFullName, then fallback to deprecated CustomAgentImageFullName, then name+version
	if cr.Spec.Features.K8sAgent.CustomImageFullName != "" {
		img = cr.Spec.Features.K8sAgent.CustomImageFullName
	} else if cr.Spec.Features.K8sAgent.CustomAgentImageFullName != "" {
		img = cr.Spec.Features.K8sAgent.CustomAgentImageFullName
	} else {
		// Use the separate name and version fields
		imgName := cr.Spec.Features.K8sAgent.AgentImageName
		if imgName == "" {
			imgName = "public.ecr.aws/whatap/kube_agent"
		}

		ver := cr.Spec.Features.K8sAgent.AgentImageVersion
		if ver == "" {
			ver = "latest"
		}
		img = fmt.Sprintf("%s:%s", imgName, ver)
	}

	resources := cr.Spec.Features.K8sAgent.MasterAgent.Resources.DeepCopy()
	setDefaultResource(resources,
		corev1.ResourceList{
			corev1.ResourceCPU:    resourceMustParse("100m"),
			corev1.ResourceMemory: resourceMustParse("300Mi")},
		corev1.ResourceList{
			corev1.ResourceCPU:    resourceMustParse("200m"),
			corev1.ResourceMemory: resourceMustParse("350Mi")},
	)

	// Get the master agent component spec for easier access
	masterSpec := cr.Spec.Features.K8sAgent.MasterAgent

	// Create deployment with base metadata
	deploy := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "whatap-master-agent",
			Namespace: r.DefaultNamespace,
		},
	}

	op, err := controllerutil.CreateOrUpdate(ctx, r.Client, deploy, func() error {
		// Apply custom labels if provided
		if masterSpec.Labels != nil {
			if deploy.Labels == nil {
				deploy.Labels = make(map[string]string)
			}
			for k, v := range masterSpec.Labels {
				deploy.Labels[k] = v
			}
		}

		// Apply custom annotations if provided
		if masterSpec.Annotations != nil {
			if deploy.Annotations == nil {
				deploy.Annotations = make(map[string]string)
			}
			for k, v := range masterSpec.Annotations {
				deploy.Annotations[k] = v
			}
		}

		// Set controller reference
		if err := controllerutil.SetControllerReference(cr, deploy, r.Scheme); err != nil {
			return err
		}

		newSpec := getMasterAgentDeploymentSpec(img, resources, cr)

		// Preserve sidecars and reconcile resources
		if !deploy.CreationTimestamp.IsZero() {
			// Preserve existing labels on PodTemplate
			if newSpec.Template.Labels == nil {
				newSpec.Template.Labels = make(map[string]string)
			}
			for k, v := range deploy.Spec.Template.Labels {
				if _, exists := newSpec.Template.Labels[k]; !exists {
					newSpec.Template.Labels[k] = v
				}
			}

			// Merge PodSpec defaults
			mergePodSpec(&newSpec.Template.Spec, &deploy.Spec.Template.Spec)

			userSetResources := !isResourceEmpty(masterSpec.Resources)
			var finalContainers []corev1.Container
			newContainersMap := make(map[string]corev1.Container)
			for _, c := range newSpec.Template.Spec.Containers {
				applyContainerDefaults(&c)
				newContainersMap[c.Name] = c
			}

			// Iterate over existing containers to preserve order and sidecars
			for _, existingC := range deploy.Spec.Template.Spec.Containers {
				if newC, ok := newContainersMap[existingC.Name]; ok {
					if !userSetResources {
						newC.Resources = existingC.Resources
					}
					finalContainers = append(finalContainers, newC)
					delete(newContainersMap, existingC.Name)
				} else {
					finalContainers = append(finalContainers, existingC)
				}
			}
			// Append new containers that were not in existing
			for _, c := range newContainersMap {
				finalContainers = append(finalContainers, c)
			}
			newSpec.Template.Spec.Containers = finalContainers

			// Preserve InitContainers
			if len(deploy.Spec.Template.Spec.InitContainers) > 0 {
				newSpec.Template.Spec.InitContainers = deploy.Spec.Template.Spec.InitContainers
			}
		} else {
			for i := range newSpec.Template.Spec.Containers {
				applyContainerDefaults(&newSpec.Template.Spec.Containers[i])
			}
		}

		deploy.Spec = newSpec
		return nil
	})
	if err != nil {
		logger.Error(err, "Fail create/update Whatap Master Agent Deployment")
		return err
	}
	logResult(logger, "Whatap", "Master Agent Deployment", op)
	return nil
}

// getGpuGroupLabelEnvVars passes gpuMonitoring.groupLabel to the master/node agents so that
// kube_pending_pod and kube_pod carry the same whatap_kube_label_gpu_group tag as the DCGM metrics.
// User-provided envs are appended after this and can override it.
func getGpuGroupLabelEnvVars(cr *monitoringv2alpha1.WhatapAgent) []corev1.EnvVar {
	gpuSpec := cr.Spec.Features.K8sAgent.GpuMonitoring
	if !gpuSpec.Enabled || gpuSpec.GroupLabel == "" {
		return nil
	}
	return []corev1.EnvVar{{Name: "WHATAP_GPU_GROUP_LABEL", Value: gpuSpec.GroupLabel}}
}

// getNamespaceFilterEnvVars passes k8sAgent.namespaceFilter to the master/node agents.
// It returns nothing for an empty filter so that agents of CRs without it are not restarted.
// User-provided envs are appended after this and can override it.
func getNamespaceFilterEnvVars(cr *monitoringv2alpha1.WhatapAgent) []corev1.EnvVar {
	filter := cr.Spec.Features.K8sAgent.NamespaceFilter
	if filter == nil {
		return nil
	}
	var envs []corev1.EnvVar
	if len(filter.Include) > 0 {
		envs = append(envs, corev1.EnvVar{Name: "WHATAP_NAMESPACE_INCLUDE", Value: joinNamespacePatterns(filter.Include)})
	}
	if len(filter.Exclude) > 0 {
		envs = append(envs, corev1.EnvVar{Name: "WHATAP_NAMESPACE_EXCLUDE", Value: joinNamespacePatterns(filter.Exclude)})
	}
	return envs
}

// joinNamespacePatterns sorts and deduplicates a copy of the list, so that reordering it in the CR
// does not restart the agents.
func joinNamespacePatterns(patterns []string) string {
	sorted := slices.Clone(patterns)
	slices.Sort(sorted)
	return strings.Join(slices.Compact(sorted), ",")
}

func getMasterAgentDeploymentSpec(image string, res *corev1.ResourceRequirements, cr *monitoringv2alpha1.WhatapAgent) appsv1.DeploymentSpec {
	// Get the master agent component spec for easier access
	masterSpec := cr.Spec.Features.K8sAgent.MasterAgent

	// Create base labels and merge with custom labels if provided
	labels := map[string]string{"name": "whatap-master-agent"}
	if masterSpec.PodLabels != nil {
		for k, v := range masterSpec.PodLabels {
			labels[k] = v
		}
	}

	// Create pod annotations if provided
	var annotations map[string]string
	if masterSpec.PodAnnotations != nil {
		annotations = make(map[string]string)
		for k, v := range masterSpec.PodAnnotations {
			annotations[k] = v
		}
	}

	// Get master agent container image
	masterImage := image
	if masterSpec.MasterAgentContainer != nil && masterSpec.MasterAgentContainer.Image != "" {
		masterImage = masterSpec.MasterAgentContainer.Image
	}

	// Get master agent container resources
	masterResources := *res
	if masterSpec.MasterAgentContainer != nil && masterSpec.MasterAgentContainer.Resources.Limits != nil {
		masterResources = masterSpec.MasterAgentContainer.Resources
	}

	// Determine imagePullSecrets (component override > global)
	imagePullSecrets := masterSpec.ImagePullSecrets
	if len(imagePullSecrets) == 0 {
		imagePullSecrets = cr.Spec.Features.K8sAgent.ImagePullSecrets
	}

	// Get master agent container environment variables
	masterEnvs := []corev1.EnvVar{
		getWhatapLicenseEnvVar(cr),
		getWhatapHostEnvVar(cr),
		getWhatapPortEnvVar(cr),
		{
			Name: "WHATAP_MEM_LIMIT",
			ValueFrom: &corev1.EnvVarSource{
				ResourceFieldRef: &corev1.ResourceFieldSelector{
					ContainerName: "whatap-master-agent",
					Resource:      "limits.memory",
				},
			},
		},
		{
			Name:  "collect_custom_resources",
			Value: "true",
		},
	}

	masterEnvs = append(masterEnvs, getGpuGroupLabelEnvVars(cr)...)
	masterEnvs = append(masterEnvs, getNamespaceFilterEnvVars(cr)...)

	// Add container-specific environment variables if provided
	if masterSpec.MasterAgentContainer != nil && len(masterSpec.MasterAgentContainer.Envs) > 0 {
		masterEnvs = append(masterEnvs, masterSpec.MasterAgentContainer.Envs...)
	} else if len(masterSpec.Envs) > 0 {
		// For backward compatibility, use the masterSpec.Envs if MasterAgentContainer.Envs is not provided
		masterEnvs = append(masterEnvs, masterSpec.Envs...)
	}

	var masterContainerSecurityContext *corev1.SecurityContext
	if masterSpec.MasterAgentContainer != nil {
		masterContainerSecurityContext = masterSpec.MasterAgentContainer.SecurityContext
	}

	return appsv1.DeploymentSpec{
		Replicas: int32Ptr(1),
		Selector: &metav1.LabelSelector{
			MatchLabels: map[string]string{"name": "whatap-master-agent"},
		},
		Strategy: appsv1.DeploymentStrategy{
			Type: appsv1.RollingUpdateDeploymentStrategyType,
			RollingUpdate: &appsv1.RollingUpdateDeployment{
				MaxUnavailable: &intstr.IntOrString{Type: intstr.String, StrVal: "25%"},
				MaxSurge:       &intstr.IntOrString{Type: intstr.String, StrVal: "25%"},
			},
		},
		RevisionHistoryLimit:    int32Ptr(10),
		ProgressDeadlineSeconds: int32Ptr(600),
		Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{
				Labels:      labels,
				Annotations: annotations,
			},
			Spec: corev1.PodSpec{
				RestartPolicy:                 corev1.RestartPolicyAlways,
				TerminationGracePeriodSeconds: int64Ptr(30),
				DNSPolicy:                     corev1.DNSClusterFirst,
				SchedulerName:                 "default-scheduler",
				// RuntimeClassName and HostPID from CR
				RuntimeClassName: func() *string {
					if masterSpec.RuntimeClassName != "" {
						return &masterSpec.RuntimeClassName
					}
					return nil
				}(),
				HostPID:            masterSpec.HostPID,
				ServiceAccountName: "whatap",
				// Apply tolerations from CR if specified
				Tolerations: masterSpec.Tolerations,
				// Apply affinity/nodeSelector/priority from CR if specified
				Affinity:          masterSpec.Affinity,
				NodeSelector:      masterSpec.NodeSelector,
				PriorityClassName: masterSpec.PriorityClassName,
				ImagePullSecrets:  imagePullSecrets,
				SecurityContext: func() *corev1.PodSecurityContext {
					if masterSpec.PodSecurityContext != nil {
						return masterSpec.PodSecurityContext
					}
					return &corev1.PodSecurityContext{
						RunAsUser:      int64Ptr(0),
						RunAsGroup:     int64Ptr(0),
						FSGroup:        int64Ptr(0),
						SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
					}
				}(),
				Containers: []corev1.Container{
					{
						Name:            "whatap-master-agent",
						Image:           masterImage,
						ImagePullPolicy: corev1.PullIfNotPresent,
						Command:         []string{"/bin/entrypoint.sh"},
						Ports:           []corev1.ContainerPort{{ContainerPort: 6600, Protocol: corev1.ProtocolTCP}},
						Env:             masterEnvs,
						SecurityContext: masterContainerSecurityContext,
						VolumeMounts: []corev1.VolumeMount{
							{
								Name:      "start-script-volume",
								MountPath: "/bin/entrypoint.sh",
								SubPath:   "entrypoint.sh",
								ReadOnly:  true,
							},
							{
								Name:      "whatap-config-volume",
								MountPath: "/whatap_conf",
							},
						},
						Resources: masterResources,
					},
				},
				Volumes: []corev1.Volume{
					{
						Name: "start-script-volume",
						VolumeSource: corev1.VolumeSource{
							ConfigMap: &corev1.ConfigMapVolumeSource{
								LocalObjectReference: corev1.LocalObjectReference{Name: "master-start-script"},
								DefaultMode:          int32Ptr(0555),
							},
						},
					},
					{
						Name: "whatap-config-volume",
						VolumeSource: corev1.VolumeSource{
							EmptyDir: &corev1.EmptyDirVolumeSource{},
						},
					},
				},
			},
		},
	}
}

func createOrUpdateNodeAgent(ctx context.Context, r *WhatapAgentReconciler, logger logr.Logger, cr *monitoringv2alpha1.WhatapAgent) error {
	var img string

	// Resolve image: prefer new CustomImageFullName, then fallback to deprecated CustomAgentImageFullName, then name+version
	if cr.Spec.Features.K8sAgent.CustomImageFullName != "" {
		img = cr.Spec.Features.K8sAgent.CustomImageFullName
	} else if cr.Spec.Features.K8sAgent.CustomAgentImageFullName != "" {
		img = cr.Spec.Features.K8sAgent.CustomAgentImageFullName
	} else {
		// Use the separate name and version fields
		imgName := cr.Spec.Features.K8sAgent.AgentImageName
		if imgName == "" {
			imgName = "public.ecr.aws/whatap/kube_agent"
		}

		ver := cr.Spec.Features.K8sAgent.AgentImageVersion
		if ver == "" {
			ver = "latest"
		}
		img = fmt.Sprintf("%s:%s", imgName, ver)
	}

	resources := cr.Spec.Features.K8sAgent.NodeAgent.Resources.DeepCopy()
	setDefaultResource(resources,
		corev1.ResourceList{
			corev1.ResourceCPU:    resourceMustParse("100m"),
			corev1.ResourceMemory: resourceMustParse("300Mi")},
		corev1.ResourceList{
			corev1.ResourceCPU:    resourceMustParse("200m"),
			corev1.ResourceMemory: resourceMustParse("350Mi")},
	)

	gpuSpec := cr.Spec.Features.K8sAgent.GpuMonitoring

	// Check if NodeSelector or Affinity is used
	hasNodeSelector := len(gpuSpec.NodeSelector) > 0
	hasAffinity := gpuSpec.Affinity != nil && gpuSpec.Affinity.NodeAffinity != nil && gpuSpec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution != nil

	if gpuSpec.Enabled && (hasNodeSelector || hasAffinity) {
		// Collect GPU Affinity Terms
		var gpuAffinityTerms []corev1.NodeSelectorTerm
		if hasAffinity {
			gpuAffinityTerms = gpuSpec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
		}

		// 1. Create GPU Agent
		if err := reconcileNodeAgentDaemonSet(ctx, r, logger, cr, "whatap-node-agent-gpu", img, resources, true, gpuSpec.NodeSelector, gpuAffinityTerms); err != nil {
			return err
		}

		// 2. Create Normal Agent with Anti-Affinity
		// Construct terms for "NOT (gpuSelector AND gpuAffinity)"
		// Since terms are ORed, we create one term for each label key with NotIn operator (for NodeSelector)
		// and one term for each negated matchExpression (for Affinity)
		terms := []corev1.NodeSelectorTerm{}

		// Negate NodeSelector
		for k, v := range gpuSpec.NodeSelector {
			terms = append(terms, corev1.NodeSelectorTerm{
				MatchExpressions: []corev1.NodeSelectorRequirement{
					{Key: k, Operator: corev1.NodeSelectorOpNotIn, Values: []string{v}},
				},
			})
		}

		// Negate Affinity (only if single term)
		if hasAffinity {
			if len(gpuAffinityTerms) == 1 {
				negated := negateNodeSelectorTerm(gpuAffinityTerms[0])
				terms = append(terms, negated...)
			} else if len(gpuAffinityTerms) > 1 {
				logger.Info("Warning: GPU Affinity has multiple terms, automatic anti-affinity for normal agent might be incomplete")
			}
		}

		if err := reconcileNodeAgentDaemonSet(ctx, r, logger, cr, "whatap-node-agent", img, resources, false, nil, terms); err != nil {
			return err
		}
	} else {
		// Legacy Mode
		// Ensure GPU specific agent is deleted
		gpuDS := &appsv1.DaemonSet{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "whatap-node-agent-gpu",
				Namespace: r.DefaultNamespace,
			},
		}
		if err := r.Client.Delete(ctx, gpuDS); err != nil {
			if !errors.IsNotFound(err) {
				logger.Error(err, "Failed to delete whatap-node-agent-gpu", "name", "whatap-node-agent-gpu")
			}
		}

		// Create Normal Agent (with GPU sidecar if enabled globally)
		if err := reconcileNodeAgentDaemonSet(ctx, r, logger, cr, "whatap-node-agent", img, resources, gpuSpec.Enabled, nil, nil); err != nil {
			return err
		}
	}

	// Create dcgm-exporter service if GPU monitoring is enabled and service is configured
	if cr.Spec.Features.K8sAgent.GpuMonitoring.Enabled {
		if err := ensureDcgmExporterService(ctx, r, logger, cr); err != nil {
			logger.Error(err, "Failed to create/update dcgm-exporter service")
			return err
		}
	}
	return nil
}

// nodeAgentUpdateStrategy resolves the NodeAgent DaemonSet update strategy from the CR.
// Unset fields keep the previous hard-coded default (RollingUpdate, maxUnavailable=1).
func nodeAgentUpdateStrategy(spec *appsv1.DaemonSetUpdateStrategy) appsv1.DaemonSetUpdateStrategy {
	defaultUnavailable := intstr.FromInt32(1)
	if spec == nil {
		return appsv1.DaemonSetUpdateStrategy{
			Type:          appsv1.RollingUpdateDaemonSetStrategyType,
			RollingUpdate: &appsv1.RollingUpdateDaemonSet{MaxUnavailable: &defaultUnavailable},
		}
	}
	strategy := *spec.DeepCopy()
	if strategy.Type == "" {
		strategy.Type = appsv1.RollingUpdateDaemonSetStrategyType
	}
	if strategy.Type != appsv1.RollingUpdateDaemonSetStrategyType {
		// OnDelete: rollingUpdate must not be set
		strategy.RollingUpdate = nil
		return strategy
	}
	if strategy.RollingUpdate == nil {
		strategy.RollingUpdate = &appsv1.RollingUpdateDaemonSet{}
	}
	// The node agent runs on the host network by default, so a surge pod on the same node
	// collides with the running pod and never becomes ready, which stalls the rollout.
	// maxSurge is therefore ignored. Without surge a zero maxUnavailable is rejected by the
	// API server, so it falls back to the default of 1 as well.
	strategy.RollingUpdate.MaxSurge = nil
	if mu := strategy.RollingUpdate.MaxUnavailable; mu == nil || isZeroIntOrPercent(*mu) {
		strategy.RollingUpdate.MaxUnavailable = &defaultUnavailable
	}
	return strategy
}

// isZeroIntOrPercent reports whether v is 0 or "0%". Invalid strings are left to API validation.
func isZeroIntOrPercent(v intstr.IntOrString) bool {
	n, err := intstr.GetScaledValueFromIntOrPercent(&v, 100, false)
	return err == nil && n == 0
}

func getNodeAgentDaemonSetSpec(image string, res *corev1.ResourceRequirements, cr *monitoringv2alpha1.WhatapAgent, dsName string, includeDcgm bool) appsv1.DaemonSetSpec {
	// Get the node agent component spec for easier access
	nodeSpec := cr.Spec.Features.K8sAgent.NodeAgent

	// Default tolerations for node agent
	defaultTolerations := []corev1.Toleration{
		{Key: "node-role.kubernetes.io/master", Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule},
		{Key: "node-role.kubernetes.io/control-plane", Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule},
	}

	// Merge default tolerations with any specified in the CR
	tolerations := append(defaultTolerations, nodeSpec.Tolerations...)

	// Create base labels and merge with custom labels if provided
	labels := map[string]string{"name": dsName}
	if includeDcgm {
		labels["whatap-gpu"] = "true"
	}
	if nodeSpec.PodLabels != nil {
		for k, v := range nodeSpec.PodLabels {
			labels[k] = v
		}
	}

	// Create pod annotations if provided
	var annotations map[string]string
	if nodeSpec.PodAnnotations != nil {
		annotations = make(map[string]string)
		for k, v := range nodeSpec.PodAnnotations {
			annotations[k] = v
		}
	}

	// Get node helper container resources
	helperResources := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceMemory: resourceMustParse("100Mi"),
			corev1.ResourceCPU:    resourceMustParse("100m"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceMemory: resourceMustParse("350Mi"),
			corev1.ResourceCPU:    resourceMustParse("200m"),
		},
	}
	if nodeSpec.NodeHelperContainer != nil && nodeSpec.NodeHelperContainer.Resources.Limits != nil {
		helperResources = nodeSpec.NodeHelperContainer.Resources
	}

	// Get node helper container image
	helperImage := image
	if nodeSpec.NodeHelperContainer != nil && nodeSpec.NodeHelperContainer.Image != "" {
		helperImage = nodeSpec.NodeHelperContainer.Image
	}

	// Get node helper container environment variables
	helperEnvs := []corev1.EnvVar{
		{
			Name: "NODE_NAME",
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{FieldPath: "spec.nodeName"},
			},
		},
	}
	if nodeSpec.NodeHelperContainer != nil && len(nodeSpec.NodeHelperContainer.Envs) > 0 {
		helperEnvs = append(helperEnvs, nodeSpec.NodeHelperContainer.Envs...)
	}

	// Get node agent container image
	agentImage := image
	if nodeSpec.NodeAgentContainer != nil && nodeSpec.NodeAgentContainer.Image != "" {
		agentImage = nodeSpec.NodeAgentContainer.Image
	}

	// Get node agent container resources
	agentResources := *res
	if nodeSpec.NodeAgentContainer != nil && nodeSpec.NodeAgentContainer.Resources.Limits != nil {
		agentResources = nodeSpec.NodeAgentContainer.Resources
	}

	// Get node agent container environment variables
	agentEnvs := []corev1.EnvVar{
		{
			Name: "NODE_IP",
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{FieldPath: "status.hostIP"},
			},
		},
		{
			Name: "NODE_NAME",
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{FieldPath: "spec.nodeName"},
			},
		},
		getWhatapLicenseEnvVar(cr),
		getWhatapHostEnvVar(cr),
		getWhatapPortEnvVar(cr),
		{
			Name: "WHATAP_MEM_LIMIT",
			ValueFrom: &corev1.EnvVarSource{
				ResourceFieldRef: &corev1.ResourceFieldSelector{
					ContainerName: "whatap-node-agent",
					Resource:      "limits.memory",
				},
			},
		},
		{Name: "HOST_PREFIX", Value: "/rootfs"},
		{Name: "whatap_server_agent_enabled", Value: "true"},
	}

	agentEnvs = append(agentEnvs, getGpuGroupLabelEnvVars(cr)...)
	agentEnvs = append(agentEnvs, getNamespaceFilterEnvVars(cr)...)

	// Add container-specific environment variables if provided
	if nodeSpec.NodeAgentContainer != nil && len(nodeSpec.NodeAgentContainer.Envs) > 0 {
		agentEnvs = append(agentEnvs, nodeSpec.NodeAgentContainer.Envs...)
	} else if len(nodeSpec.Envs) > 0 {
		// For backward compatibility, use the nodeSpec.Envs if NodeAgentContainer.Envs is not provided
		agentEnvs = append(agentEnvs, nodeSpec.Envs...)
	}

	var helperSecurityContext *corev1.SecurityContext
	if nodeSpec.NodeHelperContainer != nil {
		helperSecurityContext = nodeSpec.NodeHelperContainer.SecurityContext
	}

	var agentSecurityContext *corev1.SecurityContext
	if nodeSpec.NodeAgentContainer != nil {
		agentSecurityContext = nodeSpec.NodeAgentContainer.SecurityContext
	}

	// Determine imagePullSecrets (component override > global) for node agent
	nodeImagePullSecrets := nodeSpec.ImagePullSecrets
	if len(nodeImagePullSecrets) == 0 {
		nodeImagePullSecrets = cr.Spec.Features.K8sAgent.ImagePullSecrets
	}

	// Get runtime configuration (default to containerd)
	runtime := "containerd"
	if nodeSpec.Runtime != "" {
		runtime = nodeSpec.Runtime
	}

	// Define runtime socket configurations with optional hostPath override
	var runtimeVolumeMount corev1.VolumeMount
	var runtimeVolume corev1.Volume

	var volName string
	var mountPath string
	var hostPath string

	switch runtime {
	case "docker":
		volName = "dockerdomainsocket"
		mountPath = "/var/run/docker.sock"
		hostPath = "/var/run/docker.sock"
	case "crio":
		volName = "criodomainsocket"
		mountPath = "/var/run/crio/crio.sock"
		hostPath = "/var/run/crio/crio.sock"
	default: // containerd
		volName = "containerddomainsocket"
		mountPath = "/run/containerd/containerd.sock"
		hostPath = "/run/containerd/containerd.sock"
	}

	// If user provided an override for host socket path, apply it here (container mountPath remains the default)
	if nodeSpec.RuntimeSocketPath != "" {
		hostPath = nodeSpec.RuntimeSocketPath
	}

	runtimeVolumeMount = corev1.VolumeMount{
		Name:      volName,
		MountPath: mountPath,
	}

	typeSocket := corev1.HostPathSocket
	runtimeVolume = corev1.Volume{
		Name: volName,
		VolumeSource: corev1.VolumeSource{
			HostPath: &corev1.HostPathVolumeSource{Path: hostPath, Type: &typeSocket},
		},
	}

	hostToContainer := corev1.MountPropagationHostToContainer

	hostNetwork := boolValueOrDefault(nodeSpec.HostNetwork, true)

	dnsPolicy := corev1.DNSClusterFirst
	if hostNetwork {
		dnsPolicy = corev1.DNSClusterFirstWithHostNet
	}

	return appsv1.DaemonSetSpec{
		Selector: &metav1.LabelSelector{
			MatchLabels: map[string]string{"name": dsName},
		},
		UpdateStrategy:       nodeAgentUpdateStrategy(nodeSpec.UpdateStrategy),
		RevisionHistoryLimit: int32Ptr(10),
		Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{
				Labels:      labels,
				Annotations: annotations,
			},
			Spec: corev1.PodSpec{
				RestartPolicy:                 corev1.RestartPolicyAlways,
				TerminationGracePeriodSeconds: int64Ptr(30),
				SchedulerName:                 "default-scheduler",
				HostNetwork:                   hostNetwork,
				// RuntimeClassName and HostPID from CR
				RuntimeClassName: func() *string {
					if nodeSpec.RuntimeClassName != "" {
						return &nodeSpec.RuntimeClassName
					}
					return nil
				}(),
				HostPID:            nodeSpec.HostPID,
				DNSPolicy:          dnsPolicy,
				ServiceAccountName: "whatap",
				// Apply affinity/nodeSelector/priority from CR if specified
				Affinity:          nodeSpec.Affinity,
				NodeSelector:      nodeSpec.NodeSelector,
				PriorityClassName: nodeSpec.PriorityClassName,
				SecurityContext: func() *corev1.PodSecurityContext {
					if nodeSpec.PodSecurityContext != nil {
						return nodeSpec.PodSecurityContext
					}
					return &corev1.PodSecurityContext{
						RunAsUser:      int64Ptr(0),
						RunAsGroup:     int64Ptr(0),
						FSGroup:        int64Ptr(0),
						SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
					}
				}(),
				Containers: []corev1.Container{
					{
						Name:            "whatap-node-helper",
						Image:           helperImage,
						ImagePullPolicy: corev1.PullIfNotPresent,
						Command:         []string{"/data/agent/node/cadvisor_helper", "-port", "6801"},
						Ports:           []corev1.ContainerPort{{Name: "helperport", ContainerPort: 6801, Protocol: corev1.ProtocolTCP}},
						Env:             helperEnvs,
						Resources:       helperResources,
						SecurityContext: helperSecurityContext,
						VolumeMounts: []corev1.VolumeMount{
							{Name: "rootfs", MountPath: "/rootfs", ReadOnly: true, MountPropagation: &hostToContainer},
							{Name: "hostsys", MountPath: "/sys", ReadOnly: true},
							{Name: "hostdiskdevice", MountPath: "/dev/disk", ReadOnly: true},
							runtimeVolumeMount,
						},
					},
					{
						Name:            "whatap-node-agent",
						Image:           agentImage,
						ImagePullPolicy: corev1.PullIfNotPresent,
						Command:         []string{"/bin/entrypoint.sh"},
						Ports:           []corev1.ContainerPort{{Name: "nodeport", ContainerPort: 6600, Protocol: corev1.ProtocolTCP}},
						Env:             agentEnvs,
						Resources:       agentResources,
						SecurityContext: agentSecurityContext,
						VolumeMounts: []corev1.VolumeMount{
							{Name: "rootfs", MountPath: "/rootfs", ReadOnly: true, MountPropagation: &hostToContainer},
							{Name: "start-script-volume", MountPath: "/bin/entrypoint.sh", SubPath: "entrypoint.sh", ReadOnly: true},
							{Name: "whatap-config-volume", MountPath: "/whatap_conf"},
						},
					},
				},
				Tolerations:      tolerations,
				ImagePullSecrets: nodeImagePullSecrets,
				Volumes: []corev1.Volume{
					{Name: "rootfs", VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/"}}},
					{Name: "hostsys", VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/sys"}}},
					{Name: "hostdiskdevice", VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/dev/disk"}}},
					{Name: "start-script-volume", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{Name: "node-start-script"},
						DefaultMode:          int32Ptr(0555),
					}}},
					{Name: "whatap-config-volume", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
					runtimeVolume,
				},
			},
		},
	}
}

func createOrUpdateGpuConfigMap(ctx context.Context, r *WhatapAgentReconciler, logger logr.Logger, cr *monitoringv2alpha1.WhatapAgent) error {
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "dcgm-exporter-csv",
			Namespace: r.DefaultNamespace,
		},
	}
	op, err := controllerutil.CreateOrUpdate(ctx, r.Client, cm, func() error {
		cm.Data = map[string]string{"whatap-gpu.csv": gpu.WhatapGPUMetricsCSV}
		return nil
	})
	if err != nil {
		logger.Error(err, "Fail create/update dcgm-exporter-csv ConfigMap")
		return err
	}
	logResult(logger, "Whatap", "dcgm-exporter-csv ConfigMap", op)
	return nil
}

// ---------- GPU Exporter 추가 함수 ----------

const defaultGpuPodResourcesPath = "/var/lib/kubelet/pod-resources"

func addDcgmExporterToNodeAgent(podSpec *corev1.PodSpec, cr *monitoringv2alpha1.WhatapAgent) {
	gpuSpec := cr.Spec.Features.K8sAgent.GpuMonitoring
	podResourcesHostPath := defaultGpuPodResourcesPath
	if gpuSpec.PodResourcesPath != "" {
		podResourcesHostPath = gpuSpec.PodResourcesPath
	}

	// Check if a custom image is specified
	dcgmImage := "public.ecr.aws/whatap/dcgm-exporter:4.6.0-4.8.3-distroless"
	if gpuSpec.CustomImageFullName != "" {
		dcgmImage = gpuSpec.CustomImageFullName
	}

	// Default environment variables
	defaultEnvVars := []corev1.EnvVar{
		{Name: "DCGM_EXPORTER_LISTEN", Value: ":9400"},
		{Name: "DCGM_EXPORTER_KUBERNETES", Value: "true"},
		{Name: "DCGM_EXPORTER_COLLECTORS", Value: "/etc/dcgm-exporter/whatap-dcgm-exporter.csv"},
		{
			Name: "NODE_NAME",
			ValueFrom: &corev1.EnvVarSource{
				FieldRef: &corev1.ObjectFieldSelector{FieldPath: "spec.nodeName"},
			},
		},
	}

	// If groupLabel is set, enable dcgm-exporter to export selected Pod labels as metric labels
	if gpuSpec.GroupLabel != "" {
		allowlistRegex := gpuSpec.GroupLabelAllowlistRegex
		if allowlistRegex == "" {
			// Match the original Kubernetes label key (before sanitization)
			allowlistRegex = fmt.Sprintf("^(%s)$", regexp.QuoteMeta(gpuSpec.GroupLabel))
		}
		defaultEnvVars = append(defaultEnvVars,
			corev1.EnvVar{Name: "DCGM_EXPORTER_KUBERNETES_ENABLE_POD_LABELS", Value: "true"},
			corev1.EnvVar{Name: "DCGM_EXPORTER_KUBERNETES_POD_LABEL_ALLOWLIST_REGEX", Value: allowlistRegex},
		)
	}

	// If ClusterName is set, pass it as an environment variable
	if gpuSpec.ClusterName != "" {
		defaultEnvVars = append(defaultEnvVars,
			corev1.EnvVar{Name: "DCGM_EXPORTER_KUBERNETES_CLUSTER_NAME", Value: gpuSpec.ClusterName},
		)
	}

	// If Devices is set, configure which GPU entities to monitor (f=flex, g=physical GPU, i=MIG instance)
	if gpuSpec.Devices != "" && gpuSpec.Devices != "f" {
		defaultEnvVars = append(defaultEnvVars,
			corev1.EnvVar{Name: "DCGM_EXPORTER_DEVICES_STR", Value: gpuSpec.Devices},
		)
	}

	// If HostEngine is enabled, auto-set remoteHostEngineInfo to connect to the sidecar
	hostEnginePort := int32(5555)
	if gpuSpec.HostEngine != nil && gpuSpec.HostEngine.Enabled {
		if gpuSpec.HostEngine.Port != 0 {
			hostEnginePort = gpuSpec.HostEngine.Port
		}
		defaultEnvVars = append(defaultEnvVars,
			corev1.EnvVar{Name: "DCGM_REMOTE_HOSTENGINE_INFO", Value: fmt.Sprintf("localhost:%d", hostEnginePort)},
		)
	} else if gpuSpec.RemoteHostEngineInfo != "" {
		// If RemoteHostEngineInfo is set manually, connect to a remote DCGM host engine
		defaultEnvVars = append(defaultEnvVars,
			corev1.EnvVar{Name: "DCGM_REMOTE_HOSTENGINE_INFO", Value: gpuSpec.RemoteHostEngineInfo},
		)
	}

	envVars := make([]corev1.EnvVar, len(defaultEnvVars))
	copy(envVars, defaultEnvVars)

	// Append or overwrite user-defined environment variables
	if len(gpuSpec.Envs) > 0 {
		for _, userEnv := range gpuSpec.Envs {
			// An explicitly empty remote hostengine address opts the exporter back into
			// embedded DCGM mode while keeping the hostengine sidecar available.
			if userEnv.Name == "DCGM_REMOTE_HOSTENGINE_INFO" && userEnv.Value == "" && userEnv.ValueFrom == nil {
				filtered := envVars[:0]
				for _, env := range envVars {
					if env.Name != userEnv.Name {
						filtered = append(filtered, env)
					}
				}
				envVars = filtered
				continue
			}

			found := false
			for i, env := range envVars {
				if env.Name == userEnv.Name {
					envVars[i] = userEnv
					found = true
					break
				}
			}
			if !found {
				envVars = append(envVars, userEnv)
			}
		}
	}

	dcgmContainer := corev1.Container{
		Name:            "dcgm-exporter",
		Image:           dcgmImage,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Env:             envVars,
		Ports:           []corev1.ContainerPort{{Name: "metrics", ContainerPort: 9400, Protocol: corev1.ProtocolTCP}},
		Resources:       gpuSpec.Resources,
		SecurityContext: &corev1.SecurityContext{
			RunAsNonRoot: boolPtr(false),
			RunAsUser:    int64Ptr(0),
			Capabilities: &corev1.Capabilities{
				Add: []corev1.Capability{"SYS_ADMIN"},
			},
		},
		VolumeMounts: []corev1.VolumeMount{
			{Name: "pod-gpu-resources", MountPath: defaultGpuPodResourcesPath, ReadOnly: true},
			{Name: "whatap-dcgm-exporter-csv", MountPath: "/etc/dcgm-exporter/whatap-dcgm-exporter.csv", SubPath: "whatap-gpu.csv", ReadOnly: true},
		},
	}
	podSpec.Containers = append(podSpec.Containers, dcgmContainer)

	// Add DCGM host engine sidecar container if enabled
	if gpuSpec.HostEngine != nil && gpuSpec.HostEngine.Enabled {
		hostEngineImage := "nvcr.io/nvidia/cloud-native/dcgm:4.6.0-1-ubuntu24.04"
		if gpuSpec.HostEngine.CustomImageFullName != "" {
			hostEngineImage = gpuSpec.HostEngine.CustomImageFullName
		}

		hostEngineContainer := corev1.Container{
			Name:            "dcgm-hostengine",
			Image:           hostEngineImage,
			ImagePullPolicy: corev1.PullIfNotPresent,
			Ports:           []corev1.ContainerPort{{Name: "he", ContainerPort: hostEnginePort, HostPort: hostEnginePort, Protocol: corev1.ProtocolTCP}},
			Resources:       gpuSpec.HostEngine.Resources,
			SecurityContext: &corev1.SecurityContext{
				RunAsNonRoot:             boolPtr(false),
				RunAsUser:                int64Ptr(0),
				AllowPrivilegeEscalation: boolPtr(true),
				Capabilities: &corev1.Capabilities{
					Add: []corev1.Capability{"SYS_ADMIN"},
				},
			},
			LivenessProbe: &corev1.Probe{
				ProbeHandler:        corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(hostEnginePort)}},
				InitialDelaySeconds: 5,
				PeriodSeconds:       10,
			},
			ReadinessProbe: &corev1.Probe{
				ProbeHandler:        corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(hostEnginePort)}},
				InitialDelaySeconds: 3,
				PeriodSeconds:       5,
			},
		}
		podSpec.Containers = append(podSpec.Containers, hostEngineContainer)
	}

	podSpec.Volumes = append(podSpec.Volumes,
		corev1.Volume{
			Name: "pod-gpu-resources",
			VolumeSource: corev1.VolumeSource{
				HostPath: &corev1.HostPathVolumeSource{Path: podResourcesHostPath},
			},
		},
		corev1.Volume{
			Name: "whatap-dcgm-exporter-csv",
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{Name: "dcgm-exporter-csv"},
				},
			},
		},
	)
}

// ensureDcgmExporterService creates or updates the service for dcgm-exporter
func ensureDcgmExporterService(ctx context.Context, r *WhatapAgentReconciler, logger logr.Logger, cr *monitoringv2alpha1.WhatapAgent) error {
	// Check if GPU monitoring is enabled
	if !cr.Spec.Features.K8sAgent.GpuMonitoring.Enabled {
		return nil
	}

	// Check if service is explicitly disabled
	if cr.Spec.Features.K8sAgent.GpuMonitoring.Service != nil && !cr.Spec.Features.K8sAgent.GpuMonitoring.Service.Enabled {
		return nil
	}

	// Determine the namespace for the service
	serviceNamespace := r.DefaultNamespace
	if cr.Spec.Features.K8sAgent.Namespace != "" {
		serviceNamespace = cr.Spec.Features.K8sAgent.Namespace
	}

	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "dcgm-exporter-service",
			Namespace: serviceNamespace,
			Labels: map[string]string{
				"app.kubernetes.io/name":       "dcgm-exporter",
				"app.kubernetes.io/managed-by": "whatap-operator",
			},
		},
	}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, svc, func() error {
		// Enforce labels
		if svc.Labels == nil {
			svc.Labels = make(map[string]string)
		}
		svc.Labels["app.kubernetes.io/name"] = "dcgm-exporter"
		svc.Labels["app.kubernetes.io/managed-by"] = "whatap-operator"

		// Set WhatapAgent instance as the owner and controller
		if err := controllerutil.SetControllerReference(cr, svc, r.Scheme); err != nil {
			return err
		}
		// Set default values
		serviceType := corev1.ServiceTypeNodePort
		port := int32(9400)
		nodePort := int32(30400)

		// Use configured values if provided
		if cr.Spec.Features.K8sAgent.GpuMonitoring.Service != nil {
			if cr.Spec.Features.K8sAgent.GpuMonitoring.Service.Type != "" {
				serviceType = cr.Spec.Features.K8sAgent.GpuMonitoring.Service.Type
			}
			if cr.Spec.Features.K8sAgent.GpuMonitoring.Service.Port != 0 {
				port = cr.Spec.Features.K8sAgent.GpuMonitoring.Service.Port
			}
			if cr.Spec.Features.K8sAgent.GpuMonitoring.Service.NodePort != 0 {
				nodePort = cr.Spec.Features.K8sAgent.GpuMonitoring.Service.NodePort
			}
		}

		// Backup existing ClusterIP
		clusterIP := svc.Spec.ClusterIP

		svc.Spec = corev1.ServiceSpec{
			Selector: map[string]string{
				"whatap-gpu": "true",
			},
			Type: serviceType,
			Ports: []corev1.ServicePort{{
				Name:       "metrics",
				Port:       port,
				TargetPort: intstr.FromInt32(9400),
				Protocol:   corev1.ProtocolTCP,
			}},
		}

		// Restore ClusterIP if it existed
		if clusterIP != "" {
			svc.Spec.ClusterIP = clusterIP
		}

		// If NodePort, enforce externalTrafficPolicy: Local and set NodePort
		if serviceType == corev1.ServiceTypeNodePort {
			svc.Spec.ExternalTrafficPolicy = corev1.ServiceExternalTrafficPolicyTypeLocal
			internalTrafficPolicy := corev1.ServiceInternalTrafficPolicyLocal
			svc.Spec.InternalTrafficPolicy = &internalTrafficPolicy

			if nodePort != 0 {
				svc.Spec.Ports[0].NodePort = nodePort
			}
		}

		return nil
	})

	if err != nil {
		logger.Error(err, "Failed to create/update dcgm-exporter service")
		return err
	}

	logger.Info("Successfully created/updated dcgm-exporter service")
	return nil
}

// 나머지 설치 함수(스펙이 없음)
func installApiserverMonitor(ctx context.Context, r *WhatapAgentReconciler, logger logr.Logger, cr *monitoringv2alpha1.WhatapAgent) error {
	return nil
}
func installEtcdMonitor(ctx context.Context, r *WhatapAgentReconciler, logger logr.Logger, cr *monitoringv2alpha1.WhatapAgent) error {
	return nil
}
func installSchedulerMonitor(ctx context.Context, r *WhatapAgentReconciler, logger logr.Logger, cr *monitoringv2alpha1.WhatapAgent) error {
	return nil
}

// Helper to convert LabelSelector to interface{}
func convertLabelSelector(selector metav1.LabelSelector) map[string]interface{} {
	result := make(map[string]interface{})
	if len(selector.MatchLabels) > 0 {
		result["matchLabels"] = selector.MatchLabels
	}
	if len(selector.MatchExpressions) > 0 {
		matchExpressions := make([]interface{}, 0)
		for _, expr := range selector.MatchExpressions {
			exprMap := make(map[string]interface{})
			exprMap["key"] = expr.Key
			exprMap["operator"] = string(expr.Operator)
			exprMap["values"] = expr.Values
			matchExpressions = append(matchExpressions, exprMap)
		}
		result["matchExpressions"] = matchExpressions
	}
	return result
}

// Helper to convert RelabelConfigs to interface{}
// Always renders snake_case keys (source_labels/target_label); camelCase CR
// input (sourceLabels/targetLabel, Prometheus Operator style) is absorbed here
// via the Effective* accessors.
func convertRelabelConfigs(configs []monitoringv2alpha1.MetricRelabelConfig) []interface{} {
	relabelConfigs := make([]interface{}, 0)
	for _, rc := range configs {
		rcMap := make(map[string]interface{})
		if sourceLabels := rc.EffectiveSourceLabels(); len(sourceLabels) > 0 {
			rcMap["source_labels"] = sourceLabels
		}
		if rc.Separator != "" {
			rcMap["separator"] = rc.Separator
		}
		if rc.Regex != "" {
			rcMap["regex"] = rc.Regex
		}
		if rc.Modulus != 0 {
			rcMap["modulus"] = rc.Modulus
		}
		if targetLabel := rc.EffectiveTargetLabel(); targetLabel != "" {
			rcMap["target_label"] = targetLabel
		}
		if rc.Replacement != "" {
			rcMap["replacement"] = rc.Replacement
		}
		if rc.Action != "" {
			rcMap["action"] = rc.Action
		}
		relabelConfigs = append(relabelConfigs, rcMap)
	}
	return relabelConfigs
}

// buildAuthorizationMap renders an AuthorizationConfig into the map form used
// in scrape_config.yaml. Returns nil when auth is nil. The credentialsSecret is
// rendered as a reference ({name,key,namespace}); OpenAgent reads it at runtime
// via the Kubernetes API, so no volume mount is required (same as basicAuth).
func buildAuthorizationMap(auth *monitoringv2alpha1.AuthorizationConfig) map[string]interface{} {
	if auth == nil {
		return nil
	}
	m := make(map[string]interface{})
	if auth.Type != "" {
		m["type"] = auth.Type
	}
	if auth.Credentials != "" {
		m["credentials"] = auth.Credentials
	}
	if auth.CredentialsEnv != "" {
		m["credentialsEnv"] = auth.CredentialsEnv
	}
	if auth.CredentialsFile != "" {
		m["credentialsFile"] = auth.CredentialsFile
	}
	if auth.CredentialsSecret != nil {
		m["credentialsSecret"] = map[string]interface{}{
			"name":      auth.CredentialsSecret.Name,
			"key":       auth.CredentialsSecret.Key,
			"namespace": auth.CredentialsSecret.Namespace,
		}
	}
	return m
}

// Helper to convert Endpoints to interface{}
func convertEndpoints(endpoints []monitoringv2alpha1.OpenAgentEndpoint) []interface{} {
	result := make([]interface{}, 0)
	for _, endpoint := range endpoints {
		endpointMap := make(map[string]interface{})

		if endpoint.Port != "" {
			endpointMap["port"] = endpoint.Port
		}
		if endpoint.Address != "" {
			endpointMap["address"] = endpoint.Address
		}
		if endpoint.Path != "" {
			endpointMap["path"] = endpoint.Path
		}
		if endpoint.Interval != "" {
			endpointMap["interval"] = endpoint.Interval
		}
		if endpoint.Scheme != "" {
			endpointMap["scheme"] = endpoint.Scheme
		}
		if endpoint.BasicAuth != nil {
			basicAuth := make(map[string]interface{})
			if endpoint.BasicAuth.Username != nil {
				basicAuth["username"] = map[string]interface{}{
					"name":      endpoint.BasicAuth.Username.Name,
					"key":       endpoint.BasicAuth.Username.Key,
					"namespace": endpoint.BasicAuth.Username.Namespace,
				}
			}
			if endpoint.BasicAuth.Password != nil {
				basicAuth["password"] = map[string]interface{}{
					"name":      endpoint.BasicAuth.Password.Name,
					"key":       endpoint.BasicAuth.Password.Key,
					"namespace": endpoint.BasicAuth.Password.Namespace,
				}
			}
			endpointMap["basicAuth"] = basicAuth
		}
		if auth := buildAuthorizationMap(endpoint.Authorization); auth != nil {
			endpointMap["authorization"] = auth
		}
		if endpoint.TLSConfig != nil {
			tlsConfig := make(map[string]interface{})
			tlsConfig["insecureSkipVerify"] = endpoint.TLSConfig.InsecureSkipVerify
			if endpoint.TLSConfig.CAFile != "" {
				tlsConfig["caFile"] = endpoint.TLSConfig.CAFile
			} else if endpoint.TLSConfig.CASecret != nil {
				tlsConfig["caFile"] = fmt.Sprintf("/etc/ssl/certs/%s/%s",
					endpoint.TLSConfig.CASecret.Name,
					endpoint.TLSConfig.CASecret.Key)
			}
			if endpoint.TLSConfig.CertFile != "" {
				tlsConfig["certFile"] = endpoint.TLSConfig.CertFile
			} else if endpoint.TLSConfig.CertSecret != nil {
				tlsConfig["certFile"] = fmt.Sprintf("/etc/ssl/certs/%s/%s",
					endpoint.TLSConfig.CertSecret.Name,
					endpoint.TLSConfig.CertSecret.Key)
			}
			if endpoint.TLSConfig.KeyFile != "" {
				tlsConfig["keyFile"] = endpoint.TLSConfig.KeyFile
			} else if endpoint.TLSConfig.KeySecret != nil {
				tlsConfig["keyFile"] = fmt.Sprintf("/etc/ssl/certs/%s/%s",
					endpoint.TLSConfig.KeySecret.Name,
					endpoint.TLSConfig.KeySecret.Key)
			}
			if endpoint.TLSConfig.ServerName != "" {
				tlsConfig["serverName"] = endpoint.TLSConfig.ServerName
			}
			endpointMap["tlsConfig"] = tlsConfig
		}
		if len(endpoint.Params) > 0 {
			endpointMap["params"] = endpoint.Params
		}
		if endpoint.AddNodeLabel {
			endpointMap["addNodeLabel"] = endpoint.AddNodeLabel
		}
		if len(endpoint.MetricRelabelConfigs) > 0 {
			endpointMap["metricRelabelConfigs"] = convertRelabelConfigs(endpoint.MetricRelabelConfigs)
		}
		result = append(result, endpointMap)
	}
	return result
}

// generateScrapeConfig generates the scrape_config.yaml content from the CR
func generateScrapeConfig(cr *monitoringv2alpha1.WhatapAgent, defaultNamespace string, podMonitors *monitoringv2alpha1.WhatapPodMonitorList, serviceMonitors *monitoringv2alpha1.WhatapServiceMonitorList, staticEndpoints *monitoringv2alpha1.WhatapStaticEndpointList) string {
	// Define the structure for the scrape config
	type ScrapeConfig struct {
		Features struct {
			OpenAgent struct {
				Enabled bool          `yaml:"enabled"`
				Targets []interface{} `yaml:"targets,omitempty"`
			} `yaml:"openAgent"`
		} `yaml:"features"`
	}

	// Create the scrape config
	config := ScrapeConfig{}
	config.Features.OpenAgent.Enabled = cr.Spec.Features.OpenAgent.Enabled

	// Convert targets to interface{} for YAML marshaling
	for _, target := range cr.Spec.Features.OpenAgent.Targets {
		// Skip disabled targets
		if !target.Enabled {
			continue
		}

		targetMap := make(map[string]interface{})
		targetMap["targetName"] = target.TargetName
		targetMap["type"] = target.Type
		targetMap["enabled"] = target.Enabled

		// Add namespaceSelector if present
		if len(target.NamespaceSelector.MatchNames) > 0 || len(target.NamespaceSelector.MatchLabels) > 0 || len(target.NamespaceSelector.MatchExpressions) > 0 {
			nsSelector := make(map[string]interface{})
			if len(target.NamespaceSelector.MatchNames) > 0 {
				nsSelector["matchNames"] = target.NamespaceSelector.MatchNames
			}
			if len(target.NamespaceSelector.MatchLabels) > 0 {
				nsSelector["matchLabels"] = target.NamespaceSelector.MatchLabels
			}
			if len(target.NamespaceSelector.MatchExpressions) > 0 {
				// Convert match expressions to interface{}
				matchExpressions := make([]interface{}, 0)
				for _, expr := range target.NamespaceSelector.MatchExpressions {
					exprMap := make(map[string]interface{})
					exprMap["key"] = expr.Key
					exprMap["operator"] = expr.Operator
					exprMap["values"] = expr.Values
					matchExpressions = append(matchExpressions, exprMap)
				}
				nsSelector["matchExpressions"] = matchExpressions
			}
			targetMap["namespaceSelector"] = nsSelector
		}

		// Add selector if present
		if len(target.Selector.MatchLabels) > 0 || len(target.Selector.MatchExpressions) > 0 {
			selector := make(map[string]interface{})

			// Add matchLabels if present
			if len(target.Selector.MatchLabels) > 0 {
				selector["matchLabels"] = target.Selector.MatchLabels
			}

			// Add matchExpressions if present
			if len(target.Selector.MatchExpressions) > 0 {
				matchExpressions := make([]interface{}, 0)
				for _, expr := range target.Selector.MatchExpressions {
					exprMap := make(map[string]interface{})
					exprMap["key"] = expr.Key
					exprMap["operator"] = expr.Operator
					exprMap["values"] = expr.Values
					matchExpressions = append(matchExpressions, exprMap)
				}
				selector["matchExpressions"] = matchExpressions
			}

			targetMap["selector"] = selector
		}

		// Add RelabelConfigs if present
		if len(target.RelabelConfigs) > 0 {
			targetMap["relabelConfigs"] = convertRelabelConfigs(target.RelabelConfigs)
		}

		// Add endpoints if present
		if len(target.Endpoints) > 0 {
			endpoints := make([]interface{}, 0)
			for _, endpoint := range target.Endpoints {
				endpointMap := make(map[string]interface{})

				// Add port for PodMonitor/ServiceMonitor or address for StaticEndpoints
				if endpoint.Port != "" {
					endpointMap["port"] = endpoint.Port
				}
				if endpoint.Address != "" {
					endpointMap["address"] = endpoint.Address
				}

				if endpoint.Path != "" {
					endpointMap["path"] = endpoint.Path
				}
				if endpoint.Interval != "" {
					endpointMap["interval"] = endpoint.Interval
				}
				if endpoint.Scheme != "" {
					endpointMap["scheme"] = endpoint.Scheme
				}
				// Add Basic Auth if present
				if endpoint.BasicAuth != nil {
					basicAuth := make(map[string]interface{})
					if endpoint.BasicAuth.Username != nil {
						basicAuth["username"] = map[string]interface{}{
							"name":      endpoint.BasicAuth.Username.Name,
							"key":       endpoint.BasicAuth.Username.Key,
							"namespace": endpoint.BasicAuth.Username.Namespace,
						}
					}
					if endpoint.BasicAuth.Password != nil {
						basicAuth["password"] = map[string]interface{}{
							"name":      endpoint.BasicAuth.Password.Name,
							"key":       endpoint.BasicAuth.Password.Key,
							"namespace": endpoint.BasicAuth.Password.Namespace,
						}
					}
					endpointMap["basicAuth"] = basicAuth
				}

				// Add Authorization (e.g. Bearer token) if present
				if auth := buildAuthorizationMap(endpoint.Authorization); auth != nil {
					endpointMap["authorization"] = auth
				}

				// Add TLS config if present
				if endpoint.TLSConfig != nil {
					tlsConfig := make(map[string]interface{})
					tlsConfig["insecureSkipVerify"] = endpoint.TLSConfig.InsecureSkipVerify

					// Add CA configuration (prefer file path over secret)
					if endpoint.TLSConfig.CAFile != "" {
						tlsConfig["caFile"] = endpoint.TLSConfig.CAFile
					} else if endpoint.TLSConfig.CASecret != nil {
						tlsConfig["caFile"] = fmt.Sprintf("/etc/ssl/certs/%s/%s",
							endpoint.TLSConfig.CASecret.Name,
							endpoint.TLSConfig.CASecret.Key)
					}

					// Add client certificate configuration (prefer file path over secret)
					if endpoint.TLSConfig.CertFile != "" {
						tlsConfig["certFile"] = endpoint.TLSConfig.CertFile
					} else if endpoint.TLSConfig.CertSecret != nil {
						tlsConfig["certFile"] = fmt.Sprintf("/etc/ssl/certs/%s/%s",
							endpoint.TLSConfig.CertSecret.Name,
							endpoint.TLSConfig.CertSecret.Key)
					}

					// Add client key configuration (prefer file path over secret)
					if endpoint.TLSConfig.KeyFile != "" {
						tlsConfig["keyFile"] = endpoint.TLSConfig.KeyFile
					} else if endpoint.TLSConfig.KeySecret != nil {
						tlsConfig["keyFile"] = fmt.Sprintf("/etc/ssl/certs/%s/%s",
							endpoint.TLSConfig.KeySecret.Name,
							endpoint.TLSConfig.KeySecret.Key)
					}

					// Add server name if specified
					if endpoint.TLSConfig.ServerName != "" {
						tlsConfig["serverName"] = endpoint.TLSConfig.ServerName
					}

					endpointMap["tlsConfig"] = tlsConfig
				}

				// Add params if present
				if len(endpoint.Params) > 0 {
					endpointMap["params"] = endpoint.Params
				}

				// Add addNodeLabel if present
				if endpoint.AddNodeLabel {
					endpointMap["addNodeLabel"] = endpoint.AddNodeLabel
				}

				// Add metricRelabelConfigs if present at endpoint level
				if len(endpoint.MetricRelabelConfigs) > 0 {
					endpointMap["metricRelabelConfigs"] = convertRelabelConfigs(endpoint.MetricRelabelConfigs)
				}

				endpoints = append(endpoints, endpointMap)
			}
			targetMap["endpoints"] = endpoints
		}

		config.Features.OpenAgent.Targets = append(config.Features.OpenAgent.Targets, toOrderedYAML(targetMap))
	}

	// Process WhatapPodMonitors
	if podMonitors != nil {
		for _, monitor := range podMonitors.Items {
			targetMap := make(map[string]interface{})

			// Generate target name: <Namespace>/<Name>
			targetName := fmt.Sprintf("%s/%s", monitor.Namespace, monitor.Name)
			targetMap["targetName"] = targetName
			targetMap["type"] = "PodMonitor"
			targetMap["enabled"] = true

			// Namespace Selector
			nsSelector := make(map[string]interface{})
			if monitor.Spec.NamespaceSelector != nil {
				// User provided a selector
				if len(monitor.Spec.NamespaceSelector.MatchNames) > 0 {
					nsSelector["matchNames"] = monitor.Spec.NamespaceSelector.MatchNames
				}
				if len(monitor.Spec.NamespaceSelector.MatchLabels) > 0 {
					nsSelector["matchLabels"] = monitor.Spec.NamespaceSelector.MatchLabels
				}
				if len(monitor.Spec.NamespaceSelector.MatchExpressions) > 0 {
					matchExpressions := make([]interface{}, 0)
					for _, expr := range monitor.Spec.NamespaceSelector.MatchExpressions {
						exprMap := make(map[string]interface{})
						exprMap["key"] = expr.Key
						exprMap["operator"] = expr.Operator
						exprMap["values"] = expr.Values
						matchExpressions = append(matchExpressions, exprMap)
					}
					nsSelector["matchExpressions"] = matchExpressions
				}
			} else {
				// Default to CR's namespace
				nsSelector["matchNames"] = []string{monitor.Namespace}
			}
			targetMap["namespaceSelector"] = nsSelector

			// Selector
			targetMap["selector"] = convertLabelSelector(monitor.Spec.Selector)

			// RelabelConfigs
			var relabelConfigs []interface{}
			if len(monitor.Spec.RelabelConfigs) > 0 {
				relabelConfigs = convertRelabelConfigs(monitor.Spec.RelabelConfigs)
			}

			// JobLabel
			if monitor.Spec.JobLabel != "" {
				jobRelabel := make(map[string]interface{})
				jobRelabel["source_labels"] = []string{monitor.Spec.JobLabel}
				jobRelabel["target_label"] = "job"
				jobRelabel["action"] = "replace"
				relabelConfigs = append(relabelConfigs, jobRelabel)
			}

			if len(relabelConfigs) > 0 {
				targetMap["relabelConfigs"] = relabelConfigs
			}

			// Endpoints
			if len(monitor.Spec.Endpoints) > 0 {
				targetMap["endpoints"] = convertEndpoints(monitor.Spec.Endpoints)
			}

			config.Features.OpenAgent.Targets = append(config.Features.OpenAgent.Targets, toOrderedYAML(targetMap))
		}
	}

	// Process WhatapServiceMonitors
	if serviceMonitors != nil {
		for _, monitor := range serviceMonitors.Items {
			targetMap := make(map[string]interface{})

			targetName := fmt.Sprintf("%s/%s", monitor.Namespace, monitor.Name)
			targetMap["targetName"] = targetName
			targetMap["type"] = "ServiceMonitor"
			targetMap["enabled"] = true

			// Namespace Selector
			nsSelector := make(map[string]interface{})
			if monitor.Spec.NamespaceSelector != nil {
				// User provided a selector
				if len(monitor.Spec.NamespaceSelector.MatchNames) > 0 {
					nsSelector["matchNames"] = monitor.Spec.NamespaceSelector.MatchNames
				}
				if len(monitor.Spec.NamespaceSelector.MatchLabels) > 0 {
					nsSelector["matchLabels"] = monitor.Spec.NamespaceSelector.MatchLabels
				}
				if len(monitor.Spec.NamespaceSelector.MatchExpressions) > 0 {
					matchExpressions := make([]interface{}, 0)
					for _, expr := range monitor.Spec.NamespaceSelector.MatchExpressions {
						exprMap := make(map[string]interface{})
						exprMap["key"] = expr.Key
						exprMap["operator"] = expr.Operator
						exprMap["values"] = expr.Values
						matchExpressions = append(matchExpressions, exprMap)
					}
					nsSelector["matchExpressions"] = matchExpressions
				}
			} else {
				// Default to CR's namespace
				nsSelector["matchNames"] = []string{monitor.Namespace}
			}
			targetMap["namespaceSelector"] = nsSelector

			targetMap["selector"] = convertLabelSelector(monitor.Spec.Selector)

			// RelabelConfigs
			var relabelConfigs []interface{}
			if len(monitor.Spec.RelabelConfigs) > 0 {
				relabelConfigs = convertRelabelConfigs(monitor.Spec.RelabelConfigs)
			}

			// JobLabel
			if monitor.Spec.JobLabel != "" {
				jobRelabel := make(map[string]interface{})
				jobRelabel["source_labels"] = []string{monitor.Spec.JobLabel}
				jobRelabel["target_label"] = "job"
				jobRelabel["action"] = "replace"
				relabelConfigs = append(relabelConfigs, jobRelabel)
			}

			if len(relabelConfigs) > 0 {
				targetMap["relabelConfigs"] = relabelConfigs
			}

			if len(monitor.Spec.Endpoints) > 0 {
				targetMap["endpoints"] = convertEndpoints(monitor.Spec.Endpoints)
			}

			config.Features.OpenAgent.Targets = append(config.Features.OpenAgent.Targets, toOrderedYAML(targetMap))
		}
	}

	// Process WhatapStaticEndpoints
	// StaticEndpoints target fixed addresses directly, so no selector/namespaceSelector is emitted.
	if staticEndpoints != nil {
		for _, se := range staticEndpoints.Items {
			targetMap := make(map[string]interface{})

			// Generate target name: <Namespace>/<Name>
			targetName := fmt.Sprintf("%s/%s", se.Namespace, se.Name)
			targetMap["targetName"] = targetName
			targetMap["type"] = "StaticEndpoints"
			targetMap["enabled"] = true

			// RelabelConfigs
			var relabelConfigs []interface{}
			if len(se.Spec.RelabelConfigs) > 0 {
				relabelConfigs = convertRelabelConfigs(se.Spec.RelabelConfigs)
			}

			// JobLabel
			if se.Spec.JobLabel != "" {
				jobRelabel := make(map[string]interface{})
				jobRelabel["source_labels"] = []string{se.Spec.JobLabel}
				jobRelabel["target_label"] = "job"
				jobRelabel["action"] = "replace"
				relabelConfigs = append(relabelConfigs, jobRelabel)
			}

			if len(relabelConfigs) > 0 {
				targetMap["relabelConfigs"] = relabelConfigs
			}

			// Endpoints (convertEndpoints already handles the address field for StaticEndpoints)
			if len(se.Spec.Endpoints) > 0 {
				targetMap["endpoints"] = convertEndpoints(se.Spec.Endpoints)
			}

			config.Features.OpenAgent.Targets = append(config.Features.OpenAgent.Targets, toOrderedYAML(targetMap))
		}
	}

	// Auto-add GPU monitoring target if gpuMonitoring is enabled
	if cr.Spec.Features.K8sAgent.GpuMonitoring.Enabled {
		// Determine correct agent name
		gpuSpec := cr.Spec.Features.K8sAgent.GpuMonitoring
		hasNodeSelector := len(gpuSpec.NodeSelector) > 0
		hasAffinity := gpuSpec.Affinity != nil && gpuSpec.Affinity.NodeAffinity != nil && gpuSpec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution != nil

		targetAgentName := "whatap-node-agent"
		if hasNodeSelector || hasAffinity {
			targetAgentName = "whatap-node-agent-gpu"
		}

		// Prepare agent labels for duplicate check
		nodeSpec := cr.Spec.Features.K8sAgent.NodeAgent
		agentLabels := map[string]string{
			"name": targetAgentName,
		}
		if gpuSpec.Enabled {
			agentLabels["whatap-gpu"] = "true"
		}
		for k, v := range nodeSpec.PodLabels {
			agentLabels[k] = v
		}
		identityKeys := []string{"name", "whatap-gpu", "app", "app.kubernetes.io/name", "app.kubernetes.io/instance"}

		// Helper to check if matchLabels matches agentLabels AND uses an identity key
		checkDuplicate := func(matchLabels map[string]string) bool {
			if len(matchLabels) == 0 {
				return false
			}
			match := true
			hasIdentityKey := false
			for k, v := range matchLabels {
				if agentVal, ok := agentLabels[k]; !ok || agentVal != v {
					match = false
					break
				}
				if contains(identityKeys, k) {
					hasIdentityKey = true
				}
			}
			return match && hasIdentityKey
		}

		// Check for duplicate targets to avoid conflicts
		gpuTargetName := "dcgm-exporter-auto"
		isDuplicate := false

		for _, existingTarget := range config.Features.OpenAgent.Targets {
			// Targets can be either map[string]interface{} (legacy) or yaml.MapSlice (deterministic output)
			var targetNameVal interface{}
			var selectorVal interface{}
			switch t := existingTarget.(type) {
			case map[string]interface{}:
				targetNameVal = t["targetName"]
				selectorVal = t["selector"]
			case yaml.MapSlice:
				for _, it := range t {
					k, ok := it.Key.(string)
					if !ok {
						continue
					}
					switch k {
					case "targetName":
						targetNameVal = it.Value
					case "selector":
						selectorVal = it.Value
					}
				}
			}

			if targetNameVal == gpuTargetName {
				isDuplicate = true
				break
			}

			// Also check if there's already a target for whatap-node-agent pods
			if selectorVal == nil {
				continue
			}

			// Check if the selector matches the agent's identity
			switch sel := selectorVal.(type) {
			case map[string]interface{}:
				if matchLabels, ok := sel["matchLabels"]; ok {
					if labelsMap, ok := matchLabels.(map[string]string); ok {
						if checkDuplicate(labelsMap) {
							isDuplicate = true
							break
						}
					} else if labelsMapInterface, ok := matchLabels.(map[string]interface{}); ok {
						convertedMap := make(map[string]string)
						for k, v := range labelsMapInterface {
							if s, ok := v.(string); ok {
								convertedMap[k] = s
							}
						}
						if checkDuplicate(convertedMap) {
							isDuplicate = true
							break
						}
					}
				}
			case yaml.MapSlice:
				for _, it := range sel {
					k, ok := it.Key.(string)
					if !ok || k != "matchLabels" {
						continue
					}

					convertedMap := make(map[string]string)
					switch ml := it.Value.(type) {
					case map[string]string:
						convertedMap = ml
					case yaml.MapSlice:
						for _, lab := range ml {
							kk, ok := lab.Key.(string)
							if ok {
								if vv, ok := lab.Value.(string); ok {
									convertedMap[kk] = vv
								}
							}
						}
					case map[interface{}]interface{}:
						for k, v := range ml {
							if ks, ok := k.(string); ok {
								if vs, ok := v.(string); ok {
									convertedMap[ks] = vs
								}
							}
						}
					}

					if checkDuplicate(convertedMap) {
						isDuplicate = true
					}
				}
			}
			if isDuplicate {
				break
			}
		}

		// Only add GPU target if no duplicate exists
		if !isDuplicate {
			gpuTargetMap := make(map[string]interface{})
			gpuTargetMap["targetName"] = gpuTargetName
			gpuTargetMap["type"] = "PodMonitor"
			gpuTargetMap["enabled"] = true

			// Use dynamic namespace with proper priority
			targetNamespace := defaultNamespace // Use the passed default namespace
			if cr.Spec.Features.K8sAgent.Namespace != "" {
				// Override with CR-specified namespace if provided
				targetNamespace = cr.Spec.Features.K8sAgent.Namespace
			}

			// Set namespace selector to target the appropriate namespace
			nsSelector := make(map[string]interface{})
			nsSelector["matchNames"] = []string{targetNamespace}
			gpuTargetMap["namespaceSelector"] = nsSelector

			// Set pod selector to target the appropriate agent
			selector := make(map[string]interface{})
			selector["matchLabels"] = map[string]string{
				"name": targetAgentName,
			}
			gpuTargetMap["selector"] = selector

			// Add relabelConfigs if provided
			if len(gpuSpec.RelabelConfigs) > 0 {
				gpuTargetMap["relabelConfigs"] = convertRelabelConfigs(gpuSpec.RelabelConfigs)
			}

			// Set endpoint configuration for DCGM exporter with customizable options
			// Create one endpoint: regular metrics
			endpoints := make([]interface{}, 1)

			// First endpoint: regular metrics
			endpointMap1 := make(map[string]interface{})
			endpointMap1["port"] = "9400"
			endpointMap1["path"] = "/metrics"

			// Allow customization of scraping interval
			interval := "30s" // Default interval
			if gpuSpec.Interval != "" {
				interval = gpuSpec.Interval
			}
			endpointMap1["interval"] = interval

			endpointMap1["scheme"] = "http"

			// Add addNodeLabel at endpoint level
			endpointMap1["addNodeLabel"] = true

			// Add metricRelabelConfigs at endpoint level for GPU monitoring
			metricRelabelConfigs1 := make([]interface{}, 0, 4)

			// First relabel config: add wtp_src label
			relabelConfig1 := make(map[string]interface{})
			relabelConfig1["target_label"] = "wtp_src"
			relabelConfig1["replacement"] = "true"
			relabelConfig1["action"] = "replace"
			metricRelabelConfigs1 = append(metricRelabelConfigs1, relabelConfig1)

			// Second relabel config: keep only DCGM metrics
			relabelConfig2 := make(map[string]interface{})
			relabelConfig2["source_labels"] = []string{"__name__"}
			relabelConfig2["regex"] = "DCGM.*"
			relabelConfig2["action"] = "keep"
			metricRelabelConfigs1 = append(metricRelabelConfigs1, relabelConfig2)

			// If ClusterName is set, add it as a label
			if gpuSpec.ClusterName != "" {
				clusterRelabel := make(map[string]interface{})
				clusterRelabel["target_label"] = "cluster"
				clusterRelabel["replacement"] = gpuSpec.ClusterName
				clusterRelabel["action"] = "replace"
				metricRelabelConfigs1 = append(metricRelabelConfigs1, clusterRelabel)
			}

			// If groupLabel is set, normalize it into whatap_kube_label_gpu_group
			if gpuSpec.GroupLabel != "" {
				groupRelabel := make(map[string]interface{})
				groupRelabel["source_labels"] = []string{sanitizePromLabelName(gpuSpec.GroupLabel)}
				groupRelabel["target_label"] = "whatap_kube_label_gpu_group"
				groupRelabel["action"] = "replace"
				metricRelabelConfigs1 = append(metricRelabelConfigs1, groupRelabel)
			}

			// Add custom metric relabel configs if provided
			if len(gpuSpec.MetricRelabelConfigs) > 0 {
				customMetricRelabels := convertRelabelConfigs(gpuSpec.MetricRelabelConfigs)
				for _, cm := range customMetricRelabels {
					metricRelabelConfigs1 = append(metricRelabelConfigs1, cm)
				}
			}

			endpointMap1["metricRelabelConfigs"] = metricRelabelConfigs1

			endpoints[0] = endpointMap1
			gpuTargetMap["endpoints"] = endpoints

			config.Features.OpenAgent.Targets = append(config.Features.OpenAgent.Targets, toOrderedYAML(gpuTargetMap))
		}
	}

	// Marshal to YAML (deterministic ordering)
	yamlBytes, err := yaml.Marshal(toOrderedYAML(config))
	if err != nil {
		return "# Error generating scrape config: " + err.Error()
	}

	return string(yamlBytes)
}

// addTLSSecretsFromEndpoints accumulates TLS Secret name/key references from the
// given endpoints into the secrets map.
func addTLSSecretsFromEndpoints(secrets map[string][]string, endpoints []monitoringv2alpha1.OpenAgentEndpoint) {
	add := func(sel *monitoringv2alpha1.SecretKeySelector) {
		if sel == nil {
			return
		}
		if _, exists := secrets[sel.Name]; !exists {
			secrets[sel.Name] = []string{}
		}
		if !contains(secrets[sel.Name], sel.Key) {
			secrets[sel.Name] = append(secrets[sel.Name], sel.Key)
		}
	}
	for _, endpoint := range endpoints {
		if endpoint.TLSConfig == nil {
			continue
		}
		add(endpoint.TLSConfig.CASecret)
		add(endpoint.TLSConfig.CertSecret)
		add(endpoint.TLSConfig.KeySecret)
	}
}

// collectTLSSecrets collects all TLS Secrets from the inline OpenAgent targets.
func collectTLSSecrets(targets []monitoringv2alpha1.OpenAgentTargetSpec) map[string][]string {
	secrets := make(map[string][]string)
	for _, target := range targets {
		addTLSSecretsFromEndpoints(secrets, target.Endpoints)
	}
	return secrets
}

// collectAllTLSSecrets collects TLS Secrets from inline OpenAgent targets as well
// as from separate WhatapPodMonitor / WhatapServiceMonitor / WhatapStaticEndpoint CRs.
// The path conversion (caSecret -> caFile) in generateScrapeConfig already covers every
// separate CR, so the corresponding Secret volumes must be mounted for those targets too;
// otherwise the cert files referenced in scrape_config never appear in the pod.
func collectAllTLSSecrets(
	targets []monitoringv2alpha1.OpenAgentTargetSpec,
	podMonitors *monitoringv2alpha1.WhatapPodMonitorList,
	serviceMonitors *monitoringv2alpha1.WhatapServiceMonitorList,
	staticEndpoints *monitoringv2alpha1.WhatapStaticEndpointList,
) map[string][]string {
	secrets := make(map[string][]string)
	for _, target := range targets {
		addTLSSecretsFromEndpoints(secrets, target.Endpoints)
	}
	if podMonitors != nil {
		for _, monitor := range podMonitors.Items {
			addTLSSecretsFromEndpoints(secrets, monitor.Spec.Endpoints)
		}
	}
	if serviceMonitors != nil {
		for _, monitor := range serviceMonitors.Items {
			addTLSSecretsFromEndpoints(secrets, monitor.Spec.Endpoints)
		}
	}
	if staticEndpoints != nil {
		for _, se := range staticEndpoints.Items {
			addTLSSecretsFromEndpoints(secrets, se.Spec.Endpoints)
		}
	}
	return secrets
}

// contains checks if a string slice contains a specific string
func contains(slice []string, item string) bool {
	for _, s := range slice {
		if s == item {
			return true
		}
	}
	return false
}

func resolveOpenAgentNonResourceURLs(configured []string) []string {
	if len(configured) == 0 {
		return []string{"*"}
	}
	return configured
}

func installOpenAgent(ctx context.Context, r *WhatapAgentReconciler, logger logr.Logger, cr *monitoringv2alpha1.WhatapAgent) error {
	// Create ServiceAccount
	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "whatap-open-agent-sa",
			Namespace: r.DefaultNamespace,
		},
	}
	op, err := controllerutil.CreateOrUpdate(ctx, r.Client, sa, func() error {
		if err := controllerutil.SetControllerReference(cr, sa, r.Scheme); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		logger.Error(err, "Failed to create/update ServiceAccount for OpenAgent")
		return err
	}
	logResult(logger, "Whatap", "OpenAgent ServiceAccount", op)

	// Non-resource URLs granted to the OpenAgent ClusterRole. Configurable via the
	// CR and defaults to all non-resource paths.
	nonResourceURLs := resolveOpenAgentNonResourceURLs(cr.Spec.Features.OpenAgent.NonResourceURLs)

	// Create ClusterRole
	cr1 := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{
			Name: "whatap-open-agent-role",
		},
	}
	op, err = controllerutil.CreateOrUpdate(ctx, r.Client, cr1, func() error {
		if err := controllerutil.SetControllerReference(cr, cr1, r.Scheme); err != nil {
			return err
		}
		cr1.Rules = []rbacv1.PolicyRule{
			{
				APIGroups: []string{"discovery.k8s.io"},
				Resources: []string{"endpointslices"},
				Verbs:     []string{"get", "list", "watch"},
			},
			{
				APIGroups: []string{"*"},
				Resources: []string{"pods", "services", "endpoints", "namespaces", "configmaps", "secrets"},
				Verbs:     []string{"get", "list", "watch"},
			},
			{
				NonResourceURLs: nonResourceURLs,
				Verbs:           []string{"*"},
			},
		}
		return nil
	})
	if err != nil {
		if errors.IsForbidden(err) {
			logger.Error(err, "Failed to create/update ClusterRole for OpenAgent: the operator's own ClusterRole must grant these nonResourceURLs before it can delegate them (RBAC escalation prevention). Widen the operator ClusterRole to cover them.",
				"nonResourceURLs", nonResourceURLs)
			return err
		}
		logger.Error(err, "Failed to create/update ClusterRole for OpenAgent")
		return err
	}
	logResult(logger, "Whatap", "OpenAgent ClusterRole", op)

	// Create ClusterRoleBinding
	crb := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name: "whatap-open-agent-role-binding",
		},
	}
	op, err = controllerutil.CreateOrUpdate(ctx, r.Client, crb, func() error {
		if err := controllerutil.SetControllerReference(cr, crb, r.Scheme); err != nil {
			return err
		}
		crb.Subjects = []rbacv1.Subject{
			{
				Kind:      "ServiceAccount",
				Name:      "whatap-open-agent-sa",
				Namespace: r.DefaultNamespace,
			},
		}
		crb.RoleRef = rbacv1.RoleRef{
			Kind:     "ClusterRole",
			Name:     "whatap-open-agent-role",
			APIGroup: "rbac.authorization.k8s.io",
			// API Group should be rbac.authorization.k8s.io
		}
		return nil
	})
	if err != nil {
		logger.Error(err, "Failed to create/update ClusterRoleBinding for OpenAgent")
		return err
	}
	logResult(logger, "Whatap", "OpenAgent ClusterRoleBinding", op)

	// Fetch WhatapPodMonitors
	podMonitors := &monitoringv2alpha1.WhatapPodMonitorList{}
	if err := r.Client.List(ctx, podMonitors); err != nil {
		logger.Error(err, "Failed to list WhatapPodMonitors")
		return err
	}

	// Fetch WhatapServiceMonitors
	serviceMonitors := &monitoringv2alpha1.WhatapServiceMonitorList{}
	if err := r.Client.List(ctx, serviceMonitors); err != nil {
		logger.Error(err, "Failed to list WhatapServiceMonitors")
		return err
	}

	// Fetch WhatapStaticEndpoints
	staticEndpoints := &monitoringv2alpha1.WhatapStaticEndpointList{}
	if err := r.Client.List(ctx, staticEndpoints); err != nil {
		logger.Error(err, "Failed to list WhatapStaticEndpoints")
		return err
	}

	// Create ConfigMap
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "whatap-open-agent-config",
			Namespace: r.DefaultNamespace,
		},
	}
	op, err = controllerutil.CreateOrUpdate(ctx, r.Client, cm, func() error {
		if err := controllerutil.SetControllerReference(cr, cm, r.Scheme); err != nil {
			return err
		}
		// Generate scrape_config.yaml content from CR
		scrapeConfig := generateScrapeConfig(cr, r.DefaultNamespace, podMonitors, serviceMonitors, staticEndpoints)
		cm.Data = map[string]string{
			"scrape_config.yaml": scrapeConfig,
		}
		return nil
	})
	if err != nil {
		logger.Error(err, "Failed to create/update ConfigMap for OpenAgent")
		return err
	}
	logResult(logger, "Whatap", "OpenAgent ConfigMap", op)

	// Create or update the Deployment with retry logic
	// This helps handle concurrent modification errors
	maxRetries := 3
	retryCount := 0
	var deployOp controllerutil.OperationResult

	for retryCount < maxRetries {
		// Get a fresh deployment object for each retry
		deploy := &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "whatap-open-agent",
				Namespace: r.DefaultNamespace,
			},
		}

		// Get the OpenAgent spec for easier access
		openAgentSpec := cr.Spec.Features.OpenAgent

		deployOp, err = controllerutil.CreateOrUpdate(ctx, r.Client, deploy, func() error {
			// Set up base labels
			if deploy.Labels == nil {
				deploy.Labels = map[string]string{}
			}
			deploy.Labels["app"] = "whatap-open-agent"

			// Apply custom labels if provided
			if openAgentSpec.Labels != nil {
				for k, v := range openAgentSpec.Labels {
					deploy.Labels[k] = v
				}
			}

			// Apply custom annotations if provided
			if openAgentSpec.Annotations != nil {
				if deploy.Annotations == nil {
					deploy.Annotations = make(map[string]string)
				}
				for k, v := range openAgentSpec.Annotations {
					deploy.Annotations[k] = v
				}
			}

			if err := controllerutil.SetControllerReference(cr, deploy, r.Scheme); err != nil {
				return err
			}

			// Create base labels for pod template
			podLabels := map[string]string{"app": "whatap-open-agent"}
			if openAgentSpec.PodLabels != nil {
				for k, v := range openAgentSpec.PodLabels {
					podLabels[k] = v
				}
			}

			// Create pod annotations if provided
			var podAnnotations map[string]string
			if openAgentSpec.PodAnnotations != nil {
				podAnnotations = make(map[string]string)
				for k, v := range openAgentSpec.PodAnnotations {
					podAnnotations[k] = v
				}
			}

			// Prepare volumes and volume mounts
			volumes := []corev1.Volume{
				{
					Name: "logs-volume",
					VolumeSource: corev1.VolumeSource{
						EmptyDir: &corev1.EmptyDirVolumeSource{},
					},
				},
				{
					Name: "config-volume",
					VolumeSource: corev1.VolumeSource{
						ConfigMap: &corev1.ConfigMapVolumeSource{
							LocalObjectReference: corev1.LocalObjectReference{
								Name: "whatap-open-agent-config",
							},
						},
					},
				},
			}

			volumeMounts := []corev1.VolumeMount{
				{
					Name:      "logs-volume",
					MountPath: "/app/logs",
				},
				{
					Name:      "config-volume",
					MountPath: "/app/scrape_config.yaml",
					SubPath:   "scrape_config.yaml",
				},
			}

			// Add TLS Secret volumes and volume mounts.
			// Include TLS secrets from separate WhatapPodMonitor/WhatapServiceMonitor/
			// WhatapStaticEndpoint CRs, not just inline targets, so their cert files are
			// actually mounted.
			tlsSecrets := collectAllTLSSecrets(cr.Spec.Features.OpenAgent.Targets, podMonitors, serviceMonitors, staticEndpoints)
			for secretName, secretKeys := range tlsSecrets {
				volumeName := fmt.Sprintf("tls-secret-%s", secretName)

				// Add Secret volume
				volumes = append(volumes, corev1.Volume{
					Name: volumeName,
					VolumeSource: corev1.VolumeSource{
						Secret: &corev1.SecretVolumeSource{
							SecretName: secretName,
							// Optional so a missing/misplaced Secret does not block the
							// whole openagent pod from starting (degrade that one target
							// instead of taking the entire agent down).
							Optional: boolPtr(true),
							Items: func() []corev1.KeyToPath {
								var items []corev1.KeyToPath
								for _, key := range secretKeys {
									items = append(items, corev1.KeyToPath{
										Key:  key,
										Path: key,
									})
								}
								return items
							}(),
						},
					},
				})

				// Add volume mount
				volumeMounts = append(volumeMounts, corev1.VolumeMount{
					Name:      volumeName,
					MountPath: fmt.Sprintf("/etc/ssl/certs/%s", secretName),
					ReadOnly:  true,
				})
			}

			newSpec := appsv1.DeploymentSpec{
				Replicas: int32Ptr(1),
				Selector: &metav1.LabelSelector{
					MatchLabels: map[string]string{
						"app": "whatap-open-agent",
					},
				},
				Strategy: appsv1.DeploymentStrategy{
					Type: appsv1.RollingUpdateDeploymentStrategyType,
					RollingUpdate: &appsv1.RollingUpdateDeployment{
						MaxUnavailable: &intstr.IntOrString{Type: intstr.String, StrVal: "25%"},
						MaxSurge:       &intstr.IntOrString{Type: intstr.String, StrVal: "25%"},
					},
				},
				RevisionHistoryLimit:    int32Ptr(10),
				ProgressDeadlineSeconds: int32Ptr(600),
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{
						Labels:      podLabels,
						Annotations: podAnnotations,
					},
					Spec: corev1.PodSpec{
						RestartPolicy:                 corev1.RestartPolicyAlways,
						TerminationGracePeriodSeconds: int64Ptr(30),
						DNSPolicy:                     corev1.DNSClusterFirst,
						SchedulerName:                 "default-scheduler",
						ServiceAccountName:            "whatap-open-agent-sa",
						// Apply tolerations from CR if specified
						Tolerations: openAgentSpec.Tolerations,
						// Scheduling and image settings from CR if specified
						Affinity:          openAgentSpec.Affinity,
						NodeSelector:      openAgentSpec.NodeSelector,
						PriorityClassName: openAgentSpec.PriorityClassName,
						ImagePullSecrets:  openAgentSpec.ImagePullSecrets,
						// Optional direct node pinning (use with caution)
						NodeName: openAgentSpec.NodeName,
						// Pod security context (fallback to safe defaults if not set)
						SecurityContext: func() *corev1.PodSecurityContext {
							if openAgentSpec.PodSecurityContext != nil {
								return openAgentSpec.PodSecurityContext
							}
							return &corev1.PodSecurityContext{
								RunAsNonRoot:   boolPtr(true),
								RunAsUser:      int64Ptr(1001),
								SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
							}
						}(),
						Containers: []corev1.Container{
							{
								Name:    "whatap-open-agent",
								Image:   getOpenAgentImage(openAgentSpec),
								Command: getOpenAgentCommand(openAgentSpec),
								Args:    getOpenAgentArgs(openAgentSpec),
								Env: append([]corev1.EnvVar{
									getWhatapLicenseEnvVar(cr),
									getWhatapHostEnvVar(cr),
									getWhatapPortEnvVar(cr),
								}, openAgentSpec.Envs...),
								VolumeMounts: volumeMounts,
							},
						},
						Volumes: volumes,
					},
				},
			}

			// Preserve sidecars and reconcile resources
			if !deploy.CreationTimestamp.IsZero() {
				// Preserve existing labels on PodTemplate
				if newSpec.Template.Labels == nil {
					newSpec.Template.Labels = make(map[string]string)
				}
				for k, v := range deploy.Spec.Template.Labels {
					if _, exists := newSpec.Template.Labels[k]; !exists {
						newSpec.Template.Labels[k] = v
					}
				}

				// Merge PodSpec defaults
				mergePodSpec(&newSpec.Template.Spec, &deploy.Spec.Template.Spec)

				var finalContainers []corev1.Container
				newContainersMap := make(map[string]corev1.Container)
				for _, c := range newSpec.Template.Spec.Containers {
					applyContainerDefaults(&c)
					newContainersMap[c.Name] = c
				}

				for _, existingC := range deploy.Spec.Template.Spec.Containers {
					if newC, ok := newContainersMap[existingC.Name]; ok {
						// For OpenAgent, since CRD has no Resources field, we ALWAYS preserve existing resources
						newC.Resources = existingC.Resources

						finalContainers = append(finalContainers, newC)
						delete(newContainersMap, existingC.Name)
					} else {
						finalContainers = append(finalContainers, existingC)
					}
				}
				for _, c := range newContainersMap {
					finalContainers = append(finalContainers, c)
				}
				newSpec.Template.Spec.Containers = finalContainers

				// Preserve InitContainers
				if len(deploy.Spec.Template.Spec.InitContainers) > 0 {
					newSpec.Template.Spec.InitContainers = deploy.Spec.Template.Spec.InitContainers
				}
			} else {
				for i := range newSpec.Template.Spec.Containers {
					applyContainerDefaults(&newSpec.Template.Spec.Containers[i])
				}
			}

			deploy.Spec = newSpec
			return nil
		})

		if err == nil {
			// Success, break out of the retry loop
			logResult(logger, "Whatap", "OpenAgent Deployment", deployOp)
			break
		}

		// Check if we should retry
		if retryCount < maxRetries-1 {
			retryCount++
			logger.Info("Retrying deployment update due to conflict", "attempt", retryCount, "maxRetries", maxRetries)
			// Simple exponential backoff
			time.Sleep(time.Duration(retryCount*100) * time.Millisecond)
		} else {
			// Max retries reached, return the error
			logger.Error(err, "Failed to create/update Deployment for OpenAgent after retries")
			return err
		}
	}

	return nil
}

// Helper functions to get environment variables for Whatap credentials
// These functions check if the values are provided in the CR spec, and if not,
// they use the values from the whatap-credentials secret

func getWhatapLicenseEnvVar(cr *monitoringv2alpha1.WhatapAgent) corev1.EnvVar {
	if cr.Spec.License != "" {
		return corev1.EnvVar{Name: "WHATAP_LICENSE", Value: cr.Spec.License}
	}
	return corev1.EnvVar{
		Name: "WHATAP_LICENSE",
		ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: "whatap-credentials",
				},
				Key: "WHATAP_LICENSE",
			},
		},
	}
}

func getWhatapHostEnvVar(cr *monitoringv2alpha1.WhatapAgent) corev1.EnvVar {
	if cr.Spec.Host != "" {
		return corev1.EnvVar{Name: "WHATAP_HOST", Value: cr.Spec.Host}
	}
	return corev1.EnvVar{
		Name: "WHATAP_HOST",
		ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: "whatap-credentials",
				},
				Key: "WHATAP_HOST",
			},
		},
	}
}

func getWhatapPortEnvVar(cr *monitoringv2alpha1.WhatapAgent) corev1.EnvVar {
	if cr.Spec.Port != "" {
		return corev1.EnvVar{Name: "WHATAP_PORT", Value: cr.Spec.Port}
	}
	return corev1.EnvVar{
		Name: "WHATAP_PORT",
		ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{
					Name: "whatap-credentials",
				},
				Key: "WHATAP_PORT",
			},
		},
	}
}

// getOpenAgentCommand returns the command for the OpenAgent container
// Returns nil to use the default command from the image
func getOpenAgentCommand(spec monitoringv2alpha1.OpenAgentSpec) []string {
	// Use default command from image
	return nil
}

// getOpenAgentArgs returns the args for the OpenAgent container
// If DisableForeground is true, adds the daemon flag to run in background mode
func getOpenAgentArgs(spec monitoringv2alpha1.OpenAgentSpec) []string {
	if spec.DisableForeground {
		return []string{"-d"}
	}
	// Use default args from image (foreground mode)
	return nil
}

// getOpenAgentImage returns the image string for the OpenAgent
// If a full custom image name is provided in the CR, it will use that
// Otherwise, if custom image name or version is provided, it will use those values
// Otherwise, it falls back to the default values
func getOpenAgentImage(spec monitoringv2alpha1.OpenAgentSpec) string {
	// Check if a full custom image name is provided
	if spec.CustomImageFullName != "" {
		return spec.CustomImageFullName
	}

	// Otherwise, use the separate name and version fields
	imageName := "public.ecr.aws/whatap/open_agent"
	imageVersion := "latest"

	if spec.ImageName != "" {
		imageName = spec.ImageName
	}

	if spec.ImageVersion != "" {
		imageVersion = spec.ImageVersion
	}

	return fmt.Sprintf("%s:%s", imageName, imageVersion)
}

// mergePodSpec merges the new PodSpec with the existing one to preserve defaults
func mergePodSpec(newSpec, oldSpec *corev1.PodSpec) {
	// Merge PodSecurityContext: fill nil fields in newSpec from oldSpec
	if oldSpec.SecurityContext != nil {
		if newSpec.SecurityContext == nil {
			newSpec.SecurityContext = oldSpec.SecurityContext.DeepCopy()
		} else {
			// Both exist. Fill nil fields in newSpec from oldSpec to preserve defaults.
			if newSpec.SecurityContext.SELinuxOptions == nil {
				newSpec.SecurityContext.SELinuxOptions = oldSpec.SecurityContext.SELinuxOptions
			}
			if newSpec.SecurityContext.WindowsOptions == nil {
				newSpec.SecurityContext.WindowsOptions = oldSpec.SecurityContext.WindowsOptions
			}
			if newSpec.SecurityContext.RunAsUser == nil {
				newSpec.SecurityContext.RunAsUser = oldSpec.SecurityContext.RunAsUser
			}
			if newSpec.SecurityContext.RunAsGroup == nil {
				newSpec.SecurityContext.RunAsGroup = oldSpec.SecurityContext.RunAsGroup
			}
			if newSpec.SecurityContext.RunAsNonRoot == nil {
				newSpec.SecurityContext.RunAsNonRoot = oldSpec.SecurityContext.RunAsNonRoot
			}
			if newSpec.SecurityContext.SupplementalGroups == nil {
				newSpec.SecurityContext.SupplementalGroups = oldSpec.SecurityContext.SupplementalGroups
			}
			if newSpec.SecurityContext.FSGroup == nil {
				newSpec.SecurityContext.FSGroup = oldSpec.SecurityContext.FSGroup
			}
			if newSpec.SecurityContext.Sysctls == nil {
				newSpec.SecurityContext.Sysctls = oldSpec.SecurityContext.Sysctls
			}
			if newSpec.SecurityContext.FSGroupChangePolicy == nil {
				newSpec.SecurityContext.FSGroupChangePolicy = oldSpec.SecurityContext.FSGroupChangePolicy
			}
			if newSpec.SecurityContext.SeccompProfile == nil {
				newSpec.SecurityContext.SeccompProfile = oldSpec.SecurityContext.SeccompProfile
			}
		}
	}
}

func negateNodeSelectorTerm(term corev1.NodeSelectorTerm) []corev1.NodeSelectorTerm {
	var terms []corev1.NodeSelectorTerm
	for _, req := range term.MatchExpressions {
		var op corev1.NodeSelectorOperator
		switch req.Operator {
		case corev1.NodeSelectorOpIn:
			op = corev1.NodeSelectorOpNotIn
		case corev1.NodeSelectorOpNotIn:
			op = corev1.NodeSelectorOpIn
		case corev1.NodeSelectorOpExists:
			op = corev1.NodeSelectorOpDoesNotExist
		case corev1.NodeSelectorOpDoesNotExist:
			op = corev1.NodeSelectorOpExists
		default:
			continue
		}
		terms = append(terms, corev1.NodeSelectorTerm{
			MatchExpressions: []corev1.NodeSelectorRequirement{
				{Key: req.Key, Operator: op, Values: req.Values},
			},
		})
	}
	return terms
}

func reconcileNodeAgentDaemonSet(ctx context.Context, r *WhatapAgentReconciler, logger logr.Logger, cr *monitoringv2alpha1.WhatapAgent, name string, img string, resources *corev1.ResourceRequirements, includeDcgm bool, nodeSelector map[string]string, affinityTerms []corev1.NodeSelectorTerm) error {
	nodeSpec := cr.Spec.Features.K8sAgent.NodeAgent

	// Create daemonset with base metadata
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: r.DefaultNamespace,
		},
	}

	_, err := controllerutil.CreateOrUpdate(ctx, r.Client, ds, func() error {
		// Apply custom labels if provided
		if nodeSpec.Labels != nil {
			if ds.Labels == nil {
				ds.Labels = make(map[string]string)
			}
			for k, v := range nodeSpec.Labels {
				ds.Labels[k] = v
			}
		}

		// Apply custom annotations if provided
		if nodeSpec.Annotations != nil {
			if ds.Annotations == nil {
				ds.Annotations = make(map[string]string)
			}
			for k, v := range nodeSpec.Annotations {
				ds.Annotations[k] = v
			}
		}

		// Set controller reference
		if err := controllerutil.SetControllerReference(cr, ds, r.Scheme); err != nil {
			return err
		}

		newSpec := getNodeAgentDaemonSetSpec(img, resources, cr, name, includeDcgm)

		// Apply NodeSelector override
		if nodeSelector != nil {
			newSpec.Template.Spec.NodeSelector = nodeSelector
		}

		// Apply Affinity override (Anti-affinity)
		if len(affinityTerms) > 0 {
			if newSpec.Template.Spec.Affinity == nil {
				newSpec.Template.Spec.Affinity = &corev1.Affinity{}
			}
			if newSpec.Template.Spec.Affinity.NodeAffinity == nil {
				newSpec.Template.Spec.Affinity.NodeAffinity = &corev1.NodeAffinity{}
			}
			if newSpec.Template.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution == nil {
				newSpec.Template.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution = &corev1.NodeSelector{
					NodeSelectorTerms: []corev1.NodeSelectorTerm{},
				}
			}

			// Append terms or Merge with existing
			existingTerms := newSpec.Template.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
			if len(existingTerms) == 0 {
				newSpec.Template.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms = append(newSpec.Template.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms, affinityTerms...)
			} else {
				// We need to merge affinityTerms into EACH existing term.
				// (UserTerm1 OR UserTerm2) AND (NotGpuTerm1 OR NotGpuTerm2)
				// = (UserTerm1 AND NotGpuTerm1) OR (UserTerm1 AND NotGpuTerm2) OR ...
				newTerms := []corev1.NodeSelectorTerm{}
				for _, et := range existingTerms {
					for _, at := range affinityTerms {
						nt := et.DeepCopy()
						nt.MatchExpressions = append(nt.MatchExpressions, at.MatchExpressions...)
						newTerms = append(newTerms, *nt)
					}
				}
				newSpec.Template.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms = newTerms
			}
		}

		if includeDcgm {
			addDcgmExporterToNodeAgent(&newSpec.Template.Spec, cr)
		}

		// Preserve sidecars and reconcile resources
		if !ds.CreationTimestamp.IsZero() {
			// Older servers prune MaxSurge and newer ones default it to 0;
			// keep the stored default unless the user set it explicitly.
			if newRolling := newSpec.UpdateStrategy.RollingUpdate; newRolling != nil && newRolling.MaxSurge == nil {
				if rolling := ds.Spec.UpdateStrategy.RollingUpdate; rolling != nil && rolling.MaxSurge != nil {
					zero := intstr.FromInt32(0)
					newRolling.MaxSurge = &zero
				}
			}

			// Preserve existing labels on PodTemplate
			if newSpec.Template.Labels == nil {
				newSpec.Template.Labels = make(map[string]string)
			}
			for k, v := range ds.Spec.Template.Labels {
				if _, exists := newSpec.Template.Labels[k]; !exists {
					newSpec.Template.Labels[k] = v
				}
			}

			// Merge PodSpec defaults
			mergePodSpec(&newSpec.Template.Spec, &ds.Spec.Template.Spec)

			userSetResources := !isResourceEmpty(nodeSpec.Resources)
			var finalContainers []corev1.Container
			newContainersMap := make(map[string]corev1.Container)
			for _, c := range newSpec.Template.Spec.Containers {
				applyContainerDefaults(&c)
				newContainersMap[c.Name] = c
			}

			// Operator-managed container names: these should be removed when not in newSpec
			// (as opposed to user-added sidecars which should always be preserved)
			operatorManagedContainers := map[string]struct{}{
				"dcgm-exporter":     {},
				"dcgm-hostengine":   {},
				"whatap-node-agent": {},
			}

			// Iterate over existing containers to preserve order and sidecars
			for _, existingC := range ds.Spec.Template.Spec.Containers {
				if newC, ok := newContainersMap[existingC.Name]; ok {
					// Special handling for node-agent resources
					if newC.Name == "whatap-node-agent" {
						if !userSetResources {
							newC.Resources = existingC.Resources
						}
					}
					finalContainers = append(finalContainers, newC)
					delete(newContainersMap, existingC.Name)
				} else if _, managed := operatorManagedContainers[existingC.Name]; managed {
					// Operator-managed container no longer in newSpec → remove it
					logger.Info("Removing operator-managed container no longer in desired spec", "container", existingC.Name)
				} else {
					// Preserve user-added sidecars
					finalContainers = append(finalContainers, existingC)
				}
			}

			// Append new containers
			for _, c := range newContainersMap {
				finalContainers = append(finalContainers, c)
			}
			newSpec.Template.Spec.Containers = finalContainers

			// Preserve InitContainers
			if len(ds.Spec.Template.Spec.InitContainers) > 0 {
				newSpec.Template.Spec.InitContainers = ds.Spec.Template.Spec.InitContainers
			}
		} else {
			for i := range newSpec.Template.Spec.Containers {
				applyContainerDefaults(&newSpec.Template.Spec.Containers[i])
			}
		}

		ds.Spec = newSpec
		return nil
	})

	return err
}
