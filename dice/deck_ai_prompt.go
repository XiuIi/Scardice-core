package dice

import _ "embed"

//go:embed deck_ai_prompt_v1.md
var deckAIPromptV1 string

const DeckAIPromptVersion = "deck-ai-prompt-v1"

func DeckAIPromptText() string {
	return deckAIPromptV1
}
