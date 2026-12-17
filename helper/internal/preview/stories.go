package preview

// The stories are hand-written, not generated: they mirror the sample
// stories the desktop window shows (apps/desktop/src/data/sample-stories*.ts
// on the app branch), so the window and a real helper preview tell the
// same story about the same four invented projects - atlas, harbor,
// ledger, meadow - with the same job titles where they fit. Times are
// minutes before the preview starts: fresh work minutes back, finished
// work hours or days back, like a real desk.
//
// SeedTurn is one finished turn of a story: what the user asked and what
// the agent ended the turn with. Tools counts generic tool calls between
// them; the words that matter are the prompt and the reply.
type SeedTurn struct {
	Prompt string
	Reply  string
	Tools  int
}

// JobStory is one row of the twenty: the agent, the project, a title,
// optional demo state, when its first prompt landed and how long the
// whole conversation took, and the turns it is made of.
type JobStory struct {
	Agent   string
	Project string
	Title   string
	Special string // "", "question", "long", "failed" or "stopped"
	Began   int    // minutes before the preview starts
	Ran     int    // minutes the conversation spans
	Turns   []SeedTurn
}

// The long row's earlier passages: plain questions and answers about a
// queue worker, repeated into a scroll-deep history, like the desktop
// sample's PASSAGES.
var Passages = [][2]string{
	{"Why does the worker log 'lease lost' twice?", "The lease is renewed and released in the same tick. The second line is the release, and it is harmless."},
	{"Can jobs run out of order?", "Only across queues. Within one queue they start in order, but a retry can finish after a later job."},
	{"What is the backoff now?", "Doubling from 2 seconds, capped at 5 minutes, with up to 10% jitter."},
	{"Where do failed jobs go?", "After the last retry they move to the dead queue, which keeps them for 14 days."},
	{"Is the dead queue ever replayed on its own?", "No. Only the replay command moves jobs back, and it asks for a queue name."},
	{"How many workers run in production?", "Eight per region. Each takes up to four jobs at once."},
	{"Why did the batch from Tuesday take an hour?", "Three jobs waited on a lock held by a stuck export. The lock timed out after 50 minutes."},
	{"Does a restart lose jobs?", "No. Claimed jobs go back to the queue when their lease expires, after at most 30 seconds."},
}

