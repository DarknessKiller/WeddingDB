package services

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"weddingdb/internal/models"
)

// The frontend mirrors these caps in frontend/src/lib/utils/limits.ts
// (LIMITS); a backend cap change belongs in both files and in the form field
// that feeds it (CODING_STANDARDS.md, "Frontend input limits").
const (
	MaxNameLen             = 255
	MaxEmailLen            = 254
	MaxPasswordLen         = 72 // bcrypt's byte ceiling; passwords are ASCII only
	MaxNotesLen            = 2000
	MaxCheckInNoteLen      = 500
	MaxDietaryItemLen      = 100
	MaxDietaryItems        = 20
	MaxGiftItemLen         = 255
	MaxTableNameLen        = 100
	MaxVenueNameLen        = 255
	MaxVenueAddressLen     = 500
	MaxKioskDescriptionLen = 500
	MaxURLLen              = 500
	MaxColorLen            = 20
	MaxGuestPartySize      = 50
	MaxTableCapacity       = 100
	// MaxAngbaoAmt keeps report totals far from int overflow and amounts
	// exact in the browser (below 2^53).
	MaxAngbaoAmt = 10_000_000
	// MaxLayoutElements bounds one hall layout, so a save cannot write an
	// unbounded element set in a single request.
	MaxLayoutElements = 200
	// MaxLayoutTables bounds the per-save write amplification under the
	// wedding lock: every table costs a SELECT and an UPDATE in one transaction.
	// The table create path enforces the same cap, or a wedding could grow past
	// it and every later layout save would 400.
	MaxLayoutTables = 1000
	// MaxLayoutDimension bounds hall and element width/height in layout units,
	// so a saved layout stays drawable and every value round-trips through a JS
	// number (2^53). Anything larger explodes the canvas.
	MaxLayoutDimension = 100_000
	// MaxLayoutDegree bounds an element or table rotation in degrees.
	MaxLayoutDegree = 100_000
	// MaxLayoutZIndex bounds an element's stacking order, symmetric around 0.
	MaxLayoutZIndex = 100_000
)

// FieldLenError reports a text field over its cap. Handlers map it to a 400.
type FieldLenError struct {
	Field string
	Max   int
}

func (e FieldLenError) Error() string {
	return fmt.Sprintf("%s must be at most %d characters", e.Field, e.Max)
}

// PasswordPolicyError reports a password the policy refuses. Its message is
// the user-facing reason; handlers map it to a 400 title.
type PasswordPolicyError struct{ Reason string }

func (e PasswordPolicyError) Error() string { return e.Reason }

// ValidatePassword enforces the one password policy, shared by every password
// write and the bootstrap seed. ASCII only, so bytes and characters are the
// same number and bcrypt's 72-byte ceiling matches MaxPasswordLen.
func ValidatePassword(password string) error {
	for _, c := range password {
		if c < '!' || c > '~' {
			return PasswordPolicyError{Reason: "Password may only use letters, digits, and ASCII punctuation (no spaces)"}
		}
	}
	if len(password) < 8 {
		return PasswordPolicyError{Reason: "Password must be at least 8 characters"}
	}
	if len(password) > MaxPasswordLen {
		return PasswordPolicyError{Reason: "Password must be at most " + strconv.Itoa(MaxPasswordLen) + " characters"}
	}
	var hasLetter, hasDigit, hasSymbol bool
	for _, c := range password {
		switch {
		case unicode.IsLetter(c):
			hasLetter = true
		case unicode.IsDigit(c):
			hasDigit = true
		case unicode.IsPunct(c) || unicode.IsSymbol(c):
			hasSymbol = true
		}
	}
	if !hasLetter || !hasDigit || !hasSymbol {
		return PasswordPolicyError{Reason: "Password must contain at least one letter, one number, and one symbol"}
	}
	return nil
}

func checkLen(field, value string, max int) error {
	if utf8.RuneCountInString(value) > max {
		return FieldLenError{Field: field, Max: max}
	}
	return nil
}

// validText reports text the database can store: Postgres rejects a NUL byte or
// invalid UTF-8 with SQLSTATE 22021, which would turn a fixable client write
// into a 500 and make an offline mutation retry forever.
func validText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

