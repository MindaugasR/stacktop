package core

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

// DefaultDetectTimeout is the total time budget for all detectors (SPEC §4).
const DefaultDetectTimeout = 500 * time.Millisecond

// DetectResult is one module's detection outcome.
type DetectResult struct {
	Module    string
	Detection module.Detection
	TimedOut  bool
	Err       error // a panic inside Detect, converted to an error
}

// RunDetectors runs every module's Detect in parallel. All detectors share one
// deadline; a module that has not answered by then is reported as TimedOut and
// not Found. Results are in the registry's module order.
func RunDetectors(ctx context.Context, reg *Registry, env module.DetectEnv, timeout time.Duration) []DetectResult {
	if timeout <= 0 {
		timeout = DefaultDetectTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	mods := reg.Modules()
	results := make([]DetectResult, len(mods))
	var wg sync.WaitGroup
	for i, m := range mods {
		results[i].Module = m.Name()
		wg.Add(1)
		go func() {
			defer wg.Done()
			type out struct {
				d   module.Detection
				err error
			}
			ch := make(chan out, 1) // buffered: a late detector never leaks blocked
			go func() {
				defer func() {
					if p := recover(); p != nil {
						ch <- out{err: fmt.Errorf("detect panic: %v", p)}
					}
				}()
				ch <- out{d: m.Detect(ctx, env)}
			}()
			select {
			case o := <-ch:
				results[i].Detection, results[i].Err = o.d, o.err
			case <-ctx.Done():
				results[i].TimedOut = true
			}
		}()
	}
	wg.Wait()
	return results
}
