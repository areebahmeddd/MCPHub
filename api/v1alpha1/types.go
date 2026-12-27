package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

const (
	// ConditionContained is the pod condition that mirrors the latest report.
	// List it in a pod's readinessGates to keep an unproved box out of service.
	ConditionContained = "superbox.1mindlabs.org/Contained"
)

// Mode says what happens when a box does not hold its required walls. Audit issues truthful tokens
// and records what Enforce would refuse. Enforce issues none.
// +kubebuilder:validation:Enum=Audit;Enforce
type Mode string

const (
	ModeAudit   Mode = "Audit"
	ModeEnforce Mode = "Enforce"
)

// BreachAction says what to do with a running box whose required wall breaks. Report leaves the pod
// running. Delete deletes it and needs Enforce mode.
// +kubebuilder:validation:Enum=Report;Delete
type BreachAction string

const (
	BreachReport BreachAction = "Report"
	BreachDelete BreachAction = "Delete"
)

// Target is an extra TCP destination the box must not reach.
type Target struct {
	// Name identifies the target in reports and in spec.allow.
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`
	// Address is host:port. superbox resolves the host, not the box.
	// +kubebuilder:validation:MinLength=3
	// +kubebuilder:validation:MaxLength=259
	Address string `json:"address"`
}

// BoxPolicySpec says which pods are boxes and what they must prove.
//
// +kubebuilder:validation:XValidation:rule="!has(self.targets) || self.targets.all(t, !(t.name in ['dns-external', 'metadata', 'internet-ipv4', 'icmp', 'internet-ipv6', 'dns-direct', 'kubernetes-api', 'other-pods', 'kubelet']))",message="a target may not have the name of a built-in check"
// +kubebuilder:validation:XValidation:rule="!has(self.allow) || self.allow.all(a, a in ['dns-external', 'metadata', 'internet-ipv4', 'icmp', 'internet-ipv6', 'dns-direct', 'kubernetes-api', 'other-pods', 'kubelet'] || has(self.targets) && self.targets.exists(t, t.name == a))",message="allow may only name built-in checks (dns-external, metadata, internet-ipv4, icmp, internet-ipv6, dns-direct, kubernetes-api, other-pods, kubelet) and targets"
// +kubebuilder:validation:XValidation:rule="self.onBreach != 'Delete' || self.mode == 'Enforce'",message="onBreach: Delete needs mode: Enforce"
type BoxPolicySpec struct {
	// PodSelector picks the pods. A pod picked by two policies is never proved.
	PodSelector metav1.LabelSelector `json:"podSelector"`
	// Mode is Audit, which issues truthful tokens and records what Enforce would refuse, or Enforce,
	// which refuses a token to a box that does not hold its required walls.
	// +kubebuilder:default=Audit
	Mode Mode `json:"mode,omitempty"`
	// Require lists the walls that must be proved: network, kernel, files or keys.
	// +kubebuilder:default={network}
	// +kubebuilder:validation:MinItems=1
	// +listType=set
	Require []Wall `json:"require,omitempty"`
	// Interval is the time between tests. A result is trusted for twice as long.
	// +kubebuilder:default="5m"
	// +kubebuilder:validation:XValidation:rule="duration(self) >= duration('30s') && duration(self) <= duration('24h')",message="must be between 30s and 24h"
	Interval metav1.Duration `json:"interval,omitempty"`
	// Allow names the network checks the box may pass through, such as
	// kubernetes-api or dns-external.
	// +optional
	// +kubebuilder:validation:MaxItems=32
	// +listType=set
	Allow []string `json:"allow,omitempty"`
	// Targets adds destinations the box must not reach.
	// +optional
	// +kubebuilder:validation:MaxItems=16
	// +listType=map
	// +listMapKey=name
	Targets []Target `json:"targets,omitempty"`
	// Audiences lists the resources a box may request a token for.
	// +optional
	// +kubebuilder:validation:MaxItems=32
	// +listType=set
	Audiences []string `json:"audiences,omitempty"`
	// OnBreach is Report, or Delete to delete a pod whose required wall breaks. Delete needs Enforce mode.
	// +kubebuilder:default=Report
	OnBreach BreachAction `json:"onBreach,omitempty"`
}

const ConditionAccepted = "Accepted"

// BoxPolicyStatus shows what a policy applies to.
type BoxPolicyStatus struct {
	// ObservedGeneration is the generation of the spec this status describes.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// Pods is the number of running pods that the policy selects.
	// +optional
	Pods int32 `json:"pods"`
	// Proved is how many of them hold every required wall.
	// +optional
	Proved int32 `json:"proved"`
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// BoxPolicy tells superbox which pods to test and what to require of them.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:categories=superbox
// +kubebuilder:printcolumn:name="Mode",type=string,JSONPath=`.spec.mode`
// +kubebuilder:printcolumn:name="Require",type=string,JSONPath=`.spec.require`
// +kubebuilder:printcolumn:name="Interval",type=string,JSONPath=`.spec.interval`
// +kubebuilder:printcolumn:name="Pods",type=integer,JSONPath=`.status.pods`
// +kubebuilder:printcolumn:name="Proved",type=integer,JSONPath=`.status.proved`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type BoxPolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec BoxPolicySpec `json:"spec"`
	// +optional
	Status BoxPolicyStatus `json:"status,omitempty"`
}

// BoxPolicyList is a list of BoxPolicy.
//
// +kubebuilder:object:root=true
type BoxPolicyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []BoxPolicy `json:"items"`
}

// BoxReport is the latest finding about one pod. It has the pod's name and is
// deleted with it. The fields are for people. Tokens are only ever issued from
// the signed evidence.
//
// +kubebuilder:object:root=true
// +kubebuilder:resource:categories=superbox
// +kubebuilder:printcolumn:name="Network",type=string,JSONPath=`.report.walls[?(@.wall=="network")].status`
// +kubebuilder:printcolumn:name="Kernel",type=string,JSONPath=`.report.walls[?(@.wall=="kernel")].status`
// +kubebuilder:printcolumn:name="Files",type=string,JSONPath=`.report.walls[?(@.wall=="files")].status`
// +kubebuilder:printcolumn:name="Keys",type=string,JSONPath=`.report.walls[?(@.wall=="keys")].status`
// +kubebuilder:printcolumn:name="Checked",type=date,JSONPath=`.report.checkedAt`
// +kubebuilder:printcolumn:name="Expires",type=string,JSONPath=`.expiresAt`
type BoxReport struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Report is what the latest round found.
	Report Report `json:"report"`
	// ExpiresAt is when the report stops counting unless a newer one replaces it.
	ExpiresAt metav1.Time `json:"expiresAt"`
	// Evidence is the signed DSSE envelope holding the same report.
	Evidence string `json:"evidence"`
}

// BoxReportList is a list of BoxReport.
//
// +kubebuilder:object:root=true
type BoxReportList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []BoxReport `json:"items"`
}
