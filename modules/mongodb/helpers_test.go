package mongodb

import (
	"sync"
	"testing"
	"time"

	"github.com/MindaugasR/stacktop/pkg/module"
)

type recorder struct {
	mu       sync.Mutex
	emits    map[string][]module.WidgetData
	statuses []module.ModuleStatus
}

func newRecorder() *recorder { return &recorder{emits: map[string][]module.WidgetData{}} }
func (r *recorder) Emit(id string, d module.WidgetData) {
	r.mu.Lock()
	r.emits[id] = append(r.emits[id], d)
	r.mu.Unlock()
}
func (r *recorder) Status(s module.ModuleStatus) {
	r.mu.Lock()
	r.statuses = append(r.statuses, s)
	r.mu.Unlock()
}
func (*recorder) Control(string, string, module.ControlState) {}
func (*recorder) Clear(string)                                {}
func (r *recorder) last(id string) module.WidgetData {
	r.mu.Lock()
	defer r.mu.Unlock()
	if l := r.emits[id]; len(l) > 0 {
		return l[len(l)-1]
	}
	return nil
}

// waitFor polls until f is true.
func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if f() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
