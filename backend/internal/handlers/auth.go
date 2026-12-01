package handlers

import (
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"unicode"
	"weddingdb/internal/middleware"
	"weddingdb/internal/models"
	"weddingdb/internal/repository"
	"weddingdb/internal/services"
	"weddingdb/internal/utils"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

func validatePassword(password string) error {
	// ASCII only, so bytes and characters are the same number and bcrypt's
	// 72-byte ceiling matches MaxPasswordLen.
	for _, c := range password {
		if c < '!' || c > '~' {
			return fuego.BadRequestError{Title: "Password may only use letters, digits, and ASCII punctuation (no spaces)"}
		}
	}
	if len(password) < 8 {
		return fuego.BadRequestError{Title: "Password must be at least 8 characters"}
	}
	if len(password) > services.MaxPasswordLen {
		return fuego.BadRequestError{Title: "Password must be at most " + strconv.Itoa(services.MaxPasswordLen) + " characters"}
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
		return fuego.BadRequestError{Title: "Password must contain at least one letter, one number, and one symbol"}
	}
	return nil
}

type AuthHandler struct {
	authService *services.AuthService
	adminRepo   *repository.AdminRepo
}

func NewAuthHandler(authService *services.AuthService, adminRepo *repository.AdminRepo) *AuthHandler {
	return &AuthHandler{authService: authService, adminRepo: adminRepo}
}

type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type WeddingInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Date string `json:"date"`
}

type TokenResponse struct {
	AccessToken         string        `json:"accessToken"`
	RefreshToken        string        `json:"refreshToken"`
	Role                string        `json:"role"`
	Name                string        `json:"name"`
	Weddings            []WeddingInfo `json:"weddings"`
	ForcePasswordChange bool          `json:"forcePasswordChange"`
}

type SelectWeddingRequest struct {
	WeddingID string `json:"weddingId"`
	// RefreshToken names the caller's session; only that session is rescoped.
	RefreshToken string `json:"refreshToken"`
}

type SelectWeddingResponse struct {
	AccessToken string `json:"accessToken"`
}

type RefreshRequest struct {
	RefreshToken string `json:"refreshToken"`
}

type RegisterRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Name     string `json:"name"`
}

func weddingInfos(weddings []models.WeddingEvent) []WeddingInfo {
	out := make([]WeddingInfo, len(weddings))
	for i, w := range weddings {
		out[i] = WeddingInfo{ID: utils.EncodeUUID(w.ID), Name: w.Name, Date: w.Date.Format("2006-01-02")}
	}
	return out
}

func (h *AuthHandler) Login(c fuego.ContextWithBody[LoginRequest]) (TokenResponse, error) {
	body, err := c.Body()
	if err != nil {
		return TokenResponse{}, fuego.BadRequestError{Title: "Invalid request"}
	}
	ip := clientIP(c.Request())
	if err := h.authService.CheckAuthRate(c.Context(), ip); err != nil {
		return TokenResponse{}, fuego.HTTPError{Status: http.StatusTooManyRequests, Title: err.Error()}
	}
	// Bound the address before it becomes a Redis key: an unbounded body would
	// let one failed attempt store a megabyte-sized key. Checked before the
	// account reservation so the rejection does not hold a login slot.
	if len([]rune(body.Email)) > services.MaxEmailLen {
		return TokenResponse{}, fuego.BadRequestError{Title: "Invalid email or password"}
	}
	if err := h.authService.CheckLoginIPRate(c.Context(), ip); err != nil {
		return TokenResponse{}, fuego.HTTPError{Status: http.StatusTooManyRequests, Title: err.Error()}
	}
	if err := h.authService.CheckLoginAccountRate(c.Context(), body.Email, ip); err != nil {
		return TokenResponse{}, fuego.HTTPError{Status: http.StatusTooManyRequests, Title: err.Error()}
	}
	// The account check reserved a slot; only a wrong password keeps it, and
	// only a wrong password counts against the IP.
	result, err := h.authService.Login(c.Context(), body.Email, body.Password)
	if errors.Is(err, services.ErrInvalidCredentials) {
		h.authService.RecordLoginIPFailure(c.Context(), ip)
		return TokenResponse{}, fuego.UnauthorizedError{Title: "Invalid email or password"}
	}
	h.authService.ReleaseLoginAccount(c.Context(), body.Email, ip)
	if err != nil {
		return TokenResponse{}, authError(err)
	}
	return TokenResponse{
		AccessToken:         result.AccessToken,
		RefreshToken:        result.RefreshToken,
		Role:                result.Role,
		Name:                result.Name,
		Weddings:            weddingInfos(result.Weddings),
		ForcePasswordChange: result.ForcePasswordChange,
	}, nil
}

