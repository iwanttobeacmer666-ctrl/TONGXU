package main

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestDeliveryDiagnosticsRecordOnlySafeFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "delivery.log")
	for _, err := range []error{
		&core.DeliveryRejection{HTTPStatus: 403, Code: "Forbidden.AccessDenied"},
		&core.DeliveryRejection{HTTPStatus: 400, Code: "https://example.invalid/?key=private"},
		errors.New("credential and message contents"),
	} {
		file := openDeliveryLog(path)
		if file == nil {
			t.Fatal("could not open log")
		}
		logDeliveryFailure(slog.New(slog.NewTextHandler(file, nil)), "dingtalk", "text", err)
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	for _, field := range []string{"http_status=403", "provider_code=Forbidden.AccessDenied", "http_status=400", "group delivery unconfirmed"} {
		if !strings.Contains(got, field) {
			t.Errorf("missing %q", field)
		}
	}
	for _, secret := range []string{"private", "example.invalid", "credential", "message contents"} {
		if strings.Contains(got, secret) {
			t.Errorf("unexpected raw data %q", secret)
		}
	}
}
