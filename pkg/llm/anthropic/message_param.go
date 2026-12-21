package anthropic

import "github.com/anthropics/anthropic-sdk-go/v2"

func messageRole(message anthropic.MessageParam) string {
	if role := message.GetRole(); role != nil {
		return *role
	}
	return ""
}

// messageContent returns the blocks of a user or assistant message.
func messageContent(message anthropic.MessageParam) []anthropic.ContentBlockParamUnion {
	if blocks, ok := message.GetContent().AsAny().(*[]anthropic.ContentBlockParamUnion); ok {
		return *blocks
	}
	return nil
}

// withMessageContent returns a copy with new content. Copies of a MessageParam
// share their role variant, so setting content in place would change them all.
func withMessageContent(
	message anthropic.MessageParam,
	content []anthropic.ContentBlockParamUnion,
) anthropic.MessageParam {
	switch {
	case message.OfUser != nil:
		user := *message.OfUser
		user.Content = content
		return anthropic.MessageParam{OfUser: &user}
	case message.OfAssistant != nil:
		assistant := *message.OfAssistant
		assistant.Content = content
		return anthropic.MessageParam{OfAssistant: &assistant}
	}
	return message
}
