package seo

import "testing"

// IsolatePublishers empties the publisher and node registries for the test and restores it when the test ends, so contributors a
// test registers neither depend on the order of tests nor reach other tests' JSON-LD.
func IsolatePublishers(t *testing.T) {
	t.Helper()
	contribMu.Lock()
	saved, savedNodes := publishers, nodeFuncs
	publishers, nodeFuncs = nil, nil
	contribMu.Unlock()
	t.Cleanup(func() {
		contribMu.Lock()
		publishers, nodeFuncs = saved, savedNodes
		contribMu.Unlock()
	})
}
