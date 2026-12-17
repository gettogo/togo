package preview

// ProjectNames are the disposable project folders every preview sandbox
// carries; jobs spread across them so one preview shows several projects.
var ProjectNames = []string{"alpha", "bravo", "charlie", "delta", "echo"}

// DefaultJobs is the twenty-job seeding plan: ten pi sessions and ten
// omp sessions over the five projects. Four of them are the demo's named
// states - one pi desk sitting on an unanswered question, one pi history
// long enough to need scrolling, one pi run that ended in error and one
// that was interrupted; the rest are ordinary worked conversations.
func DefaultJobs() []Job {
	jobs := []Job{
		{Agent: "pi", Project: "alpha", Special: "question"},
		{Agent: "pi", Project: "alpha", Special: "long"},
		{Agent: "pi", Project: "bravo", Special: "failed"},
		{Agent: "pi", Project: "bravo", Special: "stopped"},
	}
	plain := 0
	for _, project := range ProjectNames {
		for _, agent := range []string{"pi", "omp"} {
			n := 2
			if agent == "omp" {
				n = 2
			}
			for i := 0; i < n && plain < 16; i++ {
				if agent == "pi" && plain >= 6 {
					break
				}
				jobs = append(jobs, Job{Agent: agent, Project: project,
					Turns: 2 + (plain % 4)})
				plain++
			}
		}
	}
	return jobs
}

// Special names the four demo states: "question" (the desk waits on an
// unanswered prompt), "long" (a history built to fill screens),
// "failed" (a turn that ended in error) and "stopped" (a turn cut short
// by the user). "" is an ordinary finished conversation.
func validSpecial(s string) bool {
	switch s {
	case "", "question", "long", "failed", "stopped":
		return true
	}
	return false
}