// Stories are the twenty rows in seating order. The four named states
// sit among ordinary finished conversations, as on a real desk.
// The question row leads the table: `up --jobs 1` seats the first row,
// and one waiting question is the board's first goal, so the first row
// must be it.
var Stories = []JobStory{
	{Agent: "pi", Project: "harbor", Title: "Clean up the old feature flags", Special: "question", Began: 5, Ran: 0, Turns: nil},
	// atlas
	{Agent: "pi", Project: "atlas", Title: "Rename the settings keys to the new scheme", Began: 1570, Ran: 6, Turns: []SeedTurn{
		{Prompt: "Rename the settings keys from snake_case to dotted names. Old files must keep working.", Tools: 2,
			Reply: "Renamed 9 keys. Old names are read once and saved under the new ones."},
	}},
	{Agent: "omp", Project: "atlas", Title: "Add paging to the customer list", Began: 190, Ran: 11, Turns: []SeedTurn{
		{Prompt: "The customer list loads all 40,000 rows at once. Add paging.", Tools: 2,
			Reply: "Done. /customers returns 50 rows and a next cursor, ?offset still works and answers with the cursor form, and the list loads the next page near the bottom."},
	}},
	{Agent: "omp", Project: "atlas", Title: "Find where the retry counter resets", Began: 9, Ran: 4, Turns: []SeedTurn{
		{Prompt: "The retry counter sometimes starts at zero again in the middle of a run. Find where.", Tools: 2,
			Reply: "Two places set it to zero: claiming a job, and drain(). drain() runs whenever the queue looks empty, and a job waiting out its backoff is not in the queue at that moment."},
	}},
	{Agent: "opencode", Project: "atlas", Title: "Make the invoice totals round the same way everywhere", Began: 6, Ran: 3, Turns: []SeedTurn{
		{Prompt: "Invoice totals on the PDF and in the API differ by a cent now and then. Make them round the same way everywhere.", Tools: 4,
			Reply: "All three places now call roundMoney, which works in whole cents. I added cases for 1.005, negative credit notes and the three-decimal currencies, and the billing suite passes with coverage unchanged."},
	}},
	{Agent: "opencode", Project: "atlas", Title: "Explain why the nightly export takes twice as long", Began: 4, Ran: 2, Turns: []SeedTurn{
		{Prompt: "The nightly export went from 20 to 40 minutes last week. Find out why. Don't change anything yet.", Tools: 2,
			Reply: "Since 7d02f18 each row is formatted twice: once to measure the column widths and once to write it. That is 1.2 million extra format calls a night. Measuring from the first thousand rows and writing in one pass brings it back to about 20 minutes."},
	}},
	// harbor
	{Agent: "omp", Project: "harbor", Title: "Split the upload handler into smaller steps", Special: "long", Began: 7, Ran: 6, Turns: nil},
	{Agent: "opencode", Project: "harbor", Title: "Pick a branch for the release notes", Began: 3, Ran: 2, Turns: []SeedTurn{
		{Prompt: "Write the release notes for 2.4 and commit them on the right branch.", Tools: 1,
			Reply: "I checked the remote: main, next and release-2.4. The notes describe work that is only on release-2.4, so I committed them there and left main alone."},
	}},
	{Agent: "pi", Project: "harbor", Title: "Draft the migration checklist", Began: 130, Ran: 5, Turns: []SeedTurn{
		{Prompt: "Draft a checklist for moving uploads to the new bucket.", Tools: 0,
			Reply: "Here is a first version: freeze new uploads for the move window, copy objects with checksums and keep a failure list, point reads at the new bucket while writes stay, compare counts per day folder, switch writes and keep the old bucket read-only for a week, then remove it after sign-off. The longest step is the copy, about four hours for 1.3 TB."},
	}},
	{Agent: "opencode", Project: "harbor", Title: "Speed up the search index rebuild", Began: 54, Ran: 14, Turns: []SeedTurn{
		{Prompt: "The search index rebuild takes 9 minutes. Make it faster.", Tools: 2,
			Reply: "Inserts now go in batches of 500 and the index is built after loading, not during. That is down to 3 minutes 40 seconds. Two resume tests still fail on the checkpoint naming, so the batching is merged and those stay open."},
	}},
	// ledger
	{Agent: "pi", Project: "ledger", Title: "Write tests for the date parser", Began: 310, Ran: 8, Turns: []SeedTurn{
		{Prompt: "Add tests for parseDate: time zones, leap days, bad input.", Tools: 2,
			Reply: "27 tests. One found a bug: 2028-02-29T24:00 was accepted. Fixed in parse.ts."},
	}},
	{Agent: "omp", Project: "ledger", Title: "Update the onboarding copy", Began: 6, Ran: 3, Turns: []SeedTurn{
		{Prompt: "Rewrite the onboarding screens. Keep every screen to two sentences.", Tools: 1,
			Reply: "Four of five screens are done. The last one greets people who skipped setup; it now points them at the import page in two sentences."},
	}},
	{Agent: "opencode", Project: "ledger", Title: "Tidy the error messages in the form", Special: "stopped", Began: 1480, Ran: 9, Turns: []SeedTurn{
		{Prompt: "Make the form errors say what to fix, not what went wrong.", Tools: 1,
			Reply: "Changed 18 messages. 'Invalid value' is now 'Enter a date like 2026-12-31'."},
	}},
	{Agent: "omp", Project: "ledger", Title: "Check the rate limiter under load", Began: 2950, Ran: 22, Turns: []SeedTurn{
		{Prompt: "Run the load script against the rate limiter and tell me where it breaks.", Tools: 1,
			Reply: "It holds at 1,500 requests a second. At 2,000 the p99 jumps from 12 ms to 340 ms, and the lock around the bucket map is the hot spot."},
	}},
	{Agent: "opencode", Project: "ledger", Title: "Answer the setup questions", Began: 2, Ran: 1, Turns: []SeedTurn{
		{Prompt: "Set up the ledger service on this machine.", Tools: 1,
			Reply: "Setup ran with port 5433, sample data loaded and admin set to ops@example.com. The service answers on :5433 and the first sync finished clean."},
	}},
	// meadow
	{Agent: "pi", Project: "meadow", Title: "Cache the weather tiles", Began: 1830, Ran: 5, Turns: []SeedTurn{
		{Prompt: "Cache weather tiles for ten minutes.", Tools: 1,
			Reply: "Cached for ten minutes, keyed by zoom, x, y and the hour."},
	}},
	{Agent: "opencode", Project: "meadow", Title: "Sort the map markers by distance", Began: 4400, Ran: 7, Turns: []SeedTurn{
		{Prompt: "Sort the side list by distance from the map center.", Tools: 1,
			Reply: "Sorted by great-circle distance from the center. It re-sorts when panning ends, not on every frame."},
	}},
	{Agent: "omp", Project: "meadow", Title: "Reduce the bundle size of the editor", Special: "failed", Began: 430, Ran: 12, Turns: []SeedTurn{
		{Prompt: "The editor bundle is 1.8 MB. Get it under 1 MB.", Tools: 2,
			Reply: "The toolbar now loads on demand, which takes 300 KB off. I stopped because the build fails: index.ts still imports Toolbar from core after the move, and the plugins import it from core too."},
	}},
	{Agent: "omp", Project: "meadow", Title: "Add keyboard shortcuts to the list view", Began: 545, Ran: 6, Turns: []SeedTurn{
		{Prompt: "Add j and k to move and Enter to open in the list view.", Tools: 1,
			Reply: "j and k move, Enter opens, Escape goes back. They are off while a text field has focus."},
	}},
	{Agent: "pi", Project: "meadow", Title: "Fix the dark mode contrast in charts", Began: 250, Ran: 6, Turns: []SeedTurn{
		{Prompt: "Chart labels are hard to read in dark mode.", Tools: 2,
			Reply: "The labels were #6b7280 on #111827, a contrast of 3.9 to 1. They are #9ca3af now, 7.1 to 1. Grid lines stay dim so the labels stand out."},
	}},
}
