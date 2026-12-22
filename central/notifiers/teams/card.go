package teams

import "encoding/json"

type webhookMessage struct {
	Type        string           `json:"type"`
	Attachments []cardAttachment `json:"attachments"`
}

type cardAttachment struct {
	ContentType string       `json:"contentType"`
	ContentURL  *string      `json:"contentUrl"`
	Content     adaptiveCard `json:"content"`
}

type adaptiveCard struct {
	Schema  string        `json:"$schema"`
	Type    string        `json:"type"`
	Version string        `json:"version"`
	Body    []cardElement `json:"body"`
}

type cardElement struct {
	Type    string    `json:"type"`
	Text    string    `json:"text,omitempty"`
	Weight  string    `json:"weight,omitempty"`
	Color   string    `json:"color,omitempty"`
	Wrap    bool      `json:"wrap,omitempty"`
	Facts   []fact    `json:"facts,omitempty"`
	Inlines []textRun `json:"inlines,omitempty"`
}

type textRun struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	FontType string `json:"fontType"`
}

func cardHeading(text string) cardElement {
	return cardElement{Type: "TextBlock", Text: text, Weight: "bolder", Wrap: true}
}

func marshalCard(body ...cardElement) ([]byte, error) {
	return json.Marshal(webhookMessage{
		Type: "message",
		Attachments: []cardAttachment{{
			ContentType: "application/vnd.microsoft.card.adaptive",
			// Teams Workflows requires an explicit null contentUrl when the card is inline.
			ContentURL: nil,
			Content: adaptiveCard{
				Schema:  "http://adaptivecards.io/schemas/adaptive-card.json",
				Type:    "AdaptiveCard",
				Version: "1.4",
				Body:    body,
			},
		}},
	})
}
