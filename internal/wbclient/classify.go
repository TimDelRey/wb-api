package wbclient

// Classification buckets an HTTP response from WB per the table in
// plan-razrabotki.md section 6, so the rest of the service only has to
// branch on four outcomes instead of remembering the whole status table.
type Classification int

const (
	// ClassSuccess: 2xx. Treated as success even for 204, which the WB docs
	// say can also mean "item not tied to this warehouse, silently
	// ignored" — an accepted, documented API limitation (plan 6/7.2), not
	// something this service can distinguish from the response alone.
	ClassSuccess Classification = iota
	// ClassRetry: transient — 409 (warehouse busy / rate shape), 429 (rate
	// limit), 5xx (WB unavailable). Stays in priority 1, retried.
	ClassRetry
	// ClassAttention: a durable, per-item problem — 400/422 (bad/
	// contradictory data for this product) or 413 (should never happen at
	// one item per request; if it does, it is our bug, not the product's,
	// but it is just as useless to retry forever). Parked until the
	// product's required quantity changes.
	ClassAttention
	// ClassFatal: 401/403/404 — token, access or configuration problem.
	// Not about any one product; the whole sync must stop.
	ClassFatal
)

func (c Classification) String() string {
	switch c {
	case ClassSuccess:
		return "success"
	case ClassRetry:
		return "retry"
	case ClassAttention:
		return "attention"
	case ClassFatal:
		return "fatal"
	default:
		return "unknown"
	}
}

// Classify maps a raw HTTP status code to a Classification.
func Classify(status int) Classification {
	switch {
	case status >= 200 && status < 300:
		return ClassSuccess
	case status == 401, status == 403, status == 404:
		return ClassFatal
	case status == 409, status == 429:
		return ClassRetry
	case status >= 500:
		return ClassRetry
	case status == 400, status == 413, status == 422:
		return ClassAttention
	default:
		// Unrecognized 4xx: treat conservatively as a per-item problem
		// rather than silently retrying forever or halting the whole sync.
		return ClassAttention
	}
}
