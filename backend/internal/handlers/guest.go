package handlers

import (
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"weddingdb/internal/models"
	"weddingdb/internal/repository"
	"weddingdb/internal/services"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type GuestHandler struct{ guestService *services.GuestService }

// mutationIDHeader carries the id the client's offline queue replays this write
// under. Optional, so an older client keeps working. Recording it with the
// write makes the later sync replay a no-op: a response lost on the way back
// would otherwise re-apply the write at a skewed client time, beating edits
// other devices made meanwhile.
const mutationIDHeader = "X-Mutation-Id"

func NewGuestHandler(guestService *services.GuestService) *GuestHandler {
	return &GuestHandler{guestService: guestService}
}

type GuestCreateRequest struct {
	Name      string   `json:"name"`
	Email     string   `json:"email"`
	Pax       int      `json:"pax"`
	RSVP      string   `json:"rsvp"`
	IsVip     bool     `json:"isVip"`
	Notes     string   `json:"notes"`
	Dietary   []string `json:"dietary"`
	TableID   *string  `json:"tableId"`
	SeatNum   *int     `json:"seatNum"`
	AngbaoAmt *int     `json:"angbaoAmt"`
	GiftItem  *string  `json:"giftItem"`
	// ID is an optional client-generated guest ID, so a retried create
	// returns the guest the first attempt stored instead of a duplicate.
	ID *string `json:"id"`
}

func (h *GuestHandler) List(c fuego.ContextNoBody) (any, error) {
	ctx := c.Context()
	wid, err := DecodeWID(c)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid wedding ID"}
	}
	limit := 100
	cursor := c.QueryParam("cursor")
	if v := c.QueryParam("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 500 {
		limit = 500
	}
	guests, total, err := h.guestService.List(ctx, wid, cursor, limit, true)
	if err != nil {
		if errors.Is(err, repository.ErrInvalidCursor) {
			return nil, fuego.BadRequestError{Title: "Invalid cursor"}
		}
		return nil, err
	}
	var nextCursor string
	if len(guests) > limit {
		nextCursor = guests[limit-1].ID.String()
		guests = guests[:limit]
	}
	return map[string]any{"guests": guests, "total": total, "nextCursor": nextCursor}, nil
}

func (h *GuestHandler) Get(c fuego.ContextNoBody) (any, error) {
	ctx := c.Context()
	wid, err := DecodeWID(c)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid wedding ID"}
	}
	id, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}
	guest, err := h.guestService.Get(ctx, id, wid)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, guestMissingError(err)
	}
	if err != nil {
		slog.ErrorContext(ctx, "load guest failed", "guest", id, "wedding", wid, "err", err)
		return nil, fuego.InternalServerError{Title: "Failed to load guest"}
	}
	return guest, nil
}

func (h *GuestHandler) Create(c fuego.ContextWithBody[GuestCreateRequest]) (any, error) {
	ctx := c.Context()
	body, err := c.Body()
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	if strings.TrimSpace(body.Name) == "" {
		return nil, fuego.BadRequestError{Title: "Name is required"}
	}
	if body.Pax < 1 {
		return nil, fuego.BadRequestError{Title: "Pax must be at least 1"}
	}
	if body.Pax > services.MaxGuestPartySize {
		return nil, fuego.BadRequestError{Title: "Pax must be at most " + strconv.Itoa(services.MaxGuestPartySize)}
	}
	if body.RSVP != "" && !services.ValidRSVP(body.RSVP) {
		return nil, fuego.BadRequestError{Title: "Invalid RSVP status"}
	}
	if !services.ValidGuestEmail(body.Email) {
		return nil, fuego.BadRequestError{Title: "Invalid email"}
	}
	wid, err := DecodeWID(c)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid wedding ID"}
	}
	guest := &models.GuestRecord{
		WeddingID: wid,
		Name:      body.Name,
		Email:     body.Email,
		Pax:       body.Pax,
		RSVP:      body.RSVP,
		IsVip:     body.IsVip,
		Notes:     body.Notes,
		Dietary:   body.Dietary,
		AngbaoAmt: body.AngbaoAmt,
		GiftItem:  body.GiftItem,
	}
	if body.ID != nil {
		// DecodeID accepts the same plain or base64 UUID forms as sync.
		if guest.ID, err = DecodeID(*body.ID); err != nil || guest.ID == uuid.Nil {
			return nil, fuego.BadRequestError{Title: "Invalid guest ID"}
		}
	}
	if err := services.ValidateGuestText(guest); err != nil {
		return nil, fuego.BadRequestError{Title: err.Error()}
	}
	// Decode the seat before creating so guest and seat land in one transaction.
	if body.SeatNum != nil && (body.TableID == nil || *body.TableID == "") {
		return nil, fuego.BadRequestError{Title: "seatNum: tableId is required"}
	}
	if body.TableID != nil && *body.TableID != "" {
		tid, err := DecodeID(*body.TableID)
		if err != nil {
			return nil, fuego.BadRequestError{Title: "Invalid table ID"}
		}
		guest.TableID = &tid
		guest.SeatNum = body.SeatNum
	}
	created, err := h.guestService.Create(ctx, guest, c.Request().Header.Get(mutationIDHeader))
	if err != nil {
		if errors.Is(err, services.ErrGuestIDTaken) {
			return nil, fuego.ConflictError{Title: "Guest ID already in use"}
		}
		var lenErr services.FieldLenError
		if errors.As(err, &lenErr) {
			return nil, fuego.BadRequestError{Title: err.Error()}
		}
		if errors.Is(err, services.ErrGuestCapExceeded) {
			return nil, fuego.BadRequestError{Title: err.Error()}
		}
		if isGuestMissing(err) {
			return nil, guestMissingError(err)
		}
		if errors.Is(err, services.ErrSeatOverlap) || errors.Is(err, services.ErrTableNotFound) ||
			errors.Is(err, services.ErrInvalidGuestPax) || errors.Is(err, services.ErrSeatRange) ||
			errors.Is(err, services.ErrGuestPatchInvalid) {
			return nil, seatAssignmentError(err)
		}
		return nil, err
	}
	if created {
		c.SetStatus(201)
	}
	return guest, nil
}

