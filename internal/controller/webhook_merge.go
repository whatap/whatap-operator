package controller

import admissionregistrationv1 "k8s.io/api/admissionregistration/v1"

// mergeManagedWebhook replaces the fields owned by the operator while retaining
// external namespace selectors and API-server defaults on the existing entry.
func mergeManagedWebhook(existing, desired admissionregistrationv1.MutatingWebhook) admissionregistrationv1.MutatingWebhook {
	existing.Name = desired.Name
	existing.ClientConfig = mergeWebhookClientConfig(existing.ClientConfig, desired.ClientConfig)
	existing.Rules = desired.Rules
	existing.FailurePolicy = desired.FailurePolicy
	existing.SideEffects = desired.SideEffects
	existing.AdmissionReviewVersions = desired.AdmissionReviewVersions
	existing.TimeoutSeconds = desired.TimeoutSeconds
	existing.ObjectSelector = desired.ObjectSelector
	return existing
}

func mergeWebhookClientConfig(existing, desired admissionregistrationv1.WebhookClientConfig) admissionregistrationv1.WebhookClientConfig {
	// Port is not configured by the operator. Preserve the API-server default
	// (or an externally configured port) without retaining stale URL/CA/service fields.
	if desired.Service != nil && desired.Service.Port == nil && existing.Service != nil {
		desired.Service.Port = existing.Service.Port
	}
	return desired
}
