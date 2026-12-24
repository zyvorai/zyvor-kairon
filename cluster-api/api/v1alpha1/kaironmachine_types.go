// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta2"
)

// MachineFinalizer holds a KaironMachine until its Kairon Machine is gone.
const MachineFinalizer = "kaironmachine.infrastructure.cluster.x-k8s.io"

// KaironMachineSpec is the VM to create. Only providerID changes after the VM
// exists; Cluster API replaces Machines rather than editing them.
type KaironMachineSpec struct {
	// providerID is set by the controller: kairon://<namespace>/<name>. The
	// workload Node must carry the same value.
	// +optional
	// +kubebuilder:validation:MaxLength=512
	ProviderID string `json:"providerID,omitempty"`

	// image is a node image with kubeadm, kubelet, a container runtime and
	// cloud-init already installed.
	Image Image `json:"image"`

	Resources Resources `json:"resources"`

	// network must give the VM an address other nodes can reach, so user-mode
	// NAT is not offered.
	Network Network `json:"network"`

	// backend is the FluxVM backend; empty lets Kairon choose.
	// +optional
	// +kubebuilder:validation:MaxLength=32
	Backend string `json:"backend,omitempty"`

	// nodeSelector restricts which hosts run the VM.
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`

	// guestAgent enables qemu-guest-agent, which the image must run, so Kairon
	// can report the VM's address.
	// +optional
	GuestAgent bool `json:"guestAgent,omitempty"`

	// sshAuthorizedKeys are added to the "cloud" user.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=32
	SSHAuthorizedKeys []string `json:"sshAuthorizedKeys,omitempty"`
}

// Image selects the boot disk. Set exactly one of imageRef, catalogName, path
// and source; the fields are those of a Kairon Machine's spec.image.
// +kubebuilder:validation:XValidation:rule="(has(self.imageRef)?1:0) + (has(self.catalogName)?1:0) + (has(self.path)?1:0) + (has(self.source)?1:0) == 1",message="set exactly one of imageRef, catalogName, path or source"
type Image struct {
	// +optional
	// +kubebuilder:validation:MinLength=1
	ImageRef string `json:"imageRef,omitempty"`
	// +optional
	// +kubebuilder:validation:MinLength=1
	CatalogName string `json:"catalogName,omitempty"`
	// +optional
	// +kubebuilder:validation:MinLength=1
	Path string `json:"path,omitempty"`
	// +optional
	Source *ImageSource `json:"source,omitempty"`
	// +optional
	Digest string `json:"digest,omitempty"`
	// +optional
	DiskSize string `json:"diskSize,omitempty"`
}

// ImageSource is an image Kairon downloads.
type ImageSource struct {
	// +optional
	HTTPURL string `json:"httpURL,omitempty"`
	// +optional
	OCI string `json:"oci,omitempty"`
	// +optional
	// +kubebuilder:validation:Enum=qcow2;raw;ova;vmdk;vhd;vhdx
	Format string `json:"format,omitempty"`
}

// Resources is the VM's size.
type Resources struct {
	// +kubebuilder:validation:MinLength=1
	CPU string `json:"cpu"`
	// +kubebuilder:validation:MinLength=1
	Memory string `json:"memory"`
}

// Network attaches the VM to a network shared with the other nodes.
// +kubebuilder:validation:XValidation:rule="self.mode != 'tap' || (has(self.bridge) && size(self.bridge) > 0)",message="tap needs bridge"
// +kubebuilder:validation:XValidation:rule="self.mode != 'macvtap' || (has(self.parent) && size(self.parent) > 0)",message="macvtap needs parent"
type Network struct {
	// +kubebuilder:validation:Enum=tap;macvtap
	Mode string `json:"mode"`
	// +optional
	// +kubebuilder:validation:MaxLength=15
	Bridge string `json:"bridge,omitempty"`
	// +optional
	// +kubebuilder:validation:MaxLength=15
	Parent string `json:"parent,omitempty"`
	// +optional
	// +kubebuilder:validation:Enum=bridge;vepa;private;passthru
	MacvtapMode string `json:"macvtapMode,omitempty"`
}

// KaironMachineStatus is the observed state of a KaironMachine.
type KaironMachineStatus struct {
	// +optional
	Initialization Initialization `json:"initialization,omitempty,omitzero"`
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=32
	Addresses []clusterv1.MachineAddress `json:"addresses,omitempty"`
	// +optional
	// +listType=map
	// +listMapKey=type
	// +kubebuilder:validation:MaxItems=32
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// KaironMachine is one node VM.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:categories=cluster-api
// +kubebuilder:metadata:labels="cluster.x-k8s.io/v1beta2=v1alpha1"
// +kubebuilder:metadata:labels="cluster.x-k8s.io/provider=infrastructure-kairon"
// +kubebuilder:printcolumn:name="Cluster",type=string,JSONPath=".metadata.labels['cluster\\.x-k8s\\.io/cluster-name']"
// +kubebuilder:printcolumn:name="ProviderID",type=string,JSONPath=".spec.providerID"
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=".status.conditions[?(@.type=='Ready')].reason"
type KaironMachine struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              KaironMachineSpec   `json:"spec"`
	Status            KaironMachineStatus `json:"status,omitempty"`
}

// GetConditions returns the conditions.
func (m *KaironMachine) GetConditions() []metav1.Condition { return m.Status.Conditions }

// SetConditions replaces the conditions.
func (m *KaironMachine) SetConditions(v []metav1.Condition) { m.Status.Conditions = v }

// KaironMachineList is a list of KaironMachine.
// +kubebuilder:object:root=true
type KaironMachineList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []KaironMachine `json:"items"`
}

// KaironMachineTemplateSpec wraps the template.
type KaironMachineTemplateSpec struct {
	Template KaironMachineTemplateResource `json:"template"`
}

// KaironMachineTemplateResource is what each cloned KaironMachine starts from.
type KaironMachineTemplateResource struct {
	// +optional
	ObjectMeta clusterv1.ObjectMeta `json:"metadata,omitempty,omitzero"`
	Spec       KaironMachineSpec    `json:"spec"`
}

// KaironMachineTemplate is cloned by MachineDeployments and control planes.
// +kubebuilder:object:root=true
// +kubebuilder:resource:categories=cluster-api
// +kubebuilder:metadata:labels="cluster.x-k8s.io/v1beta2=v1alpha1"
// +kubebuilder:metadata:labels="cluster.x-k8s.io/provider=infrastructure-kairon"
type KaironMachineTemplate struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              KaironMachineTemplateSpec `json:"spec"`
}

// KaironMachineTemplateList is a list of KaironMachineTemplate.
// +kubebuilder:object:root=true
type KaironMachineTemplateList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []KaironMachineTemplate `json:"items"`
}