// ValidateGuestText enforces the caps for every guest write path: online
// create/update, bulk import and offline sync. Angbao is checked here as well
// as on the patch, so the offline check-in path (which writes the amount
// directly) obeys the same rule as an online edit.
func ValidateGuestText(g *models.GuestRecord) error {
	if err := validateAngbaoAmt(g.AngbaoAmt); err != nil {
		return err
	}
	texts := []string{g.Name, g.Email, g.Notes}
	if g.GiftItem != nil {
		texts = append(texts, *g.GiftItem)
	}
	texts = append(texts, g.Dietary...)
	for _, t := range texts {
		if !validText(t) {
			return fmt.Errorf("%w: %w", ErrGuestPatchInvalid, errTextInvalid)
		}
	}
	if err := checkLen("Name", g.Name, MaxNameLen); err != nil {
		return err
	}
	if err := checkLen("Email", g.Email, MaxEmailLen); err != nil {
		return err
	}
	if err := checkLen("Notes", g.Notes, MaxNotesLen); err != nil {
		return err
	}
	if g.GiftItem != nil {
		if err := checkLen("Gift item", *g.GiftItem, MaxGiftItemLen); err != nil {
			return err
		}
	}
	if len(g.Dietary) > MaxDietaryItems {
		return fmt.Errorf("%w: dietary can list at most %d items", ErrGuestPatchInvalid, MaxDietaryItems)
	}
	for _, item := range g.Dietary {
		if err := checkLen("Dietary item", item, MaxDietaryItemLen); err != nil {
			return err
		}
	}
	return nil
}

// validateGuestGroups enforces the caps for only the groups a merge actually
// wrote. A row stored before a cap existed (notes and dietary were unbounded)
// stays editable in the columns the write does not touch. Create and bulk
// create validate the whole new row instead.
func validateGuestGroups(g *models.GuestRecord, groups []string) error {
	if len(groups) == 0 {
		return ValidateGuestText(g)
	}
	for _, group := range groups {
		switch group {
		case groupName:
			if err := guestGroupText("Name", g.Name, MaxNameLen); err != nil {
				return err
			}
		case groupEmail:
			// Not the address format: applyTo checks that when it is carried.
			if err := guestGroupText("Email", g.Email, MaxEmailLen); err != nil {
				return err
			}
		case groupNotes:
			if err := guestGroupText("Notes", g.Notes, MaxNotesLen); err != nil {
				return err
			}
		case groupGiftItem:
			if g.GiftItem != nil {
				if err := guestGroupText("Gift item", *g.GiftItem, MaxGiftItemLen); err != nil {
					return err
				}
			}
		case groupDietary:
			if len(g.Dietary) > MaxDietaryItems {
				return fmt.Errorf("%w: dietary can list at most %d items", ErrGuestPatchInvalid, MaxDietaryItems)
			}
			for _, item := range g.Dietary {
				if err := guestGroupText("Dietary item", item, MaxDietaryItemLen); err != nil {
					return err
				}
			}
		case groupAngbaoAmt:
			if err := validateAngbaoAmt(g.AngbaoAmt); err != nil {
				return err
			}
		}
	}
	return nil
}

// guestGroupText is the text rule one column group shares: storable text, then
// its cap.
func guestGroupText(field, value string, max int) error {
	if !validText(value) {
		return fmt.Errorf("%w: %w", ErrGuestPatchInvalid, errTextInvalid)
	}
	return checkLen(field, value, max)
}

// validateAngbaoAmt rejects a negative or oversized angbao amount on every
// write path.
func validateAngbaoAmt(v *int) error {
	if v == nil {
		return nil
	}
	if *v < 0 {
		return fmt.Errorf("%w: angbaoAmt must not be negative", ErrGuestPatchInvalid)
	}
	if *v > MaxAngbaoAmt {
		return fmt.Errorf("%w: angbaoAmt must be at most %d", ErrGuestPatchInvalid, MaxAngbaoAmt)
	}
	return nil
}

func ValidateTableName(name string) error {
	if !validText(name) {
		return errTextInvalid
	}
	return checkLen("Name", name, MaxTableNameLen)
}

func ValidateWeddingText(w *models.WeddingEvent) error {
	for _, f := range []struct {
		field string
		value string
		max   int
	}{
		{"Name", w.Name, MaxNameLen},
		{"Venue name", w.VenueName, MaxVenueNameLen},
		{"Venue address", w.VenueAddress, MaxVenueAddressLen},
		{"Kiosk description", w.KioskDescription, MaxKioskDescriptionLen},
		{"Kiosk logo URL", w.KioskLogoUrl, MaxURLLen},
		{"Kiosk background URL", w.KioskBackgroundUrl, MaxURLLen},
	} {
		if !validText(f.value) {
			return errTextInvalid
		}
		if err := checkLen(f.field, f.value, f.max); err != nil {
			return err
		}
	}
	return nil
}

func ValidateElementText(e *models.HallElement) error {
	for _, f := range []struct {
		field string
		value string
		max   int
	}{
		{"Element name", e.Name, MaxNameLen},
		{"Element color", e.Color, MaxColorLen},
		{"Element text color", e.TextColor, MaxColorLen},
		{"Element stroke color", e.StrokeColor, MaxColorLen},
	} {
		if !validText(f.value) {
			return errTextInvalid
		}
		if err := checkLen(f.field, f.value, f.max); err != nil {
			return err
		}
	}
	return nil
}

func ValidateAdminText(name, email string) error {
	if !validText(name) || !validText(email) {
		return errTextInvalid
	}
	if err := checkLen("Name", name, MaxNameLen); err != nil {
		return err
	}
	return checkLen("Email", email, MaxEmailLen)
}
