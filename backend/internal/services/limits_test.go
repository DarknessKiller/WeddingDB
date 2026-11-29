package services

import (
	"errors"
	"strings"
	"testing"

	"weddingdb/internal/models"
	"weddingdb/internal/testutil"
)

func TestValidateGuestText_Bounds(t *testing.T) {
	at := strings.Repeat("x", MaxNameLen)
	over := at + "x"
	testutil.NoErr(t, ValidateGuestText(&models.GuestRecord{Name: at}))
	if err := ValidateGuestText(&models.GuestRecord{Name: over}); err == nil {
		t.Fatal("name over the cap should be rejected")
	}
	long := strings.Repeat("x", MaxGiftItemLen+1)
	if err := ValidateGuestText(&models.GuestRecord{Name: "a", GiftItem: &long}); err == nil {
		t.Fatal("gift item over the cap should be rejected")
	}
	many := make([]string, MaxDietaryItems+1)
	for i := range many {
		many[i] = "vegetarian"
	}
	if err := ValidateGuestText(&models.GuestRecord{Name: "a", Dietary: many}); err == nil {
		t.Fatal("dietary list over the cap should be rejected")
	}
}

func TestValidateWeddingText_Bounds(t *testing.T) {
	w := &models.WeddingEvent{Name: strings.Repeat("x", MaxNameLen)}
	testutil.NoErr(t, ValidateWeddingText(w))
	w.VenueAddress = strings.Repeat("x", MaxVenueAddressLen+1)
	if err := ValidateWeddingText(w); err == nil {
		t.Fatal("venue address over the cap should be rejected")
	}
}

func TestValidateElementText_Bounds(t *testing.T) {
	el := &models.HallElement{Name: "Stage", Color: "#000000"}
	testutil.NoErr(t, ValidateElementText(el))
	el.Color = strings.Repeat("c", MaxColorLen+1)
	if err := ValidateElementText(el); err == nil {
		t.Fatal("element color over the cap should be rejected")
	}
}

func TestValidateTableAndAdminText(t *testing.T) {
	testutil.NoErr(t, ValidateTableName(strings.Repeat("x", MaxTableNameLen)))
	if err := ValidateTableName(strings.Repeat("x", MaxTableNameLen+1)); err == nil {
		t.Fatal("table name over the cap should be rejected")
	}
	testutil.NoErr(t, ValidateAdminText("Alice", "alice@example.com"))
	if err := ValidateAdminText(strings.Repeat("x", MaxNameLen+1), "alice@example.com"); err == nil {
		t.Fatal("admin name over the cap should be rejected")
	}
}

// Postgres rejects a NUL byte or invalid UTF-8 with SQLSTATE 22021, so a value
// like that must fail validation (a 400) instead of reaching the write (a 500).
func TestValidatorsRejectUndecodableText(t *testing.T) {
	values := map[string]struct {
		value string
		ok    bool
	}{
		"ascii":    {value: "Alice", ok: true},
		"chinese":  {value: "婚礼", ok: true},
		"empty":    {value: "", ok: true},
		"nul":      {value: "a\x00b"},
		"bad utf8": {value: "a\xffb"},
	}
	guest := func(set func(*models.GuestRecord, string)) func(string) error {
		return func(s string) error {
			g := &models.GuestRecord{Name: "Alice"}
			set(g, s)
			return ValidateGuestText(g)
		}
	}
	wedding := func(set func(*models.WeddingEvent, string)) func(string) error {
		return func(s string) error {
			w := &models.WeddingEvent{Name: "Wedding"}
			set(w, s)
			return ValidateWeddingText(w)
		}
	}
	element := func(set func(*models.HallElement, string)) func(string) error {
		return func(s string) error {
			e := &models.HallElement{Name: "Stage", Color: "#000000"}
			set(e, s)
			return ValidateElementText(e)
		}
	}
	validators := map[string]func(string) error{
		"guest name":             guest(func(g *models.GuestRecord, s string) { g.Name = s }),
		"guest email":            guest(func(g *models.GuestRecord, s string) { g.Email = s }),
		"guest notes":            guest(func(g *models.GuestRecord, s string) { g.Notes = s }),
		"guest gift item":        guest(func(g *models.GuestRecord, s string) { g.GiftItem = &s }),
		"guest dietary":          guest(func(g *models.GuestRecord, s string) { g.Dietary = []string{s} }),
		"table name":             ValidateTableName,
		"wedding name":           wedding(func(w *models.WeddingEvent, s string) { w.Name = s }),
		"wedding venue name":     wedding(func(w *models.WeddingEvent, s string) { w.VenueName = s }),
		"wedding venue address":  wedding(func(w *models.WeddingEvent, s string) { w.VenueAddress = s }),
		"wedding kiosk desc":     wedding(func(w *models.WeddingEvent, s string) { w.KioskDescription = s }),
		"wedding logo url":       wedding(func(w *models.WeddingEvent, s string) { w.KioskLogoUrl = s }),
		"wedding background url": wedding(func(w *models.WeddingEvent, s string) { w.KioskBackgroundUrl = s }),
		"element name":           element(func(e *models.HallElement, s string) { e.Name = s }),
		"element color":          element(func(e *models.HallElement, s string) { e.Color = s }),
		"element text color":     element(func(e *models.HallElement, s string) { e.TextColor = s }),
		"element stroke color":   element(func(e *models.HallElement, s string) { e.StrokeColor = s }),
		"admin name":             func(s string) error { return ValidateAdminText(s, "alice@example.com") },
		"admin email":            func(s string) error { return ValidateAdminText("Alice", s) },
	}
	for validator, apply := range validators {
		for name, tc := range values {
			t.Run(validator+"/"+name, func(t *testing.T) {
				err := apply(tc.value)
				if tc.ok && err != nil {
					t.Fatalf("%q rejected: %v", tc.value, err)
				}
				if !tc.ok && err == nil {
					t.Fatalf("%q accepted, want a rejection", tc.value)
				}
			})
		}
	}
}

// The guest rejection must carry ErrGuestPatchInvalid, or offline sync retries
// the mutation forever.
func TestValidateGuestText_UndecodableIsPatchInvalid(t *testing.T) {
	for _, g := range []*models.GuestRecord{
		{Name: "a\x00b"},
		{Name: "Alice", Email: "\xff"},
		{Name: "Alice", Notes: "a\x00b"},
		{Name: "Alice", Dietary: []string{"a\x00b"}},
	} {
		if err := ValidateGuestText(g); !errors.Is(err, ErrGuestPatchInvalid) {
			t.Fatalf("%+v err = %v, want ErrGuestPatchInvalid", g, err)
		}
	}
}
