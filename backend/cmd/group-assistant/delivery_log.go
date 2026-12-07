package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/chenhg5/cc-connect/core"
)

func openDeliveryLog(path string) *os.File {
	if path == "" {
		return nil
	}
	if filepath.IsAbs(path) {
		if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); err == nil {
			return f
		}
	}
	slog.Warn("could not open delivery diagnostics")
	return nil
}

func logDeliveryFailure(logger *slog.Logger, platform, operation string, err error) {
	var rejection *core.DeliveryRejection
	switch {
	case errors.As(err, &rejection):
		logger.Warn("group delivery rejected", "platform", platform, "operation", operation,
			"http_status", rejection.HTTPStatus, "provider_code", rejection.SafeCode())
	case errors.Is(err, context.Canceled):
		logger.Warn("group delivery canceled", "platform", platform, "operation", operation)
	case errors.Is(err, context.DeadlineExceeded):
		logger.Warn("group delivery timed out", "platform", platform, "operation", operation)
	default:
		logger.Warn("group delivery unconfirmed", "platform", platform, "operation", operation)
	}
}
