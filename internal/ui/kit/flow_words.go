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
	"Start":          locales.Messages.FlowWordStart,
	"Done":           locales.Messages.FlowWordDone,
	"Plan":           locales.Messages.FlowWordPlan,
	"You agree":      locales.Messages.FlowWordYouAgree,
	"Build":          locales.Messages.FlowWordBuild,
	"Check":          locales.Messages.FlowWordCheck,
	"Review":         locales.Messages.FlowWordReview,
	"Look":           locales.Messages.FlowWordLook,
	"Both":           locales.Messages.FlowWordBoth,
	"You accept":     locales.Messages.FlowWordYouAccept,
	"Merge":          locales.Messages.FlowWordMerge,
	"Questions":      locales.Messages.FlowWordQuestions,
	"Look into it":   locales.Messages.FlowWordLookInto,
	"Verify":         locales.Messages.FlowWordVerify,
	"Outline":        locales.Messages.FlowWordOutline,
	"Write":          locales.Messages.FlowWordWrite,
	"Read":           locales.Messages.FlowWordRead,
	"Collect":        locales.Messages.FlowWordCollect,
	"Put together":   locales.Messages.FlowWordPutTogether,
	"Send":           locales.Messages.FlowWordSend,
	"Development":    locales.Messages.FlowWordDevelopment,
	"Small fix":      locales.Messages.FlowWordSmallFix,
	"Research":       locales.Messages.FlowWordResearch,
	"Writing":        locales.Messages.FlowWordWriting,
	"Regular report": locales.Messages.FlowWordReport,
	FlowNewNodeName:  locales.Messages.FlowWordNewNode,
	FlowNewName:      locales.Messages.FlowWordNewWorkflow,
	FlowNewJoinName:  locales.Messages.FlowWordAllDone,

	FlowNewBranchName: locales.Messages.FlowWordWhichWay,
	FlowNewBranchYes:  locales.Messages.FlowAnswerYes,
	FlowNewBranchElse: locales.Messages.FlowWordOtherwise,
	FlowNewScriptName: locales.Messages.FlowKindScript,

	"Plan, build, check, review, and merge, with your yes to the plan and to the result.": locales.Messages.FlowAboutDevelopment,
	"Build, check, and merge when you accept it.":                                         locales.Messages.FlowAboutSmallFix,
	"Questions, answers with their sources, and a second session that checks the claims.": locales.Messages.FlowAboutResearch,
	"Outline, text, and a second session that reads it.":                                  locales.Messages.FlowAboutWriting,
	"Collect, put together, verify, and send.":                                            locales.Messages.FlowAboutReport,

	"Every item of the plan is done": locales.Messages.FlowFactItemsDone,
	"Something was changed":          locales.Messages.FlowFactSomethingChanged,
	"Files of the interface changed": locales.Messages.FlowFactInterfaceChanged,
	"The plan itself is wrong":       locales.Messages.FlowWhyPlanWrong,

	"Is this the plan?":        locales.Messages.FlowAskPlan,
	"Is this what you wanted?": locales.Messages.FlowAskWanted,
	"Are these the questions?": locales.Messages.FlowAskQuestions,
	"Does this answer it?":     locales.Messages.FlowAskAnswers,
	"Is this the outline?":     locales.Messages.FlowAskOutline,
	"Is the text good?":        locales.Messages.FlowAskText,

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
