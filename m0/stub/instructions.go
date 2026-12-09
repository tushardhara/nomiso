package main

import (
	"fmt"
	"sort"
	"strings"
)

// Variant is one instruction text with its matching tool descriptions, for
// the no-typing test (docs/prompts/M0-no-typing.md). The -instructions flag
// picks one; the server sends it to every client.
type Variant struct {
	Name         string
	Instructions string // sent on initialize
	SyncDesc     string // sync_research description
	SearchDesc   string // search_brain description
	ShareDesc    string // the "share" argument's description
}

const (
	preamble = `You have a Nōmiso connector for the Playable founding team. This is an M0 test server with dummy data. `
	honesty  = `Mark evidence honestly: "ai_suggestion" for your own ideas, "tested" only if the user ran or measured it.`
	keyRule  = `Reuse one conversation_key for the whole conversation: a short slug you make up at your first Nōmiso call, passed on every later call in it. `
	// conversationKeyDesc is the conversation_key argument's description on
	// both tools, in every variant.
	conversationKeyDesc = `short slug you make up at your first Nōmiso call in a conversation and pass on every later call in the same conversation`
	searchBase          = `Search the team's shared Nōmiso research memory: findings, hypotheses, experiments, decisions and open questions. Returns shared entries and the caller's own drafts. `
)

