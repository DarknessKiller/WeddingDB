package handlers

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"weddingdb/internal/models"
	"weddingdb/internal/repository"
	"weddingdb/internal/services"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type WeddingHandler struct {
	weddingService *services.WeddingService
	adminRepo      *repository.AdminRepo
}

func NewWeddingHandler(weddingService *services.WeddingService, adminRepo *repository.AdminRepo) *WeddingHandler {
	return &WeddingHandler{weddingService: weddingService, adminRepo: adminRepo}
}

type WeddingRequest struct {
	Name string `json:"name"`
	Date string `json:"date"`
}

func (h *WeddingHandler) List(c fuego.ContextNoBody) (any, error) {
	ctx := c.Context()
	role := RoleFromContext(ctx)
	if role == "admin" {
		return h.weddingService.List(ctx)
	}
	// user: every wedding they hold a grant for, as Login returns
	weddings, err := h.adminRepo.GetUserWeddings(ctx, AdminIDFromContext(ctx))
	if err != nil {
		slog.ErrorContext(ctx, "load user weddings failed", "user", AdminIDFromContext(ctx), "err", err)
		return nil, fuego.InternalServerError{Title: "Failed to load weddings"}
	}
	if weddings == nil {
		return []models.WeddingEvent{}, nil
	}
	return weddings, nil
}

func (h *WeddingHandler) Get(c fuego.ContextNoBody) (any, error) {
	id, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}
	ctx := c.Context()
	if err := requireWeddingAccess(ctx, id); err != nil {
		return nil, fuego.ForbiddenError{Title: err.Error()}
	}
	w, err := h.weddingService.Get(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fuego.NotFoundError{Title: "Wedding not found"}
	}
	if err != nil {
		return nil, err
	}
	return w, nil
}

func (h *WeddingHandler) Create(c fuego.ContextWithBody[WeddingRequest]) (any, error) {
	ctx := c.Context()
	if err := requireAdmin(ctx); err != nil {
		return nil, fuego.ForbiddenError{Title: err.Error()}
	}
	body, err := c.Body()
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	d, err := time.Parse("2006-01-02", body.Date)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid date format, use YYYY-MM-DD"}
	}
	w := &models.WeddingEvent{Name: strings.TrimSpace(body.Name), Date: d}
	if w.Name == "" {
		return nil, fuego.BadRequestError{Title: "Name is required"}
	}
	if err := services.ValidateWeddingText(w); err != nil {
		return nil, fuego.BadRequestError{Title: err.Error()}
	}
	// Link the creating admin to this wedding in the same transaction, so a
	// grant failure does not leave an ownerless wedding for a retry to duplicate.
	if err := h.weddingService.CreateWithOwner(ctx, w, AdminIDFromContext(ctx)); err != nil {
		return nil, err
	}
	c.SetStatus(201)
	return w, nil
}

func (h *WeddingHandler) Update(c fuego.ContextWithBody[WeddingRequest]) (any, error) {
	id, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}
	ctx := c.Context()
	if err := requireWeddingAccess(ctx, id); err != nil {
		return nil, fuego.ForbiddenError{Title: err.Error()}
	}
	body, err := c.Body()
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	w, err := h.weddingService.Get(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fuego.NotFoundError{Title: "Wedding not found"}
	}
	if err != nil {
		slog.ErrorContext(ctx, "load wedding failed", "wedding", id, "err", err)
		return nil, fuego.InternalServerError{Title: "Failed to load wedding"}
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		return nil, fuego.BadRequestError{Title: "Name is required"}
	}
	w.Name = name
	fields := map[string]any{"name": name}
	if body.Date != "" {
		d, err := time.Parse("2006-01-02", body.Date)
		if err != nil {
			return nil, fuego.BadRequestError{Title: "Invalid date format, use YYYY-MM-DD"}
		}
		w.Date = d
		fields["date"] = d
	}
	if err := services.ValidateWeddingText(w); err != nil {
		return nil, fuego.BadRequestError{Title: err.Error()}
	}
	if err := h.weddingService.Update(ctx, id, fields); err != nil {
		return nil, weddingUpdateError(err)
	}
	return h.reloadAfterUpdate(ctx, id, w), nil
}

// reloadAfterUpdate returns the stored row so the response carries the
// updatedAt the server wrote, not the value read before the write. A failed
// re-read keeps the committed write a 200 with the value already in hand.
func (h *WeddingHandler) reloadAfterUpdate(ctx context.Context, id uuid.UUID, w *models.WeddingEvent) *models.WeddingEvent {
	stored, err := h.weddingService.Get(ctx, id)
	if err != nil {
		slog.ErrorContext(ctx, "reload wedding after update failed", "wedding", id, "err", err)
		return w
	}
	return stored
}

