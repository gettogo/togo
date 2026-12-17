package preview

// ProjectNames are the disposable project folders every preview sandbox
// carries: the same four names the desktop sample's projects use, so a
// preview and the sample window talk about the same world.
var ProjectNames = []string{"atlas", "harbor", "ledger", "meadow"}

// DefaultJobs is the twenty-job seeding plan: the hand-written stories,
// three agents (pi, omp and opencode) across the four projects, with
// the four demo states among them - one desk sitting on an unanswered
// question, one history long enough to need scrolling, one run that
// ended in error and one that was interrupted. Each job gets its own
// folder under its project, because a pi desk's behavior comes from a
// file in its folder and two desks in one folder would fight over it.
// The jobs and the stories are one table - same order, same count -
// kept true by a test.
func DefaultJobs() []Job {
	jobs := make([]Job, 0, len(Stories))
	for _, st := range Stories {
		jobs = append(jobs, Job{
			Agent: st.Agent, Project: st.Project,
			Turns: len(st.Turns), Special: st.Special,
		})
	}
	return jobs
}

// validSpecial reports whether s names one of the demo states:
// "question" (the desk waits on an unanswered prompt), "long" (a history
// built to fill screens), "failed" (a turn that ended in error) and
// "stopped" (a turn cut short by the user). "" is an ordinary finished
// conversation.
func validSpecial(s string) bool {
	switch s {
	case "", "question", "long", "failed", "stopped":
		return true
	}
	return false
}