// Update applies a sparse edit: absent fields keep their stored value, explicit
// null clears a nullable field, and the merged record is returned.
func (h *GuestHandler) Update(c fuego.ContextWithBody[*services.GuestPatch]) (any, error) {
	ctx := c.Context()
	body, err := c.Body()
	if err != nil || body == nil {
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	wid, err := DecodeWID(c)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid wedding ID"}
	}
	id, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}
	guest, err := h.guestService.UpdatePatch(ctx, id, wid, body, c.Request().Header.Get(mutationIDHeader))
	if err != nil {
		if isGuestMissing(err) {
			return nil, guestMissingError(err)
		}
		if errors.Is(err, services.ErrGuestPatchInvalid) ||
			errors.Is(err, services.ErrGuestCapExceeded) ||
			errors.Is(err, services.ErrSeatOverlap) ||
			errors.Is(err, services.ErrTableNotFound) ||
			errors.Is(err, services.ErrInvalidGuestPax) ||
			errors.Is(err, services.ErrSeatRange) {
			return nil, fuego.BadRequestError{Title: err.Error()}
		}
		var lenErr services.FieldLenError
		if errors.As(err, &lenErr) {
			return nil, fuego.BadRequestError{Title: err.Error()}
		}
		return nil, err
	}
	return guest, nil
}

func (h *GuestHandler) Delete(c fuego.ContextWithBody[any]) (any, error) {
	ctx := c.Context()
	wid, err := DecodeWID(c)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid wedding ID"}
	}
	id, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}
	if err := h.guestService.Delete(ctx, id, wid, c.Request().Header.Get(mutationIDHeader)); err != nil {
		if isGuestMissing(err) {
			return nil, guestMissingError(err)
		}
		return nil, err
	}
	c.SetStatus(204)
	return nil, nil
}

// CheckInRequest is the optional body of the check-in endpoint.
type CheckInRequest struct {
	Notes string `json:"notes"`
}

// CheckIn checks a guest in, promoting their RSVP to confirmed. Non-empty notes
// are appended to the guest's notes. Gift/angpao keying is a separate
// flow — it goes through the guest-update endpoint (PUT /guests/{id}), never
// this one.
func (h *GuestHandler) CheckIn(c fuego.ContextWithBody[CheckInRequest]) (any, error) {
	ctx := c.Context()
	wid, err := DecodeWID(c)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid wedding ID"}
	}
	id, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}
	// Body is optional (older clients send none); Fuego decodes an empty body as
	// the zero struct without error, so any error left is a malformed body.
	body, err := c.Body()
	if err != nil {
		slog.Warn("check-in body decode failed", "guest", id, "err", err)
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	if len([]rune(body.Notes)) > services.MaxCheckInNoteLen {
		return nil, fuego.BadRequestError{Title: "Check-in notes must be at most " + strconv.Itoa(services.MaxCheckInNoteLen) + " characters"}
	}
	guest, err := h.guestService.CheckIn(ctx, id, wid, body.Notes, c.Request().Header.Get(mutationIDHeader))
	if err != nil {
		if errors.Is(err, services.ErrAlreadyCheckedIn) {
			return nil, fuego.ConflictError{Title: "Guest already checked in by another receptionist"}
		}
		if isGuestMissing(err) {
			return nil, guestMissingError(err)
		}
		var lenErr services.FieldLenError
		if errors.As(err, &lenErr) {
			return nil, fuego.BadRequestError{Title: err.Error()}
		}
		if errors.Is(err, services.ErrGuestPatchInvalid) {
			return nil, fuego.BadRequestError{Title: err.Error()}
		}
		return nil, err
	}
	return guest, nil
}

