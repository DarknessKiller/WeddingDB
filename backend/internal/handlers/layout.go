package handlers

import (
	"errors"
	"log"
	"math"
	"strconv"
	"weddingdb/internal/middleware"
	"weddingdb/internal/models"
	"weddingdb/internal/repository"
	"weddingdb/internal/services"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

type LayoutHandler struct {
	layoutService  *services.LayoutService
	tableService   *services.TableService
	weddingService *services.WeddingService
}

func NewLayoutHandler(ls *services.LayoutService, ts *services.TableService, ws *services.WeddingService) *LayoutHandler {
	return &LayoutHandler{layoutService: ls, tableService: ts, weddingService: ws}
}

type TablePos struct {
	ID       string  `json:"id"`
	X        float64 `json:"x"`
	Y        float64 `json:"y"`
	Degree   float64 `json:"degree"`
	Capacity int     `json:"capacity"`
	IsVip    bool    `json:"isVip"`
}

type ElementInput struct {
	ID          string   `json:"id"`
	Type        string   `json:"type"`
	X           float64  `json:"x"`
	Y           float64  `json:"y"`
	Degree      float64  `json:"degree"`
	Width       float64  `json:"width"`
	Height      float64  `json:"height"`
	Name        string   `json:"name"`
	Color       string   `json:"color"`
	TextColor   string   `json:"textColor"`
	StrokeColor string   `json:"strokeColor"`
	Opacity     *float64 `json:"opacity"`
	ZIndex      int      `json:"zIndex"`
}

type LayoutRequest struct {
	HallWidth  int            `json:"hallWidth"`
	HallHeight int            `json:"hallHeight"`
	Tables     []TablePos     `json:"tables"`
	Elements   []ElementInput `json:"elements"`
	// The element ids the editor had when it opened. Absent (nil) keeps the
	// legacy full replace; empty deletes nothing the client did not know.
	KnownElementIDs []string `json:"knownElementIds"`
}

type LayoutResponse struct {
	HallWidth  int                   `json:"hallWidth"`
	HallHeight int                   `json:"hallHeight"`
	Tables     []models.BanquetTable `json:"tables"`
	Elements   []models.HallElement  `json:"elements"`
}

func (h *LayoutHandler) Get(c fuego.ContextNoBody) (any, error) {
	ctx := c.Context()
	wid, err := DecodeWID(c)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid wedding ID"}
	}
	tables, err := h.tableService.List(ctx, wid)
	if err != nil {
		return nil, err
	}
	elements, err := h.layoutService.Elements(ctx, wid)
	if err != nil {
		return nil, err
	}
	wedding, err := h.weddingService.Get(ctx, wid)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fuego.NotFoundError{Title: "Wedding not found"}
	}
	if err != nil {
		return nil, err
	}
	return LayoutResponse{
		HallWidth: wedding.HallWidth, HallHeight: wedding.HallHeight,
		Tables: tables, Elements: elements,
	}, nil
}

// layoutTooManyElementsTitle is the one message for the per-request body cap and
// the stored-total cap, so the frontend shows one wording.
func layoutTooManyElementsTitle() string {
	return "Too many elements (max " + strconv.Itoa(services.MaxLayoutElements) + ")"
}

