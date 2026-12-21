package public

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestCLIOnboardingPollThrottle(t *testing.T) {
	l := &cliPollLimiter{entries: map[string]*cliPollEntry{}}
	now := time.Now()

	assert.False(t, l.throttle("a", now), "first poll is allowed")
	l.pending("a", now)
	assert.True(t, l.throttle("a", now.Add(time.Second)), "early poll is throttled")
	assert.False(t, l.throttle("b", now.Add(time.Second)), "other clients are unaffected")
	assert.False(t, l.throttle("a", now.Add(time.Minute)), "poll after the backoff is allowed")
}
