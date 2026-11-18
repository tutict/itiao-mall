package resources

type ResourceStatus string

const (
	ResourceDraft          ResourceStatus = "DRAFT"
	ResourceScanning       ResourceStatus = "SCANNING"
	ResourceScanFailed     ResourceStatus = "SCAN_FAILED"
	ResourceReadyForReview ResourceStatus = "READY_FOR_REVIEW"
	ResourcePendingReview  ResourceStatus = "PENDING_REVIEW"
	ResourceRejected       ResourceStatus = "REJECTED"
	ResourcePublished      ResourceStatus = "PUBLISHED"
	ResourceOffSale        ResourceStatus = "OFF_SALE"
)

const (
	ResourceScanPending  = "PENDING"
	ResourceScanClean    = "CLEAN"
	ResourceScanInfected = "INFECTED"
	ResourceScanError    = "ERROR"
)

// CanTransitionResource reports whether a resource lifecycle transition is allowed.
func CanTransitionResource(from, to ResourceStatus) bool {
	switch from {
	case ResourceDraft:
		return to == ResourceScanning
	case ResourceScanning:
		return to == ResourceReadyForReview || to == ResourceScanFailed
	case ResourceScanFailed:
		return to == ResourceScanning
	case ResourcePendingReview:
		return to == ResourcePublished || to == ResourceRejected || to == ResourceReadyForReview
	case ResourceRejected:
		return to == ResourceScanning
	case ResourceReadyForReview:
		return to == ResourcePendingReview || to == ResourceScanning
	case ResourcePublished:
		return to == ResourceOffSale
	case ResourceOffSale:
		return to == ResourcePublished
	default:
		return false
	}
}
