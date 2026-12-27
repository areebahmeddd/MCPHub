// +kubebuilder:object:generate=true
// +groupName=superbox.1mindlabs.org
package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var GroupVersion = schema.GroupVersion{Group: "superbox.1mindlabs.org", Version: "v1alpha1"}

func AddToScheme(s *runtime.Scheme) error {
	s.AddKnownTypes(GroupVersion, &BoxPolicy{}, &BoxPolicyList{}, &BoxReport{}, &BoxReportList{})
	metav1.AddToGroupVersion(s, GroupVersion)
	return nil
}
