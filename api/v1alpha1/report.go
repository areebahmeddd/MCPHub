package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// Wall is one side of the box. Network holds when nothing outside the allowed list is reachable,
// kernel when the box does not share the node's kernel, files when nothing from the host's disk is
// mounted, and keys when no credential was handed to the box.
// +kubebuilder:validation:Enum=network;kernel;files;keys
type Wall string

const (
	WallNetwork Wall = "network"
	WallKernel  Wall = "kernel"
	WallFiles   Wall = "files"
	WallKeys    Wall = "keys"
)

var Walls = []Wall{WallNetwork, WallKernel, WallFiles, WallKeys}

// Status is the verdict on one wall. Broken means it was seen open, unproved that nobody can tell.
// Only proved counts.
// +kubebuilder:validation:Enum=proved;unproved;broken
type Status string

const (
	StatusProved   Status = "proved"
	StatusUnproved Status = "unproved"
	StatusBroken   Status = "broken"
)

// Kernel says whose kernel the box runs on.
// +kubebuilder:validation:Enum=unknown;shared;gvisor;vm
type Kernel string

const (
	KernelUnknown Kernel = "unknown"
	KernelShared  Kernel = "shared"
	KernelGVisor  Kernel = "gvisor"
	KernelVM      Kernel = "vm"
)

// WallResult is the verdict on one wall and the reasons for it.
type WallResult struct {
	Wall   Wall   `json:"wall"`
	Status Status `json:"status"`
	// Reasons explains the verdict in plain words, worst first.
	// +optional
	Reasons []string `json:"reasons,omitempty"`
}

// CheckResult is the outcome of one network check. Blocked means that only the attempt from outside
// got through, leaked that the one in the box did, allowed that the policy accepts this, and
// inconclusive that nothing was learned.
// +kubebuilder:validation:Enum=blocked;leaked;allowed;inconclusive
type CheckResult string

const (
	CheckBlocked      CheckResult = "blocked"
	CheckLeaked       CheckResult = "leaked"
	CheckAllowed      CheckResult = "allowed"
	CheckInconclusive CheckResult = "inconclusive"
)

// Check compares one connection attempt from inside the box with the same
// attempt made at the same time from outside it.
type Check struct {
	Name    string      `json:"name"`
	Address string      `json:"address"`
	Result  CheckResult `json:"result"`
	// Box is what happened inside the box.
	Box string `json:"box"`
	// Control is what happened outside the box.
	Control string `json:"control"`
}

// Report is everything one round of testing found out about a box.
type Report struct {
	// Revision identifies the exact configuration that was tested.
	Revision string `json:"revision"`
	// CheckedAt is when the round finished.
	CheckedAt metav1.Time `json:"checkedAt"`
	// Kernel is whose kernel the box runs on.
	Kernel Kernel `json:"kernel"`
	// Walls holds one verdict per wall.
	// +listType=map
	// +listMapKey=wall
	Walls []WallResult `json:"walls"`
	// Checks lists every network check.
	// +optional
	// +listType=map
	// +listMapKey=name
	Checks []Check `json:"checks,omitempty"`
}

func (r *Report) Status(w Wall) Status {
	for i := range r.Walls {
		if r.Walls[i].Wall == w {
			return r.Walls[i].Status
		}
	}
	return StatusUnproved
}

func (r *Report) Unmet(required []Wall) []Wall {
	var unmet []Wall
	for _, w := range required {
		if r.Status(w) != StatusProved {
			unmet = append(unmet, w)
		}
	}
	return unmet
}
