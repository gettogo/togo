package local

import "github.com/gettogo/togo/helper/internal/approval"

// answerTo answers question item target as the engine does, from the
// workspace or from version 1.
func answerTo(apr *approval.Store, target string, prompts []string, answers map[string]string, workspace bool) {
	apr.AnswerQuestionFor(sid, target, prompts, answers, workspace)
}
