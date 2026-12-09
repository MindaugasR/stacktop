package services

import "time"

// RealClock is the wall clock.
type RealClock struct{}

// Now implements module.Clock.
func (RealClock) Now() time.Time { return time.Now() }

// FakeClock is a manually advanced clock for tests.
type FakeClock struct{ T time.Time }

// Now implements module.Clock.
func (c *FakeClock) Now() time.Time { return c.T }

// Advance moves the clock forward.
func (c *FakeClock) Advance(d time.Duration) { c.T = c.T.Add(d) }
