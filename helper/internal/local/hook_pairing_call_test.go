package local

import "github.com/gettogo/togo/helper/internal/approval"

// answerTo answers question item target as the engine does, from the
// workspace or from version 1; answers name each question's choice.
func answerTo(apr *approval.Store, target string, prompts []string, answers map[string]string, workspace bool) {
	choices := make([]string, len(prompts))
	for i, p := range prompts {
		choices[i] = answers[p]
	}
	answerList(apr, target, prompts, choices, workspace)
}

// answerList is answerTo with the choices in the order of the questions.
func answerList(apr *approval.Store, target string, prompts, choices []string, workspace bool) {
	apr.AnswerQuestionFor(sid, target, prompts, choices, workspace)
}