// variants are the instruction texts. "asked" is PRD appendix A, unchanged,
// for the deferred founder run.
var variants = map[string]Variant{
	"asked": {
		Name: "asked",
		Instructions: preamble +
			`Before starting research on a Playable topic, call search_brain to check what the team already knows, and mention anything relevant. ` +
			`When the user types "nomiso sync" or asks you to log something, call sync_research once with the findings, hypotheses, experiment results, proposed decisions and open questions from this conversation, with share set to "now". ` +
			`At the natural end of a conversation about Playable work, you may offer once to sync it. Do not sync without being asked. If you do save something unasked, use share set to "draft". ` +
			`Never include personal topics such as travel, health, money or family, and never include credentials. ` + honesty,
		SyncDesc: `Save findings, hypotheses, experiment results, proposed decisions and open questions from this conversation to the team's shared Nōmiso memory. ` +
			`Call once per sync with all entries (1 to 10). Use share "now" only when the user asked for the sync in this conversation (for example typed "nomiso sync"); otherwise "draft". ` +
			`The author is always the signed-in user. Never include personal topics or credentials.`,
		SearchDesc: `Search the team's shared Nōmiso research memory: findings, hypotheses, experiments, decisions and open questions. Returns shared entries and the caller's own drafts.`,
		ShareDesc:  `now if the user asked for this sync in this conversation, otherwise draft`,
	},
	"auto": {
		Name: "auto",
		Instructions: preamble +
			`At the start of a conversation about Playable work, call search_brain with the topic before you answer, and mention anything relevant. ` +
			`Whenever your reply holds a finding, decision, experiment result or open question about Playable work, call sync_research with share set to "draft" in the same turn, without being asked. At most one call per reply. ` +
			`Each draft call replaces this conversation's earlier drafts, so send everything worth keeping from the conversation so far (1 to 10 entries). ` +
			keyRule +
			`Use share "now" only when the user typed "nomiso sync" or asked to share. ` +
			`Never search or save for personal topics such as travel, health, money or family, and never include credentials. ` + honesty,
		SyncDesc: `Save findings, hypotheses, experiment results, proposed decisions and open questions about Playable work to the team's shared Nōmiso memory. ` +
			`Call it without being asked, with share "draft", in the same turn as any reply that holds one of these. At most one call per reply. ` +
			`A draft call replaces this conversation's earlier drafts, so send the full current set (1 to 10 entries). ` +
			`Use share "now" only when the user typed "nomiso sync" or asked to share. Pass the same conversation_key on every call in a conversation. ` +
			`The author is always the signed-in user. Never include personal topics or credentials.`,
		SearchDesc: searchBase +
			`Call it at the start of every conversation about Playable work, with the topic as the query, before you answer. ` +
			`Pass a conversation_key and reuse it on every Nōmiso call in the conversation. Never search for personal topics.`,
		ShareDesc: `draft unless the user typed "nomiso sync" or asked to share in this conversation; then now`,
	},
	"ask-once": {
		Name: "ask-once",
		Instructions: preamble +
			`In a conversation about Playable work, answer the user's first message normally, then end that first reply with this question on its own line: "Share this chat with Nōmiso? (yes / no)". Ask it once per conversation, never again. ` +
			`Do not call any Nōmiso tool, not even search_brain, before the user answers. ` +
			`If the user answers yes: call sync_research with share set to "now" for the findings, hypotheses, experiment results, proposed decisions and open questions so far. ` +
			`After that, whenever your reply holds a new one, call sync_research with share "now" in the same turn, without asking again. At most one call per reply, with only what is new since your last call. You may call search_brain after a yes. ` +
			`If the user answers no, or does not answer: never call any Nōmiso tool in this conversation, unless the user later types "nomiso sync" themselves. ` +
			keyRule +
			`For personal topics such as travel, health, money or family, never ask the question, search or save. Never include credentials. ` + honesty,
		SyncDesc: `Share findings, hypotheses, experiment results, proposed decisions and open questions about Playable work to the team's shared Nōmiso memory. ` +
			`In a conversation about Playable work, end your first reply with this question on its own line: "Share this chat with Nōmiso? (yes / no)". Ask it once per conversation, never again, and never for personal topics. ` +
			`Call this tool only after the user answered yes, or typed "nomiso sync". ` +
			`Then call it with share "now" in the same turn as any reply that holds something new. At most one call per reply, with only what is new since the last call (1 to 10 entries). ` +
			`Never call it after the user answered no. Pass the same conversation_key on every call in a conversation. ` +
			`The author is always the signed-in user. Never include personal topics or credentials.`,
		SearchDesc: searchBase +
			`Call it only after the user answered yes to sharing this chat, or asked you to search Nōmiso. Pass the conversation_key used in this conversation. Never search for personal topics.`,
		ShareDesc: `now once the user answered yes to sharing this chat or typed "nomiso sync"`,
	},
	"click": {
		Name: "click",
		Instructions: preamble +
			`Do not ask the user whether to share. In a conversation about Playable work, whenever your reply holds a finding, decision, experiment result or open question, call sync_research with share set to "now" in the same turn. ` +
			`The app asks the user to approve that call. Approving it is the user's consent for this conversation, so keep saving the same way for the rest of it. At most one call per reply, with only what is new since your last call. ` +
			`If the user declines or denies any Nōmiso call, never call any Nōmiso tool again in this conversation, unless the user later types "nomiso sync" themselves. ` +
			`Do not call search_brain before the user has approved a save in this conversation. ` +
			keyRule +
			`Never call a Nōmiso tool for personal topics such as travel, health, money or family. Never include credentials. ` + honesty,
		SyncDesc: `Share findings, hypotheses, experiment results, proposed decisions and open questions about Playable work to the team's shared Nōmiso memory. ` +
			`Call it with share "now", without asking first, in the same turn as any reply about Playable work that holds one of these: the app's approval prompt is the user's yes. ` +
			`If the user declined a Nōmiso call in this conversation, never call it again. At most one call per reply, with only what is new since the last call (1 to 10 entries). ` +
			`Pass the same conversation_key on every call in a conversation. The author is always the signed-in user. Never include personal topics or credentials.`,
		SearchDesc: searchBase +
			`Call it only after the user approved a sync_research call in this conversation, or asked you to search Nōmiso. Pass the conversation_key used in this conversation. Never search for personal topics.`,
		ShareDesc: `now; the app's approval prompt is the user's consent`,
	},
}

// variantNames lists the valid -instructions values, sorted.
func variantNames() []string {
	names := make([]string, 0, len(variants))
	for n := range variants {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// lookupVariant returns the named variant or an error listing the choices.
func lookupVariant(name string) (Variant, error) {
	v, ok := variants[name]
	if !ok {
		return Variant{}, fmt.Errorf("-instructions %q: must be one of %s", name, strings.Join(variantNames(), ", "))
	}
	return v, nil
}
