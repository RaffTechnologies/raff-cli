package commands

import (
	"testing"

	raff "github.com/rafftechnologies/raff-go"
)

// The free plan shows 0.5 vCPU and 512 MiB; an older free database keeps
// 1 vCPU and 1 GiB from its own plan.
func TestPlanSizeLabels(t *testing.T) {
	half, mib := 500, 512
	if got := vcpuLabel(1, &half); got != "0.5" {
		t.Errorf("free plan vCPU %q, want 0.5", got)
	}
	if got := vcpuLabel(2, nil); got != "2" {
		t.Errorf("paid plan vCPU %q, want 2", got)
	}
	one := 1
	if got := ownPlanSize(&raff.DatabaseOwnPlan{Vcpu: &one, CPUMilli: &half, MemoryGib: &one, MemoryMib: &mib}); got != "0.5 vCPU, 512 MiB" {
		t.Errorf("new free size %q", got)
	}
	if got := ownPlanSize(&raff.DatabaseOwnPlan{Vcpu: &one, MemoryGib: &one}); got != "1 vCPU, 1 GiB" {
		t.Errorf("old free size %q", got)
	}
	if got := ownPlanSize(nil); got != "-" {
		t.Errorf("no plan %q", got)
	}
}
