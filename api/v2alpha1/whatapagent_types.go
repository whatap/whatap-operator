/*
Copyright 2025 whatapK8s.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package v2alpha1

import (
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// EDIT THIS FILE!  THIS IS SCAFFOLDING FOR YOU TO OWN!
// NOTE: json tags are required.  Any new fields you add must have json tags for the fields to be serialized.

// WhatapAgentSpec defines the desired state of WhatapAgent
type WhatapAgentSpec struct {
	// License key for Whatap monitoring
	// +optional
	License string `json:"license,omitempty"`
	// Host address for Whatap server
	// +optional
	Host string `json:"host,omitempty"`
	// Port for Whatap server
	// +optional
	Port     string       `json:"port,omitempty"`
	Features FeaturesSpec `json:"features"`
}

type FeaturesSpec struct {
	Apm          ApmSpec          `json:"apm,omitempty"`
	OpenAgent    OpenAgentSpec    `json:"openAgent,omitempty"`
	K8sAgent     K8sAgentSpec     `json:"k8sAgent,omitempty"`
	NetworkAgent NetworkAgentSpec `json:"networkAgent,omitempty"`
	// KubeVirt installs the server agent during a selected new VM's first boot.
	// It does not modify existing VMs or their running instances.
	// +optional
	KubeVirt KubeVirtSpec `json:"kubeVirt,omitempty"`
}

// NetworkAgentSpec configures the standalone privileged eBPF collector.
// Privileged admission (including OpenShift SCC approval) must be granted externally.
type NetworkAgentSpec struct {
	// +kubebuilder:default=false
	Enabled bool `json:"enabled,omitempty"`
	// Image is an explicit image reference; there is no implicit latest image.
	// +optional
	Image string `json:"image,omitempty"`
	// Stdout controls telemetry JSONL separately from operational logs.
	// Omit to use the image default; explicit settings require a logging-capable image.
	// +kubebuilder:validation:Enum=auto;jsonl;none
	// +optional
	Stdout string `json:"stdout,omitempty"`
	// LogLevel controls periodic operational summaries, never telemetry stdout.
	// Fatal errors and final delivery summaries remain visible at every level.
	// +kubebuilder:validation:Enum=debug;info;warn;error
	// +optional
	LogLevel string `json:"logLevel,omitempty"`
	// LogInterval is a nonnegative Go duration (for example 1m or 0s).
	// Zero disables periodic summaries, not the final summary or fatal errors.
	// +optional
	LogInterval string `json:"logInterval,omitempty"`
	// Env adds ordered container variables. Operator-managed identity, credentials
	// and Go runtime variable names are reserved. Explicit logging fields override env.
	// WHATAP_TOPOLOGY_SUMMARY defaults to "true"; an Env entry with that name
	// (including "false") replaces the default. A value set only through EnvFrom
	// does not, because explicit Env takes precedence over EnvFrom.
	// +optional
	Env []corev1.EnvVar `json:"env,omitempty"`
	// EnvFrom adds ordered ConfigMap/Secret sources in the agent namespace.
	// Explicit Env (including operator-managed variables) takes precedence.
	// +optional
	EnvFrom []corev1.EnvFromSource `json:"envFrom,omitempty"`
	// +kubebuilder:default="whatap-credentials"
	// +optional
	CredentialsSecretName string `json:"credentialsSecretName,omitempty"`
	// ServiceAccountName reuses an externally managed account without SA/RBAC writes.
	// +optional
	ServiceAccountName string `json:"serviceAccountName,omitempty"`
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// +optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`
}

// OpenAgentSpec defines the openAgent enablement and configuration
type OpenAgentSpec struct {
	// +kubebuilder:default=false
	Enabled bool `json:"enabled"`
	// Targets defines the list of targets to scrape metrics from
	// +optional
	Targets []OpenAgentTargetSpec `json:"targets,omitempty"`
	// NonResourceURLs defines the non-resource URLs granted to the OpenAgent
	// ClusterRole (whatap-open-agent-role). Defaults to ["*"] when omitted.
	//
	// This is an RBAC grant, not a scrape configuration: it only authorises requests
	// to the kube-apiserver's own non-resource paths (e.g. "/metrics", "/metrics/slis",
	// "/healthz", "/version"). What actually gets scraped is decided by `targets`
	// and `endpoints[].path`.
	//
	// Scraping pods and services directly (PodMonitor / ServiceMonitor / StaticEndpoints)
	// does not involve Kubernetes RBAC at all, so widening this field is only needed
	// when the kube-apiserver itself is the scrape target.
	//
	// NOTE: Kubernetes RBAC escalation prevention requires the operator's own
	// ClusterRole to hold a superset of these URLs. The default operator RBAC grants
	// ["*"]; externally managed RBAC must provide an equivalent superset.
	// +optional
	NonResourceURLs []string `json:"nonResourceURLs,omitempty"`
	// ImageName defines the name of the OpenAgent image to use
	// +optional
	ImageName string `json:"imageName,omitempty"`
	// ImageVersion defines the version of the OpenAgent image to use
	// +optional
	ImageVersion string `json:"imageVersion,omitempty"`
	// CustomImageFullName allows specifying a full custom image name (including repository and tag)
	// If provided, this takes precedence over ImageName and ImageVersion
	// +optional
	CustomImageFullName string `json:"customImageFullName,omitempty"`
	// Labels to be added to the OpenAgent deployment
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
	// Annotations to be added to the OpenAgent deployment
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`
	// PodLabels to be added to the OpenAgent pod template
	// +optional
	PodLabels map[string]string `json:"podLabels,omitempty"`
	// PodAnnotations to be added to the OpenAgent pod template
	// +optional
	PodAnnotations map[string]string `json:"podAnnotations,omitempty"`
	// ImagePullSecrets to use for the OpenAgent pod
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`
	// PriorityClassName for the OpenAgent pod
	// +optional
	PriorityClassName string `json:"priorityClassName,omitempty"`
	// Node selector for scheduling the OpenAgent pod
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// Affinity settings for the OpenAgent pod
	// +optional
	Affinity *corev1.Affinity `json:"affinity,omitempty"`
	// Tolerations to be added to the OpenAgent pod
	// +optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`
	// NodeName pins the OpenAgent pod to a specific node (use with caution)
	// +optional
	NodeName string `json:"nodeName,omitempty"`
	// PodSecurityContext allows overriding the default Pod-level security context
	// +optional
	PodSecurityContext *corev1.PodSecurityContext `json:"podSecurityContext,omitempty"`
	// Environment variables to be added to the OpenAgent container
	// +optional
	Envs []corev1.EnvVar `json:"envs,omitempty"`
	// DisableForeground disables foreground mode for the OpenAgent
	// When set to true, the agent will run in background mode
	// +kubebuilder:default=false
	// +optional
	DisableForeground bool `json:"disableForeground,omitempty"`
}

// OpenAgentTargetSpec defines a target for the OpenAgent to scrape metrics from
type OpenAgentTargetSpec struct {
	// TargetName is the name of the target
	TargetName string `json:"targetName"`
	// Type is the type of the target (ServiceMonitor, PodMonitor, or StaticEndpoints)
	// +kubebuilder:validation:Enum=ServiceMonitor;PodMonitor;StaticEndpoints
	Type string `json:"type"`
	// NamespaceSelector selects the namespaces to find the targets in
	NamespaceSelector NamespaceSelector `json:"namespaceSelector,omitempty"`
	// Selector selects the targets to scrape
	Selector PodSelector `json:"selector,omitempty"`
	// RelabelConfigs defines the relabeling configurations for this target
	// +optional
	RelabelConfigs []MetricRelabelConfig `json:"relabelConfigs,omitempty"`
	// Endpoints defines the endpoints to scrape metrics from
	Endpoints []OpenAgentEndpoint `json:"endpoints,omitempty"`

	// +kubebuilder:default=true
	Enabled bool `json:"enabled"`
}

// OpenAgentEndpoint defines an endpoint for the OpenAgent to scrape metrics from
type OpenAgentEndpoint struct {
	// Port is the port to scrape metrics from (for PodMonitor/ServiceMonitor)
	// +optional
	Port string `json:"port,omitempty"`
	// Address is the address to scrape metrics from (for StaticEndpoints)
	// +optional
	Address string `json:"address,omitempty"`
	// Path is the path to scrape metrics from
	// +optional
	Path string `json:"path,omitempty"`
	// Interval is the scrape interval for this endpoint
	// +optional
	Interval string `json:"interval,omitempty"`
	// Scheme is the HTTP scheme to use for scraping (http or https)
	// +optional
	Scheme string `json:"scheme,omitempty"`
	// TLSConfig defines the TLS configuration for the endpoint
	// +optional
	TLSConfig *TLSConfig `json:"tlsConfig,omitempty"`
	// BasicAuth defines the HTTP Basic Auth configuration for the endpoint
	// +optional
	BasicAuth *BasicAuthConfig `json:"basicAuth,omitempty"`
	// Authorization defines the Authorization header (e.g. Bearer token) sent with scrape requests
	// +optional
	Authorization *AuthorizationConfig `json:"authorization,omitempty"`
	// MetricRelabelConfigs defines the metric relabeling configurations for this endpoint
	// +optional
	MetricRelabelConfigs []MetricRelabelConfig `json:"metricRelabelConfigs,omitempty"`
	// Params defines HTTP URL parameters for the endpoint (similar to Prometheus params)
	// +optional
	Params map[string][]string `json:"params,omitempty"`

	// +kubebuilder:default=false
	// +optional
	AddNodeLabel bool `json:"addNodeLabel,omitempty"`
}

// SecretKeySelector defines a reference to a secret key
type SecretKeySelector struct {
	// Name of the secret
	Name string `json:"name"`
	// Key within the secret
	Key string `json:"key"`
	// Namespace of the secret (optional, defaults to agent's namespace)
	// +optional
	Namespace string `json:"namespace,omitempty"`
}

// BasicAuthConfig represents HTTP Basic Auth configuration
type BasicAuthConfig struct {
	// Username configuration via Kubernetes Secret
	// +optional
	Username *SecretKeySelector `json:"username,omitempty"`
	// Password configuration via Kubernetes Secret
	// +optional
	Password *SecretKeySelector `json:"password,omitempty"`
}

// AuthorizationConfig configures the Authorization header sent with scrape
// requests, e.g. a Bearer token required by the target exporter. The credential
// sources are mutually exclusive; the agent uses the first non-empty of
// Credentials, CredentialsEnv, CredentialsFile, CredentialsSecret.
type AuthorizationConfig struct {
	// Type is the Authorization scheme (default "Bearer")
	// +optional
	Type string `json:"type,omitempty"`
	// Credentials is the inline credential value. Prefer CredentialsEnv,
	// CredentialsFile or CredentialsSecret to keep secrets out of the CR.
	// +optional
	Credentials string `json:"credentials,omitempty"`
	// CredentialsEnv reads the credential from the named environment variable
	// present in the OpenAgent container (e.g. "OPENAGENT_SCRAPE_TOKEN")
	// +optional
	CredentialsEnv string `json:"credentialsEnv,omitempty"`
	// CredentialsFile reads the credential from a file path inside the container
	// +optional
	CredentialsFile string `json:"credentialsFile,omitempty"`
	// CredentialsSecret reads the credential from a Kubernetes Secret
	// +optional
	CredentialsSecret *SecretKeySelector `json:"credentialsSecret,omitempty"`
}

// TLSConfig defines the TLS configuration for an endpoint
type TLSConfig struct {
	// InsecureSkipVerify disables target certificate validation
	// +optional
	InsecureSkipVerify bool `json:"insecureSkipVerify,omitempty"`

	// CA certificate configuration via Kubernetes Secret
	// +optional
	CASecret *SecretKeySelector `json:"caSecret,omitempty"`

	// Client certificate configuration via Kubernetes Secret
	// +optional
	CertSecret *SecretKeySelector `json:"certSecret,omitempty"`

	// Client private key configuration via Kubernetes Secret
	// +optional
	KeySecret *SecretKeySelector `json:"keySecret,omitempty"`

	// CA certificate file path (alternative to CASecret)
	// +optional
	CAFile string `json:"caFile,omitempty"`

	// Client certificate file path (alternative to CertSecret)
	// +optional
	CertFile string `json:"certFile,omitempty"`

	// Client private key file path (alternative to KeySecret)
	// +optional
	KeyFile string `json:"keyFile,omitempty"`

	// ServerName extension to indicate the name of the server
	// +optional
	ServerName string `json:"serverName,omitempty"`
}

// MetricRelabelConfig defines a metric relabeling configuration
type MetricRelabelConfig struct {
	// SourceLabels is the list of source labels to use in the relabeling
	// +optional
	SourceLabels []string `json:"source_labels,omitempty"`
	// SourceLabelsCamel is the Prometheus Operator style key (sourceLabels).
	// Accepted as a fallback when source_labels is not set.
	// +optional
	SourceLabelsCamel []string `json:"sourceLabels,omitempty"`
	// Separator is the string between concatenated source labels (default: ";")
	// +optional
	Separator string `json:"separator,omitempty"`
	// Regex is the regular expression to match against the source labels
	// +optional
	Regex string `json:"regex,omitempty"`
	// Modulus is the modulus for hashmod action
	// +optional
	Modulus uint64 `json:"modulus,omitempty"`
	// TargetLabel is the label to set in the relabeling
	// +optional
	TargetLabel string `json:"target_label,omitempty"`
	// TargetLabelCamel is the Prometheus Operator style key (targetLabel).
	// Accepted as a fallback when target_label is not set.
	// +optional
	TargetLabelCamel string `json:"targetLabel,omitempty"`
	// Replacement is the replacement value for the target label
	// +optional
	Replacement string `json:"replacement,omitempty"`
	// Action is the relabeling action to perform
	// +optional
	Action string `json:"action,omitempty"`
}

// EffectiveSourceLabels returns source_labels, falling back to the
// Prometheus Operator style sourceLabels key when source_labels is not set.
func (rc *MetricRelabelConfig) EffectiveSourceLabels() []string {
	if len(rc.SourceLabels) > 0 {
		return rc.SourceLabels
	}
	return rc.SourceLabelsCamel
}

// EffectiveTargetLabel returns target_label, falling back to the
// Prometheus Operator style targetLabel key when target_label is not set.
func (rc *MetricRelabelConfig) EffectiveTargetLabel() string {
	if rc.TargetLabel != "" {
		return rc.TargetLabel
	}
	return rc.TargetLabelCamel
}

type K8sAgentSpec struct {
	Namespace string `json:"namespace,omitempty"`
	// AgentImageName defines the name of the agent image to use
	// +optional
	AgentImageName string `json:"agentImageName,omitempty"`
	// AgentImageVersion defines the version of the agent image to use
	// +optional
	AgentImageVersion string `json:"agentImageVersion,omitempty"`
	// CustomImageFullName allows specifying a full custom image name (including repository and tag)
	// If provided, this takes precedence over AgentImageName and AgentImageVersion
	// +optional
	CustomImageFullName string `json:"customImageFullName,omitempty"`
	// CustomAgentImageFullName is DEPRECATED. Kept for backward compatibility; will be overridden by CustomImageFullName if both are set.
	// +optional
	CustomAgentImageFullName string `json:"customAgentImageFullName,omitempty"`
	// ImagePullSecrets defines global image pull secrets for K8s agent pods (can be overridden per component)
	// +optional
	ImagePullSecrets    []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`
	MasterAgent         MasterAgentComponentSpec      `json:"masterAgent"`
	NodeAgent           NodeAgentComponentSpec        `json:"nodeAgent"`
	GpuMonitoring       GpuMonitoringSpec             `json:"gpuMonitoring"`
	ApiserverMonitoring AgentComponentSpec            `json:"apiserverMonitoring,omitempty"`
	EtcdMonitoring      AgentComponentSpec            `json:"etcdMonitoring,omitempty"`
	SchedulerMonitoring AgentComponentSpec            `json:"schedulerMonitoring,omitempty"`
	// NamespaceFilter selects the namespaces the master and node agents collect, by name.
	// "*" is a wildcard. A namespace that matches both include and exclude is excluded.
	// If not set, all namespaces are collected.
	// The minimum agent version that supports this setting is not decided yet.
	// +optional
	NamespaceFilter *NamespaceFilterSpec `json:"namespaceFilter,omitempty"`
}

// NamespaceFilterSpec is passed to the master and node agents as WHATAP_NAMESPACE_INCLUDE and
// WHATAP_NAMESPACE_EXCLUDE. Unlike NamespaceSelector, the operator does not resolve it itself.
type NamespaceFilterSpec struct {
	// Include lists the namespaces to collect. If empty, all namespaces are collected.
	// Example: ["prod-*", "payment"]
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9*-]+$`
	// +optional
	Include []string `json:"include,omitempty"`
	// Exclude lists the namespaces not to collect. It takes precedence over include.
	// Example: ["kube-*"]
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9*-]+$`
	// +optional
	Exclude []string `json:"exclude,omitempty"`
}

type MasterAgentComponentSpec struct {
	// +kubebuilder:default=false
	Enabled   bool                        `json:"enabled"`
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`
	Envs      []corev1.EnvVar             `json:"envs,omitempty"`
	// Tolerations to be added to the MasterAgent pod
	// +optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`
	// Affinity settings for the MasterAgent pod
	// +optional
	Affinity *corev1.Affinity `json:"affinity,omitempty"`
	// Node selector for scheduling MasterAgent pod
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// ImagePullSecrets to use for MasterAgent pod (overrides global if set)
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`
	// PriorityClassName for the MasterAgent pod
	// +optional
	PriorityClassName string `json:"priorityClassName,omitempty"`
	// Labels to be added to the MasterAgent deployment
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
	// Annotations to be added to the MasterAgent deployment
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`
	// PodLabels to be added to the MasterAgent pod template
	// +optional
	PodLabels map[string]string `json:"podLabels,omitempty"`
	// PodAnnotations to be added to the MasterAgent pod template
	// +optional
	PodAnnotations map[string]string `json:"podAnnotations,omitempty"`
	// PodSecurityContext allows overriding the default Pod-level security context
	// If not set, the operator will apply a default (RunAsUser=0, RunAsGroup=0, FSGroup=0, SeccompProfile=RuntimeDefault)
	// +optional
	PodSecurityContext *corev1.PodSecurityContext `json:"podSecurityContext,omitempty"`
	// RuntimeClassName refers to a RuntimeClass object in the node.k8s.io group, which should be used
	// to run this pod. If no RuntimeClass resource matches the named class, the pod will not be run.
	// +optional
	RuntimeClassName string `json:"runtimeClassName,omitempty"`
	// Use the host's pid namespace.
	// +optional
	HostPID bool `json:"hostPID,omitempty"`
	// MasterAgentContainer defines configuration specific to the whatap-master-agent container
	// +optional
	MasterAgentContainer *ContainerSpec `json:"masterAgentContainer,omitempty"`
}
type NodeAgentComponentSpec struct {
	// +kubebuilder:default=false
	Enabled   bool                        `json:"enabled"`
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`
	Envs      []corev1.EnvVar             `json:"envs,omitempty"`
	// Tolerations to be added to the NodeAgent pod
	// +optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`
	// Affinity settings for the NodeAgent pod
	// +optional
	Affinity *corev1.Affinity `json:"affinity,omitempty"`
	// Node selector for scheduling NodeAgent pod
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// ImagePullSecrets to use for NodeAgent pod (overrides global if set)
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`
	// PriorityClassName for the NodeAgent pod
	// +optional
	PriorityClassName string `json:"priorityClassName,omitempty"`
	// Labels to be added to the NodeAgent daemonset
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
	// Annotations to be added to the NodeAgent daemonset
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`
	// PodLabels to be added to the NodeAgent pod template
	// +optional
	PodLabels map[string]string `json:"podLabels,omitempty"`
	// PodAnnotations to be added to the NodeAgent pod template
	// +optional
	PodAnnotations map[string]string `json:"podAnnotations,omitempty"`
	// PodSecurityContext allows overriding the default Pod-level security context
	// If not set, the operator will apply a default (RunAsUser=0, RunAsGroup=0, FSGroup=0, SeccompProfile=RuntimeDefault)
	// +optional
	PodSecurityContext *corev1.PodSecurityContext `json:"podSecurityContext,omitempty"`
	// NodeAgentContainer defines configuration specific to the whatap-node-agent container
	// +optional
	NodeAgentContainer *ContainerSpec `json:"nodeAgentContainer,omitempty"`
	// NodeHelperContainer defines configuration specific to the whatap-node-helper container
	// +optional
	NodeHelperContainer *ContainerSpec `json:"nodeHelperContainer,omitempty"`
	// Runtime specifies the container runtime (containerd, docker, crio)
	// +kubebuilder:default="containerd"
	// +kubebuilder:validation:Enum=containerd;docker;crio
	// +optional
	Runtime string `json:"runtime,omitempty"`
	// RuntimeSocketPath allows overriding the hostPath to the container runtime domain socket
	// This is used for the selected Runtime only
	// e.g. for containerd: /var/run/containerd/containerd.sock
	// +optional
	RuntimeSocketPath string `json:"runtimeSocketPath,omitempty"`
	// HostNetwork enables host networking for the Node Agent pod
	// +kubebuilder:default=true
	// +optional
	HostNetwork *bool `json:"hostNetwork,omitempty"`
	// RuntimeClassName refers to a RuntimeClass object in the node.k8s.io group, which should be used
	// to run this pod. If no RuntimeClass resource matches the named class, the pod will not be run.
	// +optional
	RuntimeClassName string `json:"runtimeClassName,omitempty"`
	// Use the host's pid namespace.
	// +optional
	HostPID bool `json:"hostPID,omitempty"`
	// UpdateStrategy for the NodeAgent daemonset(s).
	// If not set, RollingUpdate with maxUnavailable=1 is used (one node at a time).
	// e.g. {type: RollingUpdate, rollingUpdate: {maxUnavailable: "10%"}} restarts up to 10% of nodes at once.
	// rollingUpdate.maxSurge is ignored: the node agent uses the host network, so a surge pod
	// would collide with the running pod and stall the rollout. A maxUnavailable of 0 falls back to 1.
	// +optional
	UpdateStrategy *appsv1.DaemonSetUpdateStrategy `json:"updateStrategy,omitempty"`
}

// ContainerSpec defines configuration for a specific container
type ContainerSpec struct {
	// Image defines the container image to use
	// This can be a full image name (including repository and tag)
	// If not provided, the default image will be used
	// +optional
	Image string `json:"image,omitempty"`
	// Resources defines the resource requirements for the container
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`
	// Envs defines environment variables for the container
	// +optional
	Envs []corev1.EnvVar `json:"envs,omitempty"`
	// SecurityContext defines the security options the container should be run with.
	// +optional
	SecurityContext *corev1.SecurityContext `json:"securityContext,omitempty"`
}

type AgentComponentSpec struct {
	// +kubebuilder:default=false
	Enabled bool `json:"enabled"`
	// CustomImageFullName allows specifying a full custom image name (including repository and tag)
	// If not provided, the default image will be used
	// +optional
	CustomImageFullName string `json:"customImageFullName,omitempty"`
}

// GpuMonitoringSpec defines GPU monitoring specific settings
type GpuMonitoringSpec struct {
	// +kubebuilder:default=false
	Enabled bool `json:"enabled"`
	// PodResourcesPath overrides the host directory containing the kubelet pod-resources socket.
	// Specify the directory, not the kubelet root or kubelet.sock file.
	// If empty, /var/lib/kubelet/pod-resources is used. The exporter container mount remains unchanged.
	// Example: /repo.p/kubelet/pod-resources
	// +kubebuilder:validation:Pattern=`^(/.*)?$`
	// +optional
	PodResourcesPath string `json:"podResourcesPath,omitempty"`
	// CustomImageFullName allows specifying a full custom image name (including repository and tag)
	// If not provided, the default image will be used
	// +optional
	CustomImageFullName string `json:"customImageFullName,omitempty"`
	// Service defines service configuration for dcgm-exporter
	// +optional
	Service *GpuMonitoringServiceSpec `json:"service,omitempty"`
	// Resources defines the resource requirements (requests/limits) for the dcgm-exporter container
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`
	// Envs allows injecting extra environment variables into the dcgm-exporter container
	// +optional
	Envs []corev1.EnvVar `json:"envs,omitempty"`
	// NodeSelector specifies the labels to select nodes for GPU monitoring agent
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// Affinity specifies the affinity/anti-affinity for GPU monitoring agent
	// +optional
	Affinity *corev1.Affinity `json:"affinity,omitempty"`
	// Interval specifies the scrape interval for GPU metrics
	// +optional
	Interval string `json:"interval,omitempty"`
	// RelabelConfigs defines the relabeling configurations for GPU target
	// +optional
	RelabelConfigs []MetricRelabelConfig `json:"relabelConfigs,omitempty"`
	// MetricRelabelConfigs defines the metric relabeling configurations for GPU endpoint
	// +optional
	MetricRelabelConfigs []MetricRelabelConfig `json:"metricRelabelConfigs,omitempty"`
	// GroupLabel enables exporting a specific Kubernetes Pod label (from GPU-using pods)
	// into DCGM metrics, and normalizes it into whatap_kube_label_gpu_group via OpenAgent.
	// Example: groupLabel: prjId
	// +optional
	GroupLabel string `json:"groupLabel,omitempty"`
	// GroupLabelAllowlistRegex controls which Pod label keys are allowed to be exported by dcgm-exporter.
	// If not set and groupLabel is set, the operator will default to ^(<groupLabel>)$.
	// +optional
	GroupLabelAllowlistRegex string `json:"groupLabelAllowlistRegex,omitempty"`
	// ClusterName specifies the cluster name to be added as a label to the GPU metrics.
	// +optional
	ClusterName string `json:"clusterName,omitempty"`
	// Devices specifies which GPU entities to monitor.
	// Possible values: "f" (flex, default), "g" (physical GPU only), "i" (MIG GPU Instance only)
	// +kubebuilder:validation:Enum=f;g;i
	// +kubebuilder:default="f"
	// +optional
	Devices string `json:"devices,omitempty"`
	// RemoteHostEngineInfo specifies the remote DCGM host engine address in <HOST>:<PORT> format.
	// When set, dcgm-exporter connects to a remote host engine instead of using the embedded one.
	// Example: "localhost:5555"
	// +optional
	RemoteHostEngineInfo string `json:"remoteHostEngineInfo,omitempty"`
	// HostEngine configures a standalone DCGM host engine sidecar container.
	// When enabled, a separate nv-hostengine container is deployed alongside dcgm-exporter,
	// and dcgm-exporter automatically connects to it via remoteHostEngineInfo.
	// This is required when running multiple dcgm-exporter instances (e.g., -d g and -d i simultaneously).
	// +optional
	HostEngine *DcgmHostEngineSpec `json:"hostEngine,omitempty"`
}

// DcgmHostEngineSpec defines the configuration for a standalone DCGM host engine sidecar
type DcgmHostEngineSpec struct {
	// Enabled controls whether to deploy a standalone DCGM host engine container
	// +kubebuilder:default=false
	Enabled bool `json:"enabled"`
	// CustomImageFullName allows specifying a custom DCGM host engine image
	// If not provided, the default nvcr.io/nvidia/cloud-native/dcgm image will be used
	// +optional
	CustomImageFullName string `json:"customImageFullName,omitempty"`
	// Port specifies the port for the host engine to listen on
	// +kubebuilder:default=5555
	// +optional
	Port int32 `json:"port,omitempty"`
	// Resources defines the resource requirements for the host engine container
	// +optional
	Resources corev1.ResourceRequirements `json:"resources,omitempty"`
}

// GpuMonitoringServiceSpec defines service configuration for GPU monitoring
type GpuMonitoringServiceSpec struct {
	// Enabled controls whether to create a service for dcgm-exporter
	// +kubebuilder:default=false
	// +optional
	Enabled bool `json:"enabled,omitempty"`
	// Type specifies the service type (ClusterIP, NodePort, LoadBalancer)
	// +kubebuilder:default="ClusterIP"
	// +kubebuilder:validation:Enum=ClusterIP;NodePort;LoadBalancer
	// +optional
	Type corev1.ServiceType `json:"type,omitempty"`
	// NodePort specifies the node port when service type is NodePort
	// +optional
	NodePort int32 `json:"nodePort,omitempty"`
	// Port specifies the service port
	// +kubebuilder:default=9400
	// +optional
	Port int32 `json:"port,omitempty"`
}

// ApmSpec defines APM-specific settings
type ApmSpec struct {
	Instrumentation InstrumentationSpec `json:"instrumentation,omitempty"`
}

// InitContainerSecuritySpec allows configuring the injected initContainer security context
// Only the specified fields will be applied; leaving them nil preserves defaults
// for backward compatibility.
type InitContainerSecuritySpec struct {
	// RunAsNonRoot indicates that the container must run as a non-root user
	// +optional
	RunAsNonRoot *bool `json:"runAsNonRoot,omitempty"`
	// RunAsUser specifies the UID to run the container process with
	// +optional
	RunAsUser *int64 `json:"runAsUser,omitempty"`
}

// InstrumentationSpec holds instrumentation targets
type InstrumentationSpec struct {
	// +kubebuilder:default=true
	Enabled bool `json:"enabled,omitempty"`
	// Controls security context of injected initContainers. If unset, defaults apply.
	// +optional
	InitContainerSecurity *InitContainerSecuritySpec `json:"initContainerSecurity,omitempty"`
	// Controls resource requirements (requests/limits) of injected initContainers.
	// Can be overridden per-target. If unset, no resource requirements are applied.
	// +optional
	InitContainerResources *corev1.ResourceRequirements `json:"initContainerResources,omitempty"`
	// +optional
	Targets []TargetSpec `json:"targets,omitempty"`
}

type TargetSpec struct {
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`  // +kubebuilder:default=true
	Language string `json:"language"` // +kubebuilder:validation:Enum=java;python;php;dotnet;nodejs;golang
	// +optional
	WhatapApmVersions map[string]string `json:"whatapApmVersions,omitempty"`
	// CustomImageFullName allows specifying a full custom image name (including repository and tag) for the APM init image
	// If provided, this takes precedence over CustomImageName and the default image format
	// +optional
	CustomImageFullName string `json:"customImageFullName,omitempty"`
	// CustomImageName allows specifying a full custom image name for the agent (DEPRECATED - use customImageFullName)
	// If not provided, the default image name format will be used
	// +optional
	CustomImageName string `json:"customImageName,omitempty"`
	// AdditionalArgs allows specifying additional arguments for the agent
	// +optional
	AdditionalArgs map[string]string `json:"additionalArgs,omitempty"`
	// Envs allows injecting extra environment variables into application containers
	// These will be added in addition to existing envs in the user's Deployment; existing entries take precedence
	// +optional
	Envs              []corev1.EnvVar   `json:"envs,omitempty"`
	NamespaceSelector NamespaceSelector `json:"namespaceSelector,omitempty"`
	PodSelector       PodSelector       `json:"podSelector,omitempty"`
	Config            ConfigSpec        `json:"config,omitempty"`
	// Controls security context of the injected initContainer for this target (overrides instrumentation-level settings)
	// +optional
	InitContainerSecurity *InitContainerSecuritySpec `json:"initContainerSecurity,omitempty"`
	// Controls resource requirements (requests/limits) of the injected initContainer for this target (overrides instrumentation-level settings)
	// +optional
	InitContainerResources *corev1.ResourceRequirements `json:"initContainerResources,omitempty"`
	// ImagePullSecrets defines image pull secrets to use for pulling the target's APM initContainer image (overrides/extends global)
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`
}

// NamespaceSelector matches specific namespaces
type NamespaceSelector struct {
	// matchNames is a list of namespace names to include
	// +optional
	MatchNames []string `json:"matchNames,omitempty"`
	// matchLabels is a map of {key,value} pairs. A single {key,value} in the matchLabels
	// map is equivalent to an element of matchExpressions, whose key field is "key", the
	// operator is "In", and the values array contains only "value". The requirements are ANDed.
	// +optional
	MatchLabels map[string]string `json:"matchLabels,omitempty"`
	// matchExpressions is a list of label selector requirements. The requirements are ANDed.
	// +optional
	MatchExpressions []LabelSelectorRequirement `json:"matchExpressions,omitempty"`
}

// PodSelector matches pods by labels
type PodSelector struct {
	MatchLabels map[string]string `json:"matchLabels,omitempty"`
	// matchExpressions is a list of label selector requirements. The requirements are ANDed.
	// +optional
	MatchExpressions []LabelSelectorRequirement `json:"matchExpressions,omitempty"`
}

// A label selector requirement is a selector that contains values, a key, and an operator that
// relates the key and values.
type LabelSelectorRequirement struct {
	// key is the label key that the selector applies to.
	// +required
	Key string `json:"key"`
	// operator represents a key's relationship to a set of values.
	// Valid operators are In, NotIn, Exists and DoesNotExist.
	// +required
	Operator string `json:"operator"`
	// values is an array of string values. If the operator is In or NotIn,
	// the values array must be non-empty. If the operator is Exists or DoesNotExist,
	// the values array must be empty. This array is replaced during a strategic
	// merge patch.
	// +optional
	Values []string `json:"values,omitempty"`
}

// ConfigSpec holds custom configuration reference
type ConfigSpec struct {
	// Mode can be "default" or "custom"
	// +kubebuilder:validation:Enum=default;custom
	Mode         string        `json:"mode,omitempty"`         // "default" or "custom"
	ConfigMapRef *ConfigMapRef `json:"configMapRef,omitempty"` // custom 모드일 때만 사용
	// VolumeName overrides the volume name used by the APM init container to mount
	// the custom config ConfigMap into the target Pod. Default: "config-volume".
	// Set this to a unique value if your Pod already defines a volume named
	// "config-volume" (which would otherwise cause a name collision and lead to
	// "cp: cannot stat '/config-volume/whatap.conf'" in the init container).
	// +optional
	VolumeName string `json:"volumeName,omitempty"`
	// MountPath overrides the directory where the custom config ConfigMap is
	// mounted inside the APM init container. Default: "/config-volume".
	// The referenced ConfigMap must contain a key "whatap.conf"; the init
	// container will copy "<mountPath>/whatap.conf" into the agent directory.
	// An optional key "security.conf" (Java agent paramkey/threadkill) is copied as well.
	// +optional
	MountPath string `json:"mountPath,omitempty"`
	// PluginConfigMapRef references a ConfigMap whose entries are agent plugin files.
	// Each entry (key=filename, value=file content) is copied into
	// "$WHATAP_HOME/plugin/" by the APM init container (e.g. TraceHelperEnd.x).
	// This is independent of Mode: it can be combined with a custom whatap.conf or
	// used on its own. Plugin files are typically small text/script files; binary
	// plugins can be supplied via the ConfigMap's binaryData.
	// +optional
	PluginConfigMapRef *ConfigMapRef `json:"pluginConfigMapRef,omitempty"`
}

type ConfigMapRef struct {
	Name string `json:"name"`
}

// WhatapAgentStatus defines the observed state of WhatapAgent
type WhatapAgentStatus struct {
	// Conditions represent the latest available observations of the agent's current state.
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// ObservedGeneration represents the .metadata.generation that the status was set based on.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
// WhatapAgent is the Schema for the whatapagents API
type WhatapAgent struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   WhatapAgentSpec   `json:"spec,omitempty"`
	Status WhatapAgentStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// WhatapAgentList contains a list of WhatapAgent
type WhatapAgentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []WhatapAgent `json:"items"`
}

func init() {
	SchemeBuilder.Register(&WhatapAgent{}, &WhatapAgentList{})
}
