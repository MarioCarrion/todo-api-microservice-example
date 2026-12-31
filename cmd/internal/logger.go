package internal

import (
	"log/slog"
	"os"
)

// NewLogger returns the logger used by the binaries: JSON to stderr at info level, including the source location.
// Writes are not buffered, so nothing has to be flushed before exiting.
func NewLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{AddSource: true})) //nolint: exhaustruct
}