func (h *AuthHandler) SelectWedding(c fuego.ContextWithBody[SelectWeddingRequest]) (SelectWeddingResponse, error) {
	body, err := c.Body()
	if err != nil {
		return SelectWeddingResponse{}, fuego.BadRequestError{Title: "Invalid request"}
	}
	if err := h.authService.CheckAuthRate(c.Context(), clientIP(c.Request())); err != nil {
		return SelectWeddingResponse{}, fuego.HTTPError{Status: http.StatusTooManyRequests, Title: err.Error()}
	}
	weddingID, err := middleware.DecodeWIDString(body.WeddingID)
	if err != nil {
		return SelectWeddingResponse{}, fuego.BadRequestError{Title: "Invalid wedding ID"}
	}
	adminID := AdminIDFromContext(c.Context())
	accessToken, err := h.authService.SelectWedding(c.Context(), adminID, body.RefreshToken, weddingID)
	if err != nil {
		switch {
		case errors.Is(err, services.ErrNoWeddingAccess):
			return SelectWeddingResponse{}, fuego.ForbiddenError{Title: "No access to this wedding"}
		case errors.Is(err, services.ErrAdminNotFound):
			return SelectWeddingResponse{}, fuego.UnauthorizedError{Title: "Unauthorized"}
		case errors.Is(err, services.ErrTokenRejected):
			return SelectWeddingResponse{}, fuego.UnauthorizedError{Title: "Invalid or expired session"}
		}
		slog.Error("select wedding failed", "user", adminID, "err", err)
		return SelectWeddingResponse{}, fuego.InternalServerError{Title: "Internal error"}
	}
	return SelectWeddingResponse{AccessToken: accessToken}, nil
}

func (h *AuthHandler) Refresh(c fuego.ContextWithBody[RefreshRequest]) (TokenResponse, error) {
	body, err := c.Body()
	if err != nil {
		return TokenResponse{}, fuego.BadRequestError{Title: "Invalid request"}
	}
	// Extract old access token from Authorization header for blacklisting on rotation
	oldAccessToken := middleware.ExtractBearer(c.Request())
	if err := h.authService.CheckAuthRate(c.Context(), clientIP(c.Request())); err != nil {
		return TokenResponse{}, fuego.HTTPError{Status: http.StatusTooManyRequests, Title: err.Error()}
	}
	result, err := h.authService.Refresh(c.Context(), body.RefreshToken, oldAccessToken)
	if err != nil {
		return TokenResponse{}, authError(err)
	}
	return TokenResponse{
		AccessToken:         result.AccessToken,
		RefreshToken:        result.RefreshToken,
		Role:                result.Role,
		Name:                result.Name,
		Weddings:            weddingInfos(result.Weddings),
		ForcePasswordChange: result.ForcePasswordChange,
	}, nil
}

func (h *AuthHandler) Logout(c fuego.ContextWithBody[RefreshRequest]) (any, error) {
	body, err := c.Body()
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	// Public entry point taking an arbitrary refresh token: shares the per-IP auth burst.
	if err := h.authService.CheckAuthRate(c.Context(), clientIP(c.Request())); err != nil {
		return nil, fuego.HTTPError{Status: http.StatusTooManyRequests, Title: err.Error()}
	}

	// Extract access token from Authorization header for blacklisting
	accessToken := middleware.ExtractBearer(c.Request())

	if err := h.authService.Logout(c.Context(), body.RefreshToken, accessToken); err != nil {
		return nil, fuego.InternalServerError{Title: "Failed to logout"}
	}
	c.SetStatus(204)
	return nil, nil
}

type ChangePasswordRequest struct {
	CurrentPassword string `json:"currentPassword"`
	Password        string `json:"password"`
}

