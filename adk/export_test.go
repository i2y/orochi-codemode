package adk

// TestHookSession lets the tests see the Session of each invocation.
var TestHookSession = &testHookSession

// OpenRuns returns the number of the invocations of ts whose Session is open.
func OpenRuns(ts *Toolset) int {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return len(ts.runs)
}

// Open and Release start and end a run of the invocation id, as the Plugin of
// ts does.
func Open(ts *Toolset, id string) error { return ts.open(id) }
func Release(ts *Toolset, id string)    { ts.release(id) }