func (h *LayoutHandler) Save(c fuego.ContextWithBody[LayoutRequest]) (any, error) {
	ctx := c.Context()
	body, err := c.Body()
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	wid, err := DecodeWID(c)
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid wedding ID"}
	}
	if body.HallWidth <= 0 || body.HallHeight <= 0 {
		return nil, fuego.BadRequestError{Title: "HallWidth and HallHeight must be > 0"}
	}
	if body.HallWidth > services.MaxLayoutDimension || body.HallHeight > services.MaxLayoutDimension {
		return nil, fuego.BadRequestError{Title: "HallWidth and HallHeight must be at most " + strconv.Itoa(services.MaxLayoutDimension)}
	}
	if len(body.Elements) > services.MaxLayoutElements {
		return nil, fuego.BadRequestError{Title: layoutTooManyElementsTitle()}
	}
	for _, e := range body.Elements {
		if e.X < 0 || e.X > 100 || e.Y < 0 || e.Y > 100 {
			return nil, fuego.BadRequestError{Title: "Element X/Y must be 0–100"}
		}
		if e.Width <= 0 || e.Height <= 0 || e.Width > services.MaxLayoutDimension || e.Height > services.MaxLayoutDimension {
			return nil, fuego.BadRequestError{Title: "Element Width/Height must be > 0 and at most " + strconv.Itoa(services.MaxLayoutDimension)}
		}
		if math.Abs(e.Degree) > services.MaxLayoutDegree {
			return nil, fuego.BadRequestError{Title: "Element degree must be within ±" + strconv.Itoa(services.MaxLayoutDegree)}
		}
		if e.ZIndex < -services.MaxLayoutZIndex || e.ZIndex > services.MaxLayoutZIndex {
			return nil, fuego.BadRequestError{Title: "Element zIndex must be within ±" + strconv.Itoa(services.MaxLayoutZIndex)}
		}
	}
	if len(body.Tables) > services.MaxLayoutTables {
		return nil, fuego.BadRequestError{Title: "Too many tables (max 1000)"}
	}
	tables := make([]models.TableUpdate, 0, len(body.Tables))
	tableIDs := make(map[string]bool, len(body.Tables))
	for _, t := range body.Tables {
		id, err := middleware.DecodeWIDString(t.ID)
		if err != nil {
			return nil, fuego.BadRequestError{Title: "Invalid table id"}
		}
		// A repeated id costs one more SELECT and UPDATE under the wedding lock
		// and is never a legitimate layout.
		if tableIDs[id.String()] {
			return nil, fuego.BadRequestError{Title: "Duplicate table id"}
		}
		tableIDs[id.String()] = true
		if t.X < 0 || t.X > 100 || t.Y < 0 || t.Y > 100 {
			return nil, fuego.BadRequestError{Title: "Table X/Y must be 0–100"}
		}
		if math.Abs(t.Degree) > services.MaxLayoutDegree {
			return nil, fuego.BadRequestError{Title: "Table degree must be within ±" + strconv.Itoa(services.MaxLayoutDegree)}
		}
		if t.Capacity < 1 || t.Capacity > services.MaxTableCapacity {
			return nil, fuego.BadRequestError{Title: "Table capacity must be between 1 and " + strconv.Itoa(services.MaxTableCapacity)}
		}
		tables = append(tables, models.TableUpdate{
			ID: id, X: t.X, Y: t.Y, Degree: t.Degree,
			Capacity: t.Capacity, IsVip: t.IsVip,
		})
	}
	elements := make([]models.HallElement, 0, len(body.Elements))
	elementIDs := make(map[string]bool, len(body.Elements))
	for _, e := range body.Elements {
		if !models.ValidElementType(e.Type) {
			return nil, fuego.BadRequestError{Title: "Invalid element type: " + e.Type}
		}
		// An omitted opacity keeps the element visible; an explicit 0 stays 0.
		opacity := 1.0
		if e.Opacity != nil {
			opacity = *e.Opacity
			if opacity < 0 || opacity > 1 {
				return nil, fuego.BadRequestError{Title: "Element opacity must be 0–1"}
			}
		}
		el := models.HallElement{
			Type: e.Type, X: e.X, Y: e.Y, Degree: e.Degree,
			Width: e.Width, Height: e.Height, Name: e.Name,
			Color: e.Color, TextColor: e.TextColor, StrokeColor: e.StrokeColor,
			Opacity: opacity, ZIndex: e.ZIndex,
		}
		if e.ID != "" {
			id, err := middleware.DecodeWIDString(e.ID)
			if err != nil {
				return nil, fuego.BadRequestError{Title: "Invalid element id"}
			}
			if elementIDs[id.String()] {
				return nil, fuego.BadRequestError{Title: "Duplicate element id"}
			}
			elementIDs[id.String()] = true
			el.ID = id
		}
		if err := services.ValidateElementText(&el); err != nil {
			return nil, fuego.BadRequestError{Title: err.Error()}
		}
		elements = append(elements, el)
	}
	// nil keeps the legacy full replace; an empty (present) list must stay empty.
	var knownElementIDs []uuid.UUID
	if body.KnownElementIDs != nil {
		knownElementIDs = make([]uuid.UUID, 0, len(body.KnownElementIDs))
		for _, id := range body.KnownElementIDs {
			known, err := middleware.DecodeWIDString(id)
			if err != nil {
				return nil, fuego.BadRequestError{Title: "Invalid known element id"}
			}
			knownElementIDs = append(knownElementIDs, known)
		}
	}
	if err := h.layoutService.Save(ctx, wid, body.HallWidth, body.HallHeight, tables, elements, knownElementIDs); err != nil {
		if errors.Is(err, repository.ErrCapacityBelowSeated) {
			return nil, fuego.BadRequestError{Title: err.Error()}
		}
		if errors.Is(err, repository.ErrLayoutElementNotFound) {
			return nil, fuego.NotFoundError{Title: "Element not found"}
		}
		if errors.Is(err, repository.ErrLayoutTooManyElements) {
			return nil, fuego.BadRequestError{Title: layoutTooManyElementsTitle()}
		}
		if errors.Is(err, services.ErrTableNotFound) || errors.Is(err, repository.ErrLayoutTableNotFound) {
			return nil, fuego.NotFoundError{Title: "Table not found"}
		}
		// A bare not-found now only comes from the locked wedding read.
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fuego.NotFoundError{Title: "Wedding not found"}
		}
		log.Printf("layout save error: %v", err)
		return nil, fuego.InternalServerError{Title: "Failed to save layout"}
	}
	c.SetStatus(204)
	return nil, nil
}
