// Package standin is a stand-in for a coding agent, run as a real program in
// a real tmux pane so a test can drive the Togo helper end to end without a
// model. It is test tooling and is never part of a release.
//
// One binary serves under several agent names (argv[0]). As omp it prints a
// version the adapter accepts, draws the input line the adapter's pattern
// reads, takes typed and pasted lines from its terminal, and writes session
// records through sessiongen, in the format the omp adapter reads, under its
// own HOME. What it answers is scripted by the prompt text (see ParsePrompt).
package standin
