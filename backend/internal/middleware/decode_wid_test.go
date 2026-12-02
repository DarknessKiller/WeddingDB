package middleware

import (
	"encoding/base64"
	"testing"

	"weddingdb/internal/utils"

	"github.com/google/uuid"
)

func TestDecodeUUID_PlainUUIDAccepted(t *testing.T) {
	orig := uuid.New()
	got, err := utils.DecodeUUID(orig.String())
	if err != nil {
		t.Fatalf("unexpected error for plain UUID: %v", err)
	}
	if got != orig {
		t.Errorf("got %v, want %v", got, orig)
	}
}

func TestDecodeUUID_RawURLEncoding(t *testing.T) {
	orig := uuid.New()
	b64 := base64.RawURLEncoding.EncodeToString(orig[:])
	got, err := utils.DecodeUUID(b64)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != orig {
		t.Errorf("got %v, want %v", got, orig)
	}
}

func TestDecodeUUID_URLSafePadded(t *testing.T) {
	orig := uuid.New()
	b64 := base64.URLEncoding.EncodeToString(orig[:])
	got, err := utils.DecodeUUID(b64)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != orig {
		t.Errorf("got %v, want %v", got, orig)
	}
}

func TestDecodeUUID_InvalidString(t *testing.T) {
	_, err := utils.DecodeUUID("not-a-uuid-or-base64")
	if err == nil {
		t.Error("expected error for invalid input")
	}
}

func TestDecodeUUID_EmptyString(t *testing.T) {
	_, err := utils.DecodeUUID("")
	if err == nil {
		t.Error("expected error for empty input")
	}
}
