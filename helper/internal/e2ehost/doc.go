// Package e2ehost stages a private Togo helper and serves SSH for it, so a
// test client such as the iOS app on a simulator can talk to a real helper.
//
// It is test tooling. Everything it runs gets a staged environment (its own
// HOME, TOGO_HOME, tmux label and tmux socket directory), and a guard refuses
// to start when that environment could reach the user's real helper.
package e2ehost
