package dice

import _ "embed"

//go:embed deck_ai_prompt_v2.md
var deckAIPromptV2 string

const DeckAIPromptVersion = "deck-ai-prompt-v2"

func DeckAIPromptText() string {
	return deckAIPromptV2
}
