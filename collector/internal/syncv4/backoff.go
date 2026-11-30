package syncv4

import "time"

// BaseCheckInCadence applies the Hub's advertised idle cadence. Active import
// work and explicit sync-now signals can wake earlier through the sync loop.
func BaseCheckInCadence(seconds int) time.Duration {
	if seconds <= 0 {
		seconds = 300
	}
	seconds = max(60, min(seconds, 900))
	return time.Duration(seconds) * time.Second
}

func retryBackoff(attempt int) time.Duration {
	switch {
	case attempt <= 1:
		return time.Minute
	case attempt == 2:
		return 5 * time.Minute
	case attempt == 3:
		return 15 * time.Minute
	default:
		return time.Hour
	}
}

func retryDue(entry Entry, now time.Time) bool {
	return entry.FailureCode != "session_deleted" && (entry.RetryAt.IsZero() || !now.Before(entry.RetryAt)) &&
		(entry.CapRetryAt == 0 || !entry.Live || now.Sub(time.UnixMilli(entry.ChangedAt)) >= 2*time.Minute || now.UnixMilli() >= entry.CapRetryAt)
}

func (q *Queue) NextRetryDelay() time.Duration {
	return q.nextRetryDelayAt(time.Now())
}

func (q *Queue) nextRetryDelayAt(now time.Time) time.Duration {
	q.mu.Lock()
	defer q.mu.Unlock()
	var earliest time.Duration
	for _, entry := range q.state.Entries {
		if entry.ParkedVersion != "" {
			continue
		}
		retryAt := entry.RetryAt
		if entry.CapQuiet && entry.Live && pending(entry) && !entry.Excluded && !entry.SourceBlocked {
			quietAt := time.UnixMilli(entry.ChangedAt).Add(2 * time.Minute)
			if retryAt.IsZero() || quietAt.After(retryAt) {
				retryAt = quietAt
			}
		}
		if entry.CapRetryAt != 0 && entry.Live && !entry.Excluded && !entry.SourceBlocked && now.Sub(time.UnixMilli(entry.ChangedAt)) < 2*time.Minute {
			capRetryAt := time.UnixMilli(entry.CapRetryAt)
			if retryAt.IsZero() || capRetryAt.After(retryAt) {
				retryAt = capRetryAt
			}
		}
		if retryAt.IsZero() {
			continue
		}
		delay := retryAt.Sub(now)
		if delay <= 0 {
			return 0
		}
		if earliest == 0 || delay < earliest {
			earliest = delay
		}
	}
	if !q.state.IdleListRetryUntil.IsZero() && q.hasHeldIdleListingLocked() {
		if delay := q.state.IdleListRetryUntil.Sub(now); delay > 0 && (earliest == 0 || delay < earliest) {
			earliest = delay
		}
	}
	return earliest
}
