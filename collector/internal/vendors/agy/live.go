package agy

import "time"

const liveActivityWindow = 2 * time.Minute

func isLive(root, id string, lastActivity, now time.Time) bool {
	if root == "" || !isSafeID(id) {
		return false
	}
	return platformIsLive(root, id, lastActivity, now)
}

func isLiveByActivity(lastActivity, now time.Time) bool {
	if lastActivity.IsZero() || now.IsZero() {
		return false
	}
	age := now.Sub(lastActivity)
	return age >= -liveActivityWindow && age <= liveActivityWindow
}
