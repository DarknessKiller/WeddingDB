package utils

import (
	"encoding/base64"
	"testing"

	"github.com/google/uuid"
)

func TestEncodeUUID_RoundTrip(t *testing.T) {
	orig := uuid.New()
	encoded := EncodeUUID(orig)

	// Must be base64 raw URL-safe encoded (no padding)
	decoded, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("encoded string is not valid raw URL-safe base64: %v", err)
	}

	got, err := uuid.FromBytes(decoded)
	if err != nil {
		t.Fatalf("decoded bytes are not a valid UUID: %v", err)
	}
	if got != orig {
		t.Errorf("round-trip failed: got %v, want %v", got, orig)
	}
}

func TestEncodeUUID_NoPadding(t *testing.T) {
	orig := uuid.New()
	encoded := EncodeUUID(orig)
	if encoded[len(encoded)-1] == '=' {
		t.Error("EncodeUUID output should not have padding")
	}
}

func TestDecodeUUID(t *testing.T) {
	id := uuid.MustParse("123e4567-e89b-12d3-a456-426614174000")

	tests := []struct {
		name    string
		in      string
		want    uuid.UUID
		wantErr bool
	}{
		{name: "plain uuid string", in: id.String(), want: id},
		{name: "raw url base64", in: EncodeUUID(id), want: id},
		{name: "padded url base64", in: base64.URLEncoding.EncodeToString(id[:]), want: id},
		{
			name:    "15 byte payload",
			in:      base64.RawURLEncoding.EncodeToString(id[:15]),
			want:    uuid.Nil,
			wantErr: true,
		},
		{
			name:    "17 byte payload",
			in:      base64.RawURLEncoding.EncodeToString(append(id[:], 0)),
			want:    uuid.Nil,
			wantErr: true,
		},
		{name: "invalid base64", in: "not*base64", want: uuid.Nil, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := DecodeUUID(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("DecodeUUID(%q) = %v, want error", tt.in, got)
				}
				if got != uuid.Nil {
					t.Errorf("DecodeUUID(%q) UUID = %v, want uuid.Nil", tt.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("DecodeUUID(%q) unexpected error: %v", tt.in, err)
			}
			if got != tt.want {
				t.Errorf("DecodeUUID(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestEncodeUUID_Length(t *testing.T) {
	orig := uuid.New()
	encoded := EncodeUUID(orig)
	// UUID is 16 bytes → raw base64 is ceil(16*4/3) = 22 chars
	if len(encoded) != 22 {
		t.Errorf("expected 22 chars, got %d: %q", len(encoded), encoded)
	}
}
