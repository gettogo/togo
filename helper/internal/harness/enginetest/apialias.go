package enginetest

import "github.com/gettogo/togo/helper/internal/harness/fakeapi"

// The fake servers of the agents that serve their chat over HTTP live in
// fakeapi, a package without a testing dependency, so that a program (the app
// end-to-end stand-in) can run them too. These names keep the rig's own.

// APIServer is the fake local HTTP server of an agent.
type APIServer = fakeapi.APIServer

// APICall is one request the helper made to an APIServer.
type APICall = fakeapi.APICall

// IsAPIAgent reports an agent the rig serves through an APIServer.
func IsAPIAgent(agent string) bool { return fakeapi.IsAPIAgent(agent) }

func newAPIServer(agent, home string) *APIServer { return fakeapi.New(agent, home) }

func fileSize(path string) int64 { return fakeapi.FileSize(path) }

func readLines(path string, off int64) ([][]byte, int64) { return fakeapi.ReadLines(path, off) }