func (h *GuestHandler) CheckOut(c fuego.ContextWithBody[any]) (any, error) {
	ctx := c.Context()
	wid, err := DecodeWID(c)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid wedding ID"}
	}
	id, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}
	if err := h.guestService.CheckOut(ctx, id, wid, c.Request().Header.Get(mutationIDHeader)); err != nil {
		if isGuestMissing(err) {
			return nil, guestMissingError(err)
		}
		return nil, err
	}
	c.SetStatus(204)
	return nil, nil
}

func (h *GuestHandler) Search(c fuego.ContextNoBody) (any, error) {
	ctx := c.Context()
	wid, err := DecodeWID(c)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid wedding ID"}
	}
	query := c.QueryParam("q")
	guests, err := h.guestService.Search(ctx, wid, query)
	if err != nil {
		return nil, err
	}
	return guests, nil
}

func (h *GuestHandler) Occupancy(c fuego.ContextNoBody) (any, error) {
	ctx := c.Context()
	wid, err := DecodeWID(c)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid wedding ID"}
	}
	occ, err := h.guestService.Occupancy(ctx, wid)
	if err != nil {
		return nil, err
	}
	if occ == nil {
		occ = []repository.TableOccupancy{}
	}
	return occ, nil
}

type BulkImportRequest struct {
	Guests []GuestCreateRequest `json:"guests"`
}

func (h *GuestHandler) BulkImport(c fuego.ContextWithBody[BulkImportRequest]) (any, error) {
	ctx := c.Context()
	body, err := c.Body()
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	if len(body.Guests) == 0 {
		return map[string]any{"imported": 0}, nil
	}
	wid, err := DecodeWID(c)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid wedding ID"}
	}
	// Reject before any per-row work: BulkCreate's cap check runs after an IN
	// query over every id, and a body past the bind-parameter limit fails there
	// as a 500. The frontend chunks its imports, so a larger batch is malformed.
	if len(body.Guests) > services.MaxGuestsPerWedding {
		return nil, fuego.BadRequestError{Title: services.ErrGuestCapExceeded.Error()}
	}
	var guests []models.GuestRecord
	for i, g := range body.Guests {
		// Same rules as Create: a blank name and an unknown rsvp are client
		// errors, not rows to skip or coerce.
		if strings.TrimSpace(g.Name) == "" {
			return nil, fuego.BadRequestError{Title: "Invalid guests[" + strconv.Itoa(i) + "].name"}
		}
		if g.RSVP != "" && !services.ValidRSVP(g.RSVP) {
			return nil, fuego.BadRequestError{Title: "Invalid guests[" + strconv.Itoa(i) + "].rsvp"}
		}
		if !services.ValidGuestEmail(g.Email) {
			return nil, fuego.BadRequestError{Title: "Invalid guests[" + strconv.Itoa(i) + "].email"}
		}
		gr := models.GuestRecord{
			WeddingID: wid,
			Name:      g.Name,
			Email:     g.Email,
			Pax:       g.Pax,
			RSVP:      g.RSVP,
			IsVip:     g.IsVip,
			Notes:     g.Notes,
			Dietary:   g.Dietary,
			AngbaoAmt: g.AngbaoAmt,
			GiftItem:  g.GiftItem,
		}
		if g.ID != nil {
			// A client-minted ID makes a retried import skip rows it already wrote.
			if gr.ID, err = DecodeID(*g.ID); err != nil || gr.ID == uuid.Nil {
				return nil, fuego.BadRequestError{Title: "Invalid guests[" + strconv.Itoa(i) + "].id"}
			}
		}
		if g.SeatNum != nil && g.TableID == nil {
			return nil, fuego.BadRequestError{Title: "Invalid guests[" + strconv.Itoa(i) + "].seatNum: tableId is required"}
		}
		if g.TableID != nil {
			tid, err := DecodeID(*g.TableID)
			if err != nil {
				return nil, fuego.BadRequestError{Title: "Invalid guests[" + strconv.Itoa(i) + "].tableId"}
			}
			gr.TableID = &tid
		}
		if g.SeatNum != nil {
			gr.SeatNum = g.SeatNum
		}
		guests = append(guests, gr)
	}
	count, err := h.guestService.BulkCreate(ctx, guests)
	if err != nil {
		if errors.Is(err, services.ErrGuestIDTaken) {
			return nil, fuego.ConflictError{Title: "Guest ID already in use"}
		}
		var lenErr services.FieldLenError
		if errors.As(err, &lenErr) {
			return nil, fuego.BadRequestError{Title: err.Error()}
		}
		if errors.Is(err, services.ErrGuestCapExceeded) {
			return nil, fuego.BadRequestError{Title: err.Error()}
		}
		if errors.Is(err, services.ErrSeatOverlap) || errors.Is(err, services.ErrSeatRange) ||
			errors.Is(err, services.ErrTableNotFound) || errors.Is(err, services.ErrGuestPatchInvalid) ||
			errors.Is(err, services.ErrInvalidGuestPax) || isGuestMissing(err) {
			return nil, seatAssignmentError(err)
		}
		slog.ErrorContext(ctx, "bulk import failed", "err", err)
		return nil, fuego.InternalServerError{Title: "Bulk import failed"}
	}
	return map[string]any{"imported": count}, nil
}