// KioskSettingsRequest uses pointers so an omitted field stays unchanged.
type KioskSettingsRequest struct {
	Name                  *string `json:"name"` // nil = unchanged (dirty-only from frontend)
	VenueName             *string `json:"venueName"`
	VenueAddress          *string `json:"venueAddress"`
	KioskDescription      *string `json:"kioskDescription"`
	KioskLogoUrl          *string `json:"kioskLogoUrl"`
	KioskBackgroundUrl    *string `json:"kioskBackgroundUrl"`
	KioskBackgroundBlur   *int    `json:"kioskBackgroundBlur"`
	KioskBackgroundSize   *string `json:"kioskBackgroundSize"`
	KioskBackgroundPosX   *string `json:"kioskBackgroundPosX"`
	KioskBackgroundPosY   *string `json:"kioskBackgroundPosY"`
	KioskLogoSize         *string `json:"kioskLogoSize"`
	KioskLogoPosX         *string `json:"kioskLogoPosX"`
	KioskLogoPosY         *string `json:"kioskLogoPosY"`
	ShowSeatNumbers       *bool   `json:"showSeatNumbers"`
	KioskIdleResetSeconds *int    `json:"kioskIdleResetSeconds"`
}

func (h *WeddingHandler) UpdateKioskSettings(c fuego.ContextWithBody[KioskSettingsRequest]) (any, error) {
	id, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}
	ctx := c.Context()
	if err := requireWeddingAccess(ctx, id); err != nil {
		return nil, fuego.ForbiddenError{Title: err.Error()}
	}
	body, err := c.Body()
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	w, err := h.weddingService.Get(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fuego.NotFoundError{Title: "Wedding not found"}
	}
	if err != nil {
		slog.ErrorContext(ctx, "load wedding failed", "wedding", id, "err", err)
		return nil, fuego.InternalServerError{Title: "Failed to load wedding"}
	}
	// Only the fields this request carried are written, so a concurrent kiosk
	// save cannot revert one of them from a stale snapshot.
	fields := make(map[string]any, 14)
	if body.Name != nil {
		name := strings.TrimSpace(*body.Name)
		if name == "" {
			return nil, fuego.BadRequestError{Title: "Name is required"}
		}
		w.Name = name
		fields["name"] = name
	}
	if body.VenueName != nil {
		w.VenueName = strings.TrimSpace(*body.VenueName)
		fields["venue_name"] = w.VenueName
	}
	if body.VenueAddress != nil {
		w.VenueAddress = strings.TrimSpace(*body.VenueAddress)
		fields["venue_address"] = w.VenueAddress
	}
	if body.KioskDescription != nil {
		w.KioskDescription = strings.TrimSpace(*body.KioskDescription)
		fields["kiosk_description"] = w.KioskDescription
	}
	if body.KioskLogoUrl != nil {
		u := sanitizeURL(*body.KioskLogoUrl)
		if u == "" && strings.TrimSpace(*body.KioskLogoUrl) != "" {
			return nil, fuego.BadRequestError{Title: "kioskLogoUrl must be an http(s) or relative URL without spaces, quotes, parentheses, braces or semicolons"}
		}
		w.KioskLogoUrl = u
		fields["kiosk_logo_url"] = u
	}
	if body.KioskBackgroundUrl != nil {
		u := sanitizeURL(*body.KioskBackgroundUrl)
		if u == "" && strings.TrimSpace(*body.KioskBackgroundUrl) != "" {
			return nil, fuego.BadRequestError{Title: "kioskBackgroundUrl must be an http(s) or relative URL without spaces, quotes, parentheses, braces or semicolons"}
		}
		w.KioskBackgroundUrl = u
		fields["kiosk_background_url"] = u
	}
	if body.KioskBackgroundBlur != nil {
		w.KioskBackgroundBlur = max(0, min(20, *body.KioskBackgroundBlur))
		fields["kiosk_background_blur"] = w.KioskBackgroundBlur
	}
	if body.KioskBackgroundSize != nil {
		size := strings.TrimSpace(*body.KioskBackgroundSize)
		if !validBackgroundSizes[size] {
			return nil, fuego.BadRequestError{Title: "kioskBackgroundSize must be cover, contain, or auto"}
		}
		w.KioskBackgroundSize = size
		fields["kiosk_background_size"] = size
	}
	if body.KioskLogoSize != nil {
		size := strings.TrimSpace(*body.KioskLogoSize)
		if !validBackgroundSizes[size] {
			return nil, fuego.BadRequestError{Title: "kioskLogoSize must be cover, contain, or auto"}
		}
		w.KioskLogoSize = size
		fields["kiosk_logo_size"] = size
	}
	if err := applyPosition(&w.KioskBackgroundPosX, body.KioskBackgroundPosX, validPositionsX, "kioskBackgroundPosX", "left, center, right"); err != nil {
		return nil, err
	}
	if body.KioskBackgroundPosX != nil {
		fields["kiosk_background_pos_x"] = w.KioskBackgroundPosX
	}
	if err := applyPosition(&w.KioskBackgroundPosY, body.KioskBackgroundPosY, validPositionsY, "kioskBackgroundPosY", "top, center, bottom"); err != nil {
		return nil, err
	}
	if body.KioskBackgroundPosY != nil {
		fields["kiosk_background_pos_y"] = w.KioskBackgroundPosY
	}
	if err := applyPosition(&w.KioskLogoPosX, body.KioskLogoPosX, validPositionsX, "kioskLogoPosX", "left, center, right"); err != nil {
		return nil, err
	}
	if body.KioskLogoPosX != nil {
		fields["kiosk_logo_pos_x"] = w.KioskLogoPosX
	}
	if err := applyPosition(&w.KioskLogoPosY, body.KioskLogoPosY, validPositionsY, "kioskLogoPosY", "top, center, bottom"); err != nil {
		return nil, err
	}
	if body.KioskLogoPosY != nil {
		fields["kiosk_logo_pos_y"] = w.KioskLogoPosY
	}
	if body.ShowSeatNumbers != nil {
		w.ShowSeatNumbers = *body.ShowSeatNumbers
		fields["show_seat_numbers"] = w.ShowSeatNumbers
	}
	if body.KioskIdleResetSeconds != nil {
		w.KioskIdleResetSeconds = max(0, min(3600, *body.KioskIdleResetSeconds))
		fields["kiosk_idle_reset_seconds"] = w.KioskIdleResetSeconds
	}
	if err := services.ValidateWeddingText(w); err != nil {
		return nil, fuego.BadRequestError{Title: err.Error()}
	}
	if err := h.weddingService.Update(ctx, id, fields); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fuego.NotFoundError{Title: "Wedding not found"}
		}
		slog.ErrorContext(ctx, "update kiosk settings failed", "wedding", id, "err", err)
		return nil, fuego.InternalServerError{Title: "Failed to update kiosk settings"}
	}
	return h.reloadAfterUpdate(ctx, id, w), nil
}

