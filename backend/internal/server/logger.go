package server

import (
	"io"

	"github.com/rs/zerolog"

	"github.com/enebula/charge/internal/config"
)

// NewLogger returns the process logger: zerolog JSON with a timestamp and the
// service name; debug level in development, info in production.
func NewLogger(cfg config.Config, w io.Writer) zerolog.Logger {
	level := zerolog.InfoLevel
	if !cfg.IsProduction() {
		level = zerolog.DebugLevel
	}
	return zerolog.New(w).Level(level).With().Timestamp().Str("service", "enebula-charge").Logger()
}