type AssignSeatRequest struct {
	TableID string `json:"tableId"`
	SeatNum int    `json:"seatNum"`
}

func (h *GuestHandler) AssignSeat(c fuego.ContextWithBody[AssignSeatRequest]) (any, error) {
	ctx := c.Context()
	body, err := c.Body()
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	wid, err := DecodeWID(c)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid wedding ID"}
	}
	guestID, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}
	tableID, err := DecodeID(body.TableID)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid table ID"}
	}
	if err := h.guestService.AssignSeat(ctx, guestID, wid, tableID, body.SeatNum, c.Request().Header.Get(mutationIDHeader)); err != nil {
		return nil, seatAssignmentError(err)
	}
	c.SetStatus(204)
	return nil, nil
}

// isGuestMissing covers a deleted wedding as well: a guest write under it can
// never succeed.
func isGuestMissing(err error) bool {
	return errors.Is(err, services.ErrGuestNotFound) || errors.Is(err, services.ErrWeddingNotFound)
}

func guestMissingError(err error) error {
	if errors.Is(err, services.ErrWeddingNotFound) {
		return fuego.NotFoundError{Title: "Wedding not found"}
	}
	return fuego.NotFoundError{Title: "Guest not found"}
}

func seatAssignmentError(err error) error {
	if isGuestMissing(err) {
		return guestMissingError(err)
	}
	if errors.Is(err, services.ErrSeatOverlap) || errors.Is(err, services.ErrTableNotFound) || errors.Is(err, services.ErrInvalidGuestPax) || errors.Is(err, services.ErrSeatRange) || errors.Is(err, services.ErrGuestCapExceeded) || errors.Is(err, services.ErrGuestPatchInvalid) {
		return fuego.BadRequestError{Title: err.Error()}
	}
	return err
}

func (h *GuestHandler) UnassignSeat(c fuego.ContextNoBody) (any, error) {
	ctx := c.Context()
	wid, err := DecodeWID(c)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid wedding ID"}
	}
	guestID, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}
	if err := h.guestService.UnassignSeat(ctx, guestID, wid, c.Request().Header.Get(mutationIDHeader)); err != nil {
		if isGuestMissing(err) {
			return nil, guestMissingError(err)
		}
		return nil, err
	}
	c.SetStatus(204)
	return nil, nil
}

type SyncRequest struct {
	// Raw items so one undecodable mutation fails alone (Offline sync invariant 8).
	Mutations []json.RawMessage `json:"mutations"`
}

// maxSyncMutations matches the client chunk and keeps one batch well under the
// 1 MiB body limit (Offline sync).
const maxSyncMutations = 100

func (h *GuestHandler) Sync(c fuego.ContextWithBody[SyncRequest]) (any, error) {
	ctx := c.Context()
	wid, err := DecodeWID(c)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid wedding ID"}
	}
	body, err := c.Body()
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	if len(body.Mutations) > maxSyncMutations {
		return nil, fuego.BadRequestError{Title: "Too many mutations (max 100)"}
	}
	results := make([]services.SyncResult, len(body.Mutations))
	valid := make([]services.SyncMutation, 0, len(body.Mutations))
	at := make([]int, 0, len(body.Mutations))
	for i, raw := range body.Mutations {
		var m services.SyncMutation
		if err := json.Unmarshal(raw, &m); err != nil {
			results[i] = services.SyncResult{Status: "failed", Reason: "malformed mutation", Retryable: new(false)}
			continue
		}
		valid = append(valid, m)
		at = append(at, i)
	}
	applied, err := h.guestService.Sync(ctx, wid, valid)
	if err != nil {
		return nil, err
	}
	for j, r := range applied {
		results[at[j]] = r
	}
	return map[string]any{"results": results}, nil
}