// weddingUpdateError maps a save that matched no row to 404, so a wedding
// deleted between the read and the write is reported instead of re-created.
func weddingUpdateError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fuego.NotFoundError{Title: "Wedding not found"}
	}
	return err
}

func (h *WeddingHandler) Delete(c fuego.ContextWithBody[any]) (any, error) {
	ctx := c.Context()
	if err := requireAdmin(ctx); err != nil {
		return nil, fuego.ForbiddenError{Title: err.Error()}
	}
	id, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}
	if err := h.weddingService.Delete(ctx, id); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fuego.NotFoundError{Title: "Wedding not found"}
		}
		return nil, err
	}
	c.SetStatus(204)
	return nil, nil
}

// sanitizeURL strips any value that isn't a safe URL prefix or a relative path.
// Prevents CSS injection via url() in style attributes.
func sanitizeURL(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}
	if strings.HasPrefix(s, "//") {
		return ""
	}
	allowed := strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "./")
	if !allowed {
		return ""
	}
	// Block values containing CSS-breaking characters. A backslash is included
	// because URL parsing reads it as "/", so /\evil.example/x resolves off-site.
	// Whitespace and "(" end an unquoted CSS url() early, so the image vanishes.
	if strings.ContainsAny(s, "()\"';}{\\ \t\r\n") {
		return ""
	}
	return s
}

var (
	validBackgroundSizes = map[string]bool{"cover": true, "contain": true, "auto": true}
	validPositionsX      = map[string]bool{"left": true, "center": true, "right": true}
	validPositionsY      = map[string]bool{"top": true, "center": true, "bottom": true}
)

// normalizePosition accepts a keyword or a percentage in [0, 100] and returns
// its canonical form. Anything else is rejected rather than silently coerced.
func normalizePosition(val string, keywords map[string]bool) (string, bool) {
	if keywords[val] {
		return val, true
	}
	if !strings.HasSuffix(val, "%") {
		return "", false
	}
	n, err := strconv.ParseFloat(strings.TrimSuffix(val, "%"), 64)
	if err != nil || !(n >= 0 && n <= 100) {
		return "", false
	}
	out := strconv.FormatFloat(n, 'f', -1, 64) + "%"
	if len(out) > 10 { // kiosk*PosX/Y columns are varchar(10)
		return "", false
	}
	return out, true
}

func applyPosition(dst *string, src *string, keywords map[string]bool, field, allowed string) error {
	if src == nil {
		return nil
	}
	val, ok := normalizePosition(strings.TrimSpace(*src), keywords)
	if !ok {
		return fuego.BadRequestError{Title: field + " must be " + allowed + ", or a percentage from 0% to 100%"}
	}
	*dst = val
	return nil
}
