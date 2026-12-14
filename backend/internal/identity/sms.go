package identity

import (
	"context"

	"github.com/rs/zerolog"

	"github.com/enebula/charge/internal/phone"
)

// Sender delivers a text message to an E.164 number.
type Sender interface {
	Send(ctx context.Context, e164, text string) error
}

// LogSender "sends" by logging the masked number and the message at debug
// level. It is for development only: NewService refuses it in production.
type LogSender struct{ Logger zerolog.Logger }

// Send logs the message.
func (s LogSender) Send(_ context.Context, e164, text string) error {
	s.Logger.Debug().Str("to", phone.Mask(e164)).Str("text", text).Msg("dev SMS (not sent)")
	return nil
}

func isLogSender(s Sender) bool {
	switch s.(type) {
	case LogSender, *LogSender:
		return true
	}
	return false
}
