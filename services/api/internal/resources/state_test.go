package resources

import "testing"

func TestResourceStatusTransitions(t *testing.T) {
	cases := []struct {
		from ResourceStatus
		to   ResourceStatus
		want bool
	}{
		{ResourceDraft, ResourceScanning, true},
		{ResourceScanning, ResourceStatus("READY_FOR_REVIEW"), true},
		{ResourceScanning, ResourcePendingReview, false},
		{ResourceScanning, ResourceScanFailed, true},
		{ResourceScanFailed, ResourceScanning, true},
		{ResourcePendingReview, ResourcePublished, true},
		{ResourcePendingReview, ResourceRejected, true},
		{ResourcePendingReview, ResourceStatus("READY_FOR_REVIEW"), true},
		{ResourcePendingReview, ResourceDraft, false},
		{ResourceRejected, ResourceScanning, true},
		{ResourceRejected, ResourceDraft, false},
		{ResourceStatus("READY_FOR_REVIEW"), ResourcePendingReview, true},
		{ResourceStatus("READY_FOR_REVIEW"), ResourceScanning, true},
		{ResourcePublished, ResourceOffSale, true},
		{ResourceOffSale, ResourcePublished, true},
		{ResourceDraft, ResourcePublished, false},
		{ResourceScanning, ResourcePublished, false},
		{ResourceScanFailed, ResourcePendingReview, false},
		{ResourceRejected, ResourcePublished, false},
		{ResourceOffSale, ResourcePendingReview, false},
	}
	for _, tc := range cases {
		if got := CanTransitionResource(tc.from, tc.to); got != tc.want {
			t.Errorf("CanTransitionResource(%q, %q) = %v, want %v", tc.from, tc.to, got, tc.want)
		}
	}
}
