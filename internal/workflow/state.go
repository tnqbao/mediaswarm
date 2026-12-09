package workflow

type State string

const (
	StatePlanned            State = "PLANNED"
	StateResearching        State = "RESEARCHING"
	StateIdeaReviewPending  State = "IDEA_REVIEW_PENDING"
	StateIdeaApproved       State = "IDEA_APPROVED"
	StateCreating           State = "CREATING"
	StateProducing          State = "PRODUCING"
	StateQCReview           State = "QC_REVIEW"
	StateFinalReviewPending State = "FINAL_REVIEW_PENDING"
	StateFinalApproved      State = "FINAL_APPROVED"
	StateScheduled          State = "SCHEDULED"
	StatePublishing         State = "PUBLISHING"
	StatePublishUnknown     State = "PUBLISH_UNKNOWN"
	StatePublished          State = "PUBLISHED"
	StateAnalyzing          State = "ANALYZING"
	StateCompleted          State = "COMPLETED"
	StateRetryWait          State = "RETRY_WAIT"
	StateBlocked            State = "BLOCKED"
	StateRejected           State = "REJECTED"
	StateCancelled          State = "CANCELLED"
	StateFailed             State = "FAILED"
)

var allowedTransitions = map[State]map[State]bool{
	StatePlanned: {
		StateResearching: true,
		StateCancelled:   true,
	},
	StateResearching: {
		StateIdeaReviewPending: true,
		StateRetryWait:         true,
		StateBlocked:           true,
		StateFailed:            true,
		StateCancelled:         true,
	},
	StateIdeaReviewPending: {
		StateIdeaApproved: true,
		StateResearching:  true,
		StateRejected:     true,
		StateCancelled:    true,
	},
	StateIdeaApproved: {
		StateCreating:  true,
		StateCancelled: true,
	},
	StateCreating: {
		StateProducing: true,
		StateRetryWait: true,
		StateBlocked:   true,
		StateFailed:    true,
		StateCancelled: true,
	},
	StateProducing: {
		StateQCReview:  true,
		StateRetryWait: true,
		StateBlocked:   true,
		StateFailed:    true,
		StateCancelled: true,
	},
	StateQCReview: {
		StateCreating:           true,
		StateFinalReviewPending: true,
		StateBlocked:            true,
		StateCancelled:          true,
	},
	StateFinalReviewPending: {
		StateFinalApproved: true,
		StateCreating:      true,
		StateRejected:      true,
		StateCancelled:     true,
	},
	StateFinalApproved: {
		StateScheduled: true,
		StateCancelled: true,
	},
	StateScheduled: {
		StatePublishing: true,
		StateCancelled:  true,
	},
	StatePublishing: {
		StatePublished:      true,
		StatePublishUnknown: true,
		StateRetryWait:      true,
		StateBlocked:        true,
	},
	StatePublishUnknown: {
		StatePublished: true,
		StateBlocked:   true,
	},
	StatePublished: {
		StateAnalyzing: true,
	},
	StateAnalyzing: {
		StateCompleted: true,
		StateFailed:    true,
	},
	StateRetryWait: {
		StateResearching: true,
		StateCreating:    true,
		StateProducing:   true,
		StatePublishing:  true,
		StateBlocked:     true,
		StateFailed:      true,
		StateCancelled:   true,
	},
}

func CanTransition(from, to State) bool {
	targets, ok := allowedTransitions[from]
	if !ok {
		return false
	}

	return targets[to]
}
