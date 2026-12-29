package kit

import "kong/locales"

// The names Kong gives to what the user makes new on a canvas. Like every
// text of Kong's they are kept in English and shown in the app's language
// while nobody changed them.
const (
	FlowNewName     = "New Workflow"
	FlowNewNodeName = "New node"
	FlowNewJoinName = "All done"
	// A new Branch and its two ways, and a new Script node.
	FlowNewBranchName = "Which way"
	FlowNewBranchYes  = "Yes"
	FlowNewBranchElse = "Otherwise"
	FlowNewScriptName = "Script"
)

// flowWords are the texts of the Workflows that come with Kong, as they are
// kept: in English, which is what the agents read. A text that is still the
// one Kong wrote is shown in the app's language; one the user changed is
// theirs and shown as it is.
var flowWords = map[string]func(locales.Messages) string{
	"Start":                  locales.Messages.FlowWordStart,
	"Done":                   locales.Messages.FlowWordDone,
	"Plan":                   locales.Messages.FlowWordPlan,
	"You agree":              locales.Messages.FlowWordYouAgree,
	"Build":                  locales.Messages.FlowWordBuild,
	"Check":                  locales.Messages.FlowWordCheck,
	"Review":                 locales.Messages.FlowWordReview,
	"Look":                   locales.Messages.FlowWordLook,
	"Both":                   locales.Messages.FlowWordBoth,
	"You accept":             locales.Messages.FlowWordYouAccept,
	"Merge":                  locales.Messages.FlowWordMerge,
	"Questions":              locales.Messages.FlowWordQuestions,
	"Look into it":           locales.Messages.FlowWordLookInto,
	"Verify":                 locales.Messages.FlowWordVerify,
	"Outline":                locales.Messages.FlowWordOutline,
	"Write":                  locales.Messages.FlowWordWrite,
	"Read":                   locales.Messages.FlowWordRead,
	"Collect":                locales.Messages.FlowWordCollect,
	"Put together":           locales.Messages.FlowWordPutTogether,
	"Send":                   locales.Messages.FlowWordSend,
	"Development":            locales.Messages.FlowWordDevelopment,
	"Small fix":              locales.Messages.FlowWordSmallFix,
	"Research":               locales.Messages.FlowWordResearch,
	"Writing":                locales.Messages.FlowWordWriting,
	"Regular report":         locales.Messages.FlowWordReport,
	"Code review":            locales.Messages.FlowWordCodeReview,
	"Take in the change":     locales.Messages.FlowWordTakeIn,
	"Read it through":        locales.Messages.FlowWordReadThrough,
	"Against what was asked": locales.Messages.FlowWordAgainst,
	"Safety":                 locales.Messages.FlowWordSafety,
	"All read":               locales.Messages.FlowWordAllRead,
	"Try to disprove":        locales.Messages.FlowWordDisprove,
	"You decide":             locales.Messages.FlowWordYouDecide,
	"Fix":                    locales.Messages.FlowWordFix,
	"Check the fixes":        locales.Messages.FlowWordCheckFixes,
	"Bring it back":          locales.Messages.FlowWordBringBack,
	"Post comments":          locales.Messages.FlowWordPostComments,
	"Nothing to fix":         locales.Messages.FlowWordNothingToFix,
	"Reviewed":               locales.Messages.FlowWordReviewed,
	"Fix these":              locales.Messages.FlowExitFixThese,
	"Post as comments":       locales.Messages.FlowExitPost,
	"That is all":            locales.Messages.FlowExitThatIsAll,
	FlowNewNodeName:          locales.Messages.FlowWordNewNode,
	FlowNewName:              locales.Messages.FlowWordNewWorkflow,
	FlowNewJoinName:          locales.Messages.FlowWordAllDone,

	FlowNewBranchName: locales.Messages.FlowWordWhichWay,
	FlowNewBranchYes:  locales.Messages.FlowAnswerYes,
	FlowNewBranchElse: locales.Messages.FlowWordOtherwise,
	FlowNewScriptName: locales.Messages.FlowKindScript,

	"Plan, build, check, review, and merge, with your yes to the plan and to the result.": locales.Messages.FlowAboutDevelopment,
	"Build, check, and merge when you accept it.":                                         locales.Messages.FlowAboutSmallFix,
	"Questions, answers with their sources, and a second session that checks the claims.": locales.Messages.FlowAboutResearch,
	"Outline, text, and a second session that reads it.":                                  locales.Messages.FlowAboutWriting,
	"Collect, put together, verify, and send.":                                            locales.Messages.FlowAboutReport,

	"Several sessions read a change, another tries to disprove what they found, and you decide what is fixed or posted.": locales.Messages.FlowAboutCodeReview,

	"Every item of the plan is done": locales.Messages.FlowFactItemsDone,
	"Something was changed":          locales.Messages.FlowFactSomethingChanged,
	"Files of the interface changed": locales.Messages.FlowFactInterfaceChanged,
	"The plan itself is wrong":       locales.Messages.FlowWhyPlanWrong,

	"Is this the plan?":               locales.Messages.FlowAskPlan,
	"Is this what you wanted?":        locales.Messages.FlowAskWanted,
	"Which of these should be fixed?": locales.Messages.FlowAskWhichToFix,
	"Are these the questions?":        locales.Messages.FlowAskQuestions,
	"Does this answer it?":            locales.Messages.FlowAskAnswers,
	"Is this the outline?":            locales.Messages.FlowAskOutline,
	"Is the text good?":               locales.Messages.FlowAskText,

	"Read what is wanted and the code it touches. Write the plan as a short list of items, and for each item say how it will be proven: a command that has to pass, or something to look at. Fit the nodes of this run to the work: add the commands to Check, and leave out what this piece of work does not need.": locales.Messages.FlowWorkPlan,
	"Do the items of the plan, one after another, and tick each when it is done. When the plan cannot work as it is, say so instead of working around it.":                                                                                                                                                           locales.Messages.FlowWorkBuild,
	"Judge the change against what was agreed: does it do what was wanted, is something broken, was each item proven? Change nothing.":                                                                                                                                                                               locales.Messages.FlowWorkReview,
	"Run the interface this change touches and look at it as its user would. Say what is wrong, with a picture.":                                                                                                                                                                                                     locales.Messages.FlowWorkLook,
	"Merge the change into the project's branch, and deploy it where the project says how.":                                                                                                                                                                                                                          locales.Messages.FlowWorkMergeDeploy,
	"Make the change. Say in a few lines what you changed and how you made sure of it.":                                                                                                                                                                                                                              locales.Messages.FlowWorkSmallBuild,
	"Merge the change into the project's branch.": locales.Messages.FlowWorkMerge,
	"Turn what is wanted into the questions that have to be answered, and say for each what would count as an answer.":                         locales.Messages.FlowWorkQuestions,
	"Answer the questions. Give the source of every claim: a file and line, a link, a command and what it printed.":                            locales.Messages.FlowWorkLookInto,
	"Check every claim against the source it names. A claim without a source, or one its source does not carry, is a finding. Change nothing.": locales.Messages.FlowWorkVerifyClaims,
	"Write the outline: who reads it, what they should know afterwards, and the parts in order.":                                               locales.Messages.FlowWorkOutline,
	"Write the text along the outline.": locales.Messages.FlowWorkWrite,
	"Read the text as its reader would. What is unclear, wrong, or missing against the outline is a finding; what is a matter of taste is a remark. Change nothing.": locales.Messages.FlowWorkRead,
	"Collect what the report needs from its sources, each with where it came from.":                                                                                  locales.Messages.FlowWorkCollect,
	"Put the report together from what was collected.":                                                                                                               locales.Messages.FlowWorkCompose,
	"Check every number and claim of the report against what was collected. Change nothing.":                                                                         locales.Messages.FlowWorkVerifyReport,
	"Send the report to whom it is for.":                                                                                                                             locales.Messages.FlowWorkSend,
	"Find out what is to be reviewed: the pull or merge request, the branch or the commits that were named, else what is not committed yet. Bring it into the run's folder and change nothing else. Say which files changed, what the change is for, which written rules of the project apply to it, and where it is risky. Fit the nodes of this run to it: leave out the readers it does not need, add one for what needs a special look, and add the project's own commands to Check. When there is nothing to review, say so.": locales.Messages.FlowWorkTakeIn,
	"Read every changed file, and for each change say what it does differently now. Then search who relies on that: the callers, the other side of a format, what has to be undone or cleaned up. A finding names what sets it off and what goes wrong, and this change brought it in. Do not stop at the first one. No style, nothing a linter says, no could or might. Finding nothing is a good answer. Name the files you read and those you did not. Change nothing.":                                                         locales.Messages.FlowWorkReadThrough,
	"Does the change do what was asked for, all of it and nothing beside it? Does it keep the written rules of the project, and does a test or a try prove what is new? Each finding names the request or the rule it rests on. Change nothing.":                                                                                                                                                                                                                                                                                   locales.Messages.FlowWorkAgainst,
	"Look for what an attacker or an accident could do with this change: who may do what, input from outside, secrets, money, data that is lost or mixed up, work that runs twice or at the same time. Each finding tells how it happens in this project. More caution for its own sake is no finding. Change nothing.":                                                                                                                                                                                                            locales.Messages.FlowWorkSafety,
	"You found none of these. Take each finding and try to prove it wrong in the code: can it be reached, does something else prevent it, is it meant to be so, was it there before? Put together what is the same. Drop one only with the line that disproves it, and say which you dropped and why. What you can neither prove nor disprove stays and is unsure. The worst comes first, and what should not hold the change up is a remark. Change nothing.":                                                                     locales.Messages.FlowWorkDisprove,
	"Settle the findings the user chose, one after another. Look at each in the code first: when it is wrong after all, say so with the reason and change nothing for it. Prove each with a test or a try. Change nothing else.":                                                                                                                                                                                                                                                                                                   locales.Messages.FlowWorkFix,
	"Is every finding that was to be fixed settled, and did a fix break something else? Look only at those findings and at what changed since. Change nothing.":                                                                                                                                                                                                                                                                                                                                                                    locales.Messages.FlowWorkCheckFixes,
	"Take the fixes to where the change came from: the branch of the request, or the user's own folder when it was not committed. Merge nothing.":                                                                                                                                                                                                                                                                                                                                                                                  locales.Messages.FlowWorkBringBack,
	"Post the findings the user chose on the pull or merge request, one comment each, at its line, with what goes wrong and when. No praise and no summary. Where a comment already says the same, add none.":                                                                                                                                                                                                                                                                                                                      locales.Messages.FlowWorkPostComments,
}

// FlowWord shows a text of a Workflow: in the app's language when Kong wrote
// it, as it is when somebody else did. The names of a run, of its nodes, and
// of its ends are such texts wherever the app shows them.
func FlowWord(tx locales.Messages, s string) string {
	if word, ok := flowWords[s]; ok {
		return word(tx)
	}
	return s
}
