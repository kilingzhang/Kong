// Package promptref defines the wire delimiters of references embedded in user prompts.
package promptref

const (
	SessionOpen              = "<session_reference>"
	SessionClose             = "</session_reference>"
	AssistantQuoteHrefPrefix = "kong-citation://v1/"
	AssistantQuoteOpen       = "[Assistant quote](" + AssistantQuoteHrefPrefix
	AssistantCitationsTag    = "assistant_citations"
	AssistantCitationsOpen   = "\n\n<" + AssistantCitationsTag + ">\n"
	AssistantCitationsClose  = "</" + AssistantCitationsTag + ">"
)