func (h *AuthHandler) ChangePassword(c fuego.ContextWithBody[ChangePasswordRequest]) (any, error) {
	body, err := c.Body()
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	// Before the bcrypt work below: a forced change skips the current-password proof.
	if err := h.authService.CheckAuthRate(c.Context(), clientIP(c.Request())); err != nil {
		return nil, fuego.HTTPError{Status: http.StatusTooManyRequests, Title: err.Error()}
	}
	if err := validatePassword(body.Password); err != nil {
		return nil, err
	}
	adminID := AdminIDFromContext(c.Context())
	ctx := c.Context()
	admin, err := h.adminRepo.FindByID(ctx, adminID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fuego.NotFoundError{Title: "User not found"}
	}
	if err != nil {
		slog.ErrorContext(ctx, "load user failed", "user", adminID, "err", err)
		return nil, fuego.InternalServerError{Title: "Failed to load user"}
	}
	// A forced change follows an admin reset, so the old password is not known.
	// Skip the proof only for a session minted under the flag: a pre-reset
	// session racing the reset sees the DB flag but not the fpc claim.
	// The current-password proof shares the login lockout, so a held session
	// cannot brute-force it.
	fpcClaim, _ := ctx.Value(middleware.ForcePasswordChangeKey).(bool)
	if !admin.ForcePasswordChange || !fpcClaim {
		ip := clientIP(c.Request())
		if err := h.authService.CheckLoginAccountRate(ctx, admin.Email, ip); err != nil {
			return nil, fuego.HTTPError{Status: http.StatusTooManyRequests, Title: err.Error()}
		}
		if err := bcrypt.CompareHashAndPassword([]byte(admin.Password), []byte(body.CurrentPassword)); err != nil {
			return nil, fuego.UnauthorizedError{Title: "Current password is incorrect"}
		}
		h.authService.ReleaseLoginAccount(ctx, admin.Email, ip)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, fuego.InternalServerError{Title: "Failed to hash password"}
	}
	verified := admin.Password
	admin.Password = string(hash)
	admin.ForcePasswordChange = false
	// Write only over the hash checked above, so a concurrent admin reset wins.
	if err := h.adminRepo.UpdateIfPassword(ctx, admin, verified); err != nil {
		if errors.Is(err, repository.ErrPasswordChanged) {
			return nil, fuego.HTTPError{Status: http.StatusConflict, Title: "Password changed elsewhere; retry"}
		}
		return nil, fuego.InternalServerError{Title: "Failed to update password"}
	}
	// Revoke all existing sessions so compromised tokens are invalidated.
	// The password is already changed; report a failed revoke so the user retries
	// (with the new password as current) instead of trusting a live old session.
	if err := h.authService.RevokeUserTokens(ctx, adminID); err != nil {
		slog.ErrorContext(ctx, "revoke tokens after password change failed", "user", adminID, "err", err)
		return nil, fuego.HTTPError{Status: http.StatusServiceUnavailable, Title: "Failed to revoke user sessions; retry"}
	}
	return map[string]any{"message": "Password updated"}, nil
}

func (h *AuthHandler) Register(c fuego.ContextWithBody[RegisterRequest]) (any, error) {
	body, err := c.Body()
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	body.Email = strings.ToLower(strings.TrimSpace(body.Email))
	body.Name = strings.TrimSpace(body.Name)
	if body.Email == "" || body.Password == "" || body.Name == "" {
		return nil, fuego.BadRequestError{Title: "Name, email, and password are required"}
	}
	// Bare address only: a display-name form would be stored and never match at login.
	if !services.ValidGuestEmail(body.Email) {
		return nil, fuego.BadRequestError{Title: "Invalid email format"}
	}
	if err := validatePassword(body.Password); err != nil {
		return nil, err
	}
	if err := services.ValidateAdminText(body.Name, body.Email); err != nil {
		return nil, fuego.BadRequestError{Title: err.Error()}
	}
	ctx := c.Context()
	if err := h.authService.CheckAuthRate(ctx, clientIP(c.Request())); err != nil {
		return nil, fuego.HTTPError{Status: http.StatusTooManyRequests, Title: err.Error()}
	}
	if err := h.authService.CheckCredentialIPRate(ctx, clientIP(c.Request())); err != nil {
		return nil, fuego.HTTPError{Status: http.StatusTooManyRequests, Title: err.Error()}
	}
	existing, err := h.adminRepo.FindByEmail(ctx, body.Email)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		slog.Warn("email lookup during registration failed", "err", err)
	}
	if existing != nil && existing.ID != uuid.Nil {
		return nil, fuego.ConflictError{Title: "Email already registered"}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, fuego.InternalServerError{Title: "Failed to hash password"}
	}
	admin := &models.AdminUser{
		Email:    body.Email,
		Password: string(hash),
		Name:     body.Name,
		Role:     "user",
	}
	if err := h.adminRepo.Create(ctx, admin); err != nil {
		if isEmailUniqueViolation(err) {
			return nil, fuego.ConflictError{Title: "Email already registered"}
		}
		return nil, fuego.InternalServerError{Title: "Failed to create account"}
	}
	c.SetStatus(201)
	return map[string]any{"id": admin.ID.String(), "email": admin.Email, "name": admin.Name, "role": admin.Role}, nil
}

// clientIP strips the port from RemoteAddr (already XFF-normalized by
// ProxyAwareMiddleware when behind a trusted proxy) and returns the rate-limit
// key. IPv6 collapses to its /64: one subscriber owns the whole /64, so per-/128
// keys would let it rotate addresses past every login and IP limit.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if addr, err := netip.ParseAddr(host); err == nil && addr.Is6() && !addr.Is4In6() {
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return host
}

// authError maps a token rejection to 401 and anything else to 503, so the
// client keeps its session through an outage. No driver text reaches the body.
func authError(err error) error {
	if errors.Is(err, services.ErrTokenRejected) {
		return fuego.UnauthorizedError{Title: "Invalid or expired session"}
	}
	slog.Error("auth check failed", "err", err)
	return fuego.HTTPError{Status: http.StatusServiceUnavailable, Title: "service temporarily unavailable"}
}
