//go:build !linux

package agy

import "time"

func platformIsLive(_ string, _ string, lastActivity, now time.Time) bool {
	return isLiveByActivity(lastActivity, now)
}
