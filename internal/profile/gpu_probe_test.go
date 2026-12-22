package profile

import (
	"context"
	"os"
	"testing"
)

// Run with MKVAUTO_TEST_GPU=no on a machine without a GPU (only Mesa's
// software Vulkan, or none) and =yes on one with: GPUDenoise must say so.
func TestGPUDenoiseOnThisMachine(t *testing.T) {
	want := os.Getenv("MKVAUTO_TEST_GPU")
	if want == "" {
		t.Skip("MKVAUTO_TEST_GPU not set")
	}
	ok, why := GPUDenoise(context.Background())
	t.Logf("ok %v: %s", ok, why)
	if ok != (want == "yes") {
		t.Errorf("GPUDenoise %v, want %s", ok, want)
	}
}
